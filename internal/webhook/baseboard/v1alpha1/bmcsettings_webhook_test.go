// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	. "sigs.k8s.io/controller-runtime/pkg/envtest/komega"

	"github.com/ironcore-dev/metal-maintenance-operator/api"
	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"
	maintenancev1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/maintenance/v1alpha1"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/constants"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
)

var _ = Describe("BMCSettings Webhook", func() {
	var (
		BMCSettingsV1 *baseboardv1alpha1.BMCSettings
		validator     BMCSettingsValidator
	)

	BeforeEach(func() {
		BMCSettingsV1 = &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: "foo"},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "P70 v1.45 (12/06/2017)",
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				}},
		}
		By("Creating a BMCSettings")
		Expect(k8sClient.Create(ctx, BMCSettingsV1)).To(Succeed())
		validator = BMCSettingsValidator{Client: k8sClient}
		SetClient(k8sClient)
	})

	AfterEach(func() {
		By("Deleting BMCSettings resources")
		Expect(k8sClient.DeleteAllOf(ctx, &baseboardv1alpha1.BMCSettings{})).To(Succeed())
		By("Deleting ServerMaintenance resources if created")
		Expect(client.IgnoreNotFound(k8sClient.DeleteAllOf(ctx, &maintenancev1alpha1.ServerMaintenance{}))).To(Succeed())
		By("Deleting Server resources if created")
		Expect(client.IgnoreNotFound(k8sClient.DeleteAllOf(ctx, &metalv1alpha1.Server{}))).To(Succeed())
	})

	Context("When creating or updating BMCSettings under Validating Webhook", func() {

		It("should deny creation if an existing sibling referring to the same BMC has no ReadinessGates", func(ctx SpecContext) {
			By("Creating another BMCSettings with reference to existing referred BMC")
			BMCSettingsV2 := &baseboardv1alpha1.BMCSettings{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "test-bmc-",
				},
				Spec: baseboardv1alpha1.BMCSettingsSpec{
					BMCRef: &v1.LocalObjectReference{Name: "foo"},
					BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
						SettingsTemplate: api.SettingsTemplate{
							Version:                 "1.45.455b66-rev4",
							ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						},
					}},
			}
			Expect(validator.ValidateCreate(ctx, BMCSettingsV2)).Error().To(HaveOccurred())
		})

		It("should allow creation if every existing sibling referring to the same BMC already has ReadinessGates", func(ctx SpecContext) {
			By("Giving BMCSettingsV1 non-empty ReadinessGates")
			Eventually(Update(BMCSettingsV1, func() {
				BMCSettingsV1.Spec.ReadinessGates = []metalv1alpha1.ConditionRequirement{{Type: "SomeGate", RequiredStatus: metav1.ConditionTrue}}
			})).Should(Succeed())

			By("Creating another BMCSettings with reference to existing referred BMC")
			BMCSettingsV2 := &baseboardv1alpha1.BMCSettings{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "test-bmc-",
				},
				Spec: baseboardv1alpha1.BMCSettingsSpec{
					BMCRef: &v1.LocalObjectReference{Name: "foo"},
					BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
						SettingsTemplate: api.SettingsTemplate{
							Version:                 "1.45.455b66-rev4",
							ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						},
					}},
			}
			Expect(validator.ValidateCreate(ctx, BMCSettingsV2)).Error().ToNot(HaveOccurred())
		})

		It("should create if a referenced BMC is NOT duplicate", func() {
			By("Creating another BMCSetting for different BMCRef")
			BMCSettingsV2 := &baseboardv1alpha1.BMCSettings{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "test-",
				},
				Spec: baseboardv1alpha1.BMCSettingsSpec{
					BMCRef: &v1.LocalObjectReference{Name: "bar"},
					BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
						SettingsTemplate: api.SettingsTemplate{
							Version:                 "P70 v1.45 (12/06/2017)",
							ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						},
					}},
			}
			Expect(k8sClient.Create(ctx, BMCSettingsV2)).To(Succeed())
		})

		It("should deny update if an existing sibling referring to the same BMC has no ReadinessGates", func() {
			By("Creating another BMCSetting with different BMCRef")
			BMCSettingsV2 := &baseboardv1alpha1.BMCSettings{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "test-",
				},
				Spec: baseboardv1alpha1.BMCSettingsSpec{
					BMCRef: &v1.LocalObjectReference{Name: "bar"},
					BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
						SettingsTemplate: api.SettingsTemplate{
							Version:                 "P70 v1.45 (12/06/2017)",
							ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						},
					}},
			}
			Expect(k8sClient.Create(ctx, BMCSettingsV2)).To(Succeed())

			By("Updating an BMCSettingsV2 to refer to existing BMC")
			BMCSettingsV2Updated := BMCSettingsV2.DeepCopy()
			BMCSettingsV2Updated.Spec.BMCRef = BMCSettingsV1.Spec.BMCRef
			Expect(validator.ValidateUpdate(ctx, BMCSettingsV2, BMCSettingsV2Updated)).Error().To(HaveOccurred())
		})

		It("should allow update if every existing sibling referring to the same BMC already has ReadinessGates", func() {
			By("Giving BMCSettingsV1 non-empty ReadinessGates")
			Eventually(Update(BMCSettingsV1, func() {
				BMCSettingsV1.Spec.ReadinessGates = []metalv1alpha1.ConditionRequirement{{Type: "SomeGate", RequiredStatus: metav1.ConditionTrue}}
			})).Should(Succeed())

			By("Creating another BMCSetting with different BMCRef")
			BMCSettingsV2 := &baseboardv1alpha1.BMCSettings{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "test-",
				},
				Spec: baseboardv1alpha1.BMCSettingsSpec{
					BMCRef: &v1.LocalObjectReference{Name: "bar"},
					BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
						SettingsTemplate: api.SettingsTemplate{
							Version:                 "P70 v1.45 (12/06/2017)",
							ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						},
					}},
			}
			Expect(k8sClient.Create(ctx, BMCSettingsV2)).To(Succeed())

			By("Updating an BMCSettingsV2 to refer to existing BMC")
			BMCSettingsV2Updated := BMCSettingsV2.DeepCopy()
			BMCSettingsV2Updated.Spec.BMCRef = BMCSettingsV1.Spec.BMCRef
			Expect(validator.ValidateUpdate(ctx, BMCSettingsV2, BMCSettingsV2Updated)).Error().ToNot(HaveOccurred())
		})

		It("should update if a BMC referred is not referred by another", func() {
			By("Creating another BMCSetting with different BMCref")
			BMCSettingsV2 := &baseboardv1alpha1.BMCSettings{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "test-",
				},
				Spec: baseboardv1alpha1.BMCSettingsSpec{
					BMCRef: &v1.LocalObjectReference{Name: "bar"},
					BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
						SettingsTemplate: api.SettingsTemplate{
							Version:                 "P70 v1.45 (12/06/2017)",
							ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						},
					}},
			}
			Expect(k8sClient.Create(ctx, BMCSettingsV2)).To(Succeed())

			By("Updating an BMCSettingsV2 to refer to new BMC")
			BMCSettingsV2Updated := BMCSettingsV2.DeepCopy()
			BMCSettingsV2Updated.Spec.BMCRef = &v1.LocalObjectReference{Name: "new-bmc2"}
			Expect(validator.ValidateUpdate(ctx, BMCSettingsV2, BMCSettingsV2Updated)).Error().NotTo(HaveOccurred())
		})

		It("should not allow update when settings are in progress, but should allow forcing it", func() {
			By("Creating a Server referenced by the ServerMaintenance")
			server := &metalv1alpha1.Server{
				ObjectMeta: metav1.ObjectMeta{Name: "foo"},
				Spec:       metalv1alpha1.ServerSpec{SystemUUID: "38947555-7742-3448-3784-823347823834"},
			}
			Expect(k8sClient.Create(ctx, server)).To(Succeed())

			By("Creating a ServerMaintenance in InMaintenance state")
			sm := &maintenancev1alpha1.ServerMaintenance{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "test-sm-",
					Namespace:    metav1.NamespaceDefault,
				},
				Spec: maintenancev1alpha1.ServerMaintenanceSpec{
					Policy:    maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					ServerRef: &v1.LocalObjectReference{Name: "foo"},
				},
			}
			Expect(k8sClient.Create(ctx, sm)).To(Succeed())
			Eventually(UpdateStatus(sm, func() {
				sm.Status.State = maintenancev1alpha1.ServerMaintenanceStateInMaintenance
			})).Should(Succeed())

			By("Patching the BMCSettings V1 to InProgress state")
			Eventually(UpdateStatus(BMCSettingsV1, func() {
				BMCSettingsV1.Status.State = baseboardv1alpha1.BMCSettingsStateInProgress
			})).Should(Succeed())

			By("Setting ServerMaintenance reference on BMCSettings V1")
			Eventually(Update(BMCSettingsV1, func() {
				BMCSettingsV1.Spec.ServerMaintenanceRefs = []api.ServerMaintenanceRefItem{
					{ServerMaintenanceRef: &metalv1alpha1.ObjectReference{Name: sm.Name, Namespace: sm.Namespace}},
				}
			})).Should(Succeed())

			By("Updating an bmcSettings V1 spec, should fail to update when inProgress")
			bmcSettingsV1Updated := BMCSettingsV1.DeepCopy()
			bmcSettingsV1Updated.Spec.SettingsFlow = []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: map[string]string{"test": "value"}}}
			Expect(validator.ValidateUpdate(ctx, BMCSettingsV1, bmcSettingsV1Updated)).Error().To(HaveOccurred())

			By("Updating an bmcSettings V1 spec, should pass to update when inProgress with ForceUpdateResource finalizer")
			bmcSettingsV1Updated.Annotations = map[string]string{constants.OperationAnnotation: constants.OperationAnnotationForceUpdateInProgress}
			Expect(validator.ValidateUpdate(ctx, BMCSettingsV1, bmcSettingsV1Updated)).Error().ToNot(HaveOccurred())

			Eventually(UpdateStatus(BMCSettingsV1, func() {
				BMCSettingsV1.Status.State = baseboardv1alpha1.BMCSettingsStateApplied
			})).Should(Succeed())
			Eventually(UpdateStatus(sm, func() {
				sm.Status.State = maintenancev1alpha1.ServerMaintenanceStatePending
			})).Should(Succeed())
		})

		It("should refuse to delete while ServerMaintenance is active", func() {
			By("Creating a Server referenced by the ServerMaintenance")
			server := &metalv1alpha1.Server{
				ObjectMeta: metav1.ObjectMeta{Name: "foo"},
				Spec:       metalv1alpha1.ServerSpec{SystemUUID: "38947555-7742-3448-3784-823347823834"},
			}
			Expect(k8sClient.Create(ctx, server)).To(Succeed())

			By("Creating a ServerMaintenance in InMaintenance state")
			sm := &maintenancev1alpha1.ServerMaintenance{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "test-sm-",
					Namespace:    metav1.NamespaceDefault,
				},
				Spec: maintenancev1alpha1.ServerMaintenanceSpec{
					Policy:    maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					ServerRef: &v1.LocalObjectReference{Name: "foo"},
				},
			}
			Expect(k8sClient.Create(ctx, sm)).To(Succeed())
			Eventually(UpdateStatus(sm, func() {
				sm.Status.State = maintenancev1alpha1.ServerMaintenanceStateInMaintenance
			})).Should(Succeed())

			By("Patching the BMCSettings V1 to InProgress state")
			Eventually(UpdateStatus(BMCSettingsV1, func() {
				BMCSettingsV1.Status.State = baseboardv1alpha1.BMCSettingsStateInProgress
			})).Should(Succeed())

			By("Setting ServerMaintenance reference on BMCSettings V1")
			Eventually(Update(BMCSettingsV1, func() {
				BMCSettingsV1.Spec.ServerMaintenanceRefs = []api.ServerMaintenanceRefItem{
					{ServerMaintenanceRef: &metalv1alpha1.ObjectReference{Name: sm.Name, Namespace: sm.Namespace}},
				}
			})).Should(Succeed())

			By("Deleting the BMCSettings V1 should fail")
			Expect(k8sClient.Delete(ctx, BMCSettingsV1)).To(Not(Succeed()), fmt.Sprintf("BMCSettings state %v", BMCSettingsV1.Status.State))

			Eventually(UpdateStatus(BMCSettingsV1, func() {
				BMCSettingsV1.Status.State = baseboardv1alpha1.BMCSettingsStateApplied
			})).Should(Succeed())

			Eventually(UpdateStatus(sm, func() {
				sm.Status.State = maintenancev1alpha1.ServerMaintenanceStatePending
			})).Should(Succeed())
		})
	})

	var _ = Describe("MULTISTEP settings validation", func() {
		newSettings := func(key, value string) *baseboardv1alpha1.BMCSettings {
			return &baseboardv1alpha1.BMCSettings{
				Spec: baseboardv1alpha1.BMCSettingsSpec{
					BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
						SettingsTemplate: api.SettingsTemplate{
							SettingsFlow: []api.SettingsFlowItem{{
								Name: "syslog",
								Settings: map[string]string{
									key: value,
								},
								Priority: 1,
							}},
						},
					},
				},
			}
		}

		It("accepts an inline MULTISTEP definition", func() {
			settings := newSettings("MULTISTEP syslog-recipient-1",
				`{"verify":{"method":"GET","uri":"/redfish/v1/Managers/1/Recipients/1","expected":{"Name":"test"}},`+
					`"steps":[{"when":"NotFound","method":"POST","uri":"/redfish/v1/Managers/1/Recipients","body":{"Id":"1","Name":"test"}},`+
					`{"when":"Different","method":"PATCH","uri":"/redfish/v1/Managers/1/Recipients/1","body":{"Name":"test"}}]}`)
			Expect(validateResourceSettings(settings)).To(Succeed())
		})

		It("rejects an inline MULTISTEP definition without a PATCH step", func() {
			settings := newSettings("MULTISTEP syslog-recipient-1",
				`{"verify":{"method":"GET","uri":"/redfish/v1/Managers/1/Recipients/1","expected":{"Name":"test"}},`+
					`"steps":[{"when":"NotFound","method":"POST","uri":"/redfish/v1/Managers/1/Recipients","body":{"Id":"1","Name":"test"}}]}`)
			Expect(validateResourceSettings(settings)).To(HaveOccurred())
		})

		It("defers validation of a definition referenced via a variable", func() {
			settings := newSettings("MULTISTEP syslog-recipient-1", "$(SyslogWorkflow)")
			Expect(validateResourceSettings(settings)).To(Succeed())
		})
	})
})
