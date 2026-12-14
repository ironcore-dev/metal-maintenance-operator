// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package baseboard

import (
	"bytes"
	"context"
	"fmt"
	"text/template"

	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/yaml"
)

const (
	dnsRecordFieldOwner = client.FieldOwner("maintenance.metal.ironcore.dev/controller-manager")
)

// BMCDNSRecordReconciler watches BMC objects and creates provider-agnostic DNS
// records from a Go text/template supplied at startup. The template is rendered
// for every BMC that reaches a ready state; the resulting Kubernetes resource is
// applied with Server-Side Apply and owned by the BMC so it is garbage-collected
// on deletion.
type BMCDNSRecordReconciler struct {
	client.Client
	Scheme           *runtime.Scheme
	ManagerNamespace string
	// DNSRecordTemplate is the Go text/template string that produces an arbitrary
	// Kubernetes resource YAML. It is loaded once at startup from the file given
	// by --dns-record-template-path. When empty, the reconciler is a no-op.
	DNSRecordTemplate string
}

// dnsRecordTemplateData is the value passed to the template at render time.
type dnsRecordTemplateData struct {
	// Name is the BMC resource name.
	Name string
	// Namespace is the manager namespace (from --manager-namespace).
	Namespace string
	metalv1alpha1.BMCSpec
	metalv1alpha1.BMCStatus
	// Labels are the labels from the BMC resource.
	Labels map[string]string
}

// +kubebuilder:rbac:groups=metal.ironcore.dev,resources=bmcs,verbs=get;list;watch

func (r *BMCDNSRecordReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if r.DNSRecordTemplate == "" {
		return ctrl.Result{}, nil
	}

	bmc := &metalv1alpha1.BMC{}
	if err := r.Get(ctx, req.NamespacedName, bmc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Wait until the BMC controller has populated the IP — a zero IP means
	// the BMC has not finished its first reconcile cycle yet.
	if bmc.Status.IP.IsZero() {
		return ctrl.Result{}, nil
	}

	if err := r.createDNSRecord(ctx, bmc); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to create DNS record for BMC %s: %w", bmc.Name, err)
	}

	return ctrl.Result{}, nil
}

func (r *BMCDNSRecordReconciler) createDNSRecord(ctx context.Context, bmcObj *metalv1alpha1.BMC) error {
	log := ctrl.LoggerFrom(ctx)

	data := dnsRecordTemplateData{
		Namespace: r.ManagerNamespace,
		Name:      bmcObj.Name,
		BMCSpec:   bmcObj.Spec,
		BMCStatus: bmcObj.Status,
		Labels:    bmcObj.Labels,
	}

	tmpl, err := template.New("dnsRecord").
		Option("missingkey=error").
		Parse(r.DNSRecordTemplate)
	if err != nil {
		return fmt.Errorf("failed to parse DNS record template: %w", err)
	}

	var rendered bytes.Buffer
	if err := tmpl.Execute(&rendered, data); err != nil {
		return fmt.Errorf("failed to render DNS record template: %w", err)
	}

	record := &unstructured.Unstructured{}
	if err := yaml.Unmarshal(rendered.Bytes(), record); err != nil {
		return fmt.Errorf("failed to unmarshal DNS record YAML: %w", err)
	}

	gvk := record.GroupVersionKind()
	if gvk.Version == "" || gvk.Kind == "" {
		return fmt.Errorf("DNS record template is missing apiVersion or kind")
	}
	if record.GetName() == "" {
		return fmt.Errorf("DNS record template must specify a name")
	}
	if record.GetNamespace() == "" {
		record.SetNamespace(r.ManagerNamespace)
	}

	if err := controllerutil.SetControllerReference(bmcObj, record, r.Scheme); err != nil {
		return fmt.Errorf("failed to set controller reference on DNS record: %w", err)
	}

	apply := client.ApplyConfigurationFromUnstructured(record)
	if err := r.Apply(ctx, apply, dnsRecordFieldOwner, client.ForceOwnership); err != nil {
		return fmt.Errorf("failed to apply DNS record: %w", err)
	}

	log.Info("Created or patched DNS record", "RecordName", record.GetName())
	return nil
}

func (r *BMCDNSRecordReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&metalv1alpha1.BMC{}).
		Named("bmcdnsrecord").
		Complete(r)
}
