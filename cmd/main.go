// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ironcore-dev/metal-maintenance-operator/internal/cli"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/cmd/dns"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/configloader"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/controller/config"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/ignition"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/registry"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/server"
	metalv1alpha1bmc "github.com/ironcore-dev/metal-operator/bmc"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/ironcore-dev/controller-utils/conditionutils"
	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"
	discoveryv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/discovery/v1alpha1"
	maintenancev1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/maintenance/v1alpha1"
	readinessv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/readiness/v1alpha1"
	systemv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/system/v1alpha1"
	vendorconsolev1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/vendorconsole/v1alpha1"
	baseboardctrl "github.com/ironcore-dev/metal-maintenance-operator/internal/controller/baseboard"
	discoveryctrl "github.com/ironcore-dev/metal-maintenance-operator/internal/controller/discovery"
	maintenancectrl "github.com/ironcore-dev/metal-maintenance-operator/internal/controller/maintenance"
	readinessctrl "github.com/ironcore-dev/metal-maintenance-operator/internal/controller/readiness"
	systemctrl "github.com/ironcore-dev/metal-maintenance-operator/internal/controller/system"
	vendorconsolectrl "github.com/ironcore-dev/metal-maintenance-operator/internal/controller/vendorconsole"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/indexers"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/metrics"
	"github.com/ironcore-dev/metal-maintenance-operator/internal/token"
	utils "github.com/ironcore-dev/metal-maintenance-operator/internal/utils"
	webhookbaseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/internal/webhook/baseboard/v1alpha1"
	webhooksystemv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/internal/webhook/system/v1alpha1"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	// +kubebuilder:scaffold:imports
)

const maxFailedAutoRetryCount = 10

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(vendorconsolev1alpha1.AddToScheme(scheme))
	utilruntime.Must(readinessv1alpha1.AddToScheme(scheme))
	utilruntime.Must(baseboardv1alpha1.AddToScheme(scheme))
	utilruntime.Must(metalv1alpha1.AddToScheme(scheme))
	utilruntime.Must(maintenancev1alpha1.AddToScheme(scheme))
	utilruntime.Must(systemv1alpha1.AddToScheme(scheme))
	utilruntime.Must(discoveryv1alpha1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

// nolint:gocyclo
func main() {
	var metricsAddr string
	var metricsCertPath, metricsCertName, metricsCertKey string
	var webhookCertPath, webhookCertName, webhookCertKey string
	var webhookPort int
	var enableLeaderElection bool
	var leaderElectionNamespace string
	var probeAddr string
	var secureMetrics bool
	var enableHTTP2 bool
	var enableWebhooks bool
	var webhookServer webhook.Server
	var tlsOpts []func(*tls.Config)
	var sanitizationNamespace string
	var sanitizationImage string
	var sanitizationTolerations []metalv1alpha1.Toleration
	var enableDiscovery bool
	var discoveryNamespace string
	var probeImage string
	var probeOSImage string
	var probeEnableSSH bool
	var probeEnablePasswd bool
	var probeUser string
	var probeNTPServers string
	var registryURL string
	var registryBindAddress string
	var registryDataMaxAge time.Duration
	var registryResyncInterval time.Duration
	var reportBaseURL string
	var sanitizedServerAddress string
	var sanitizationTokenExpiry time.Duration
	var discoveryTokenExpiry time.Duration
	var managerNamespace string
	var configMapCacheNamespaces string
	var secretCacheNamespaces string
	var defaultProtocol string
	var skipCertValidation bool
	var resyncInterval time.Duration
	var biosSettingsTimeoutExpiry time.Duration
	var rebootTimeoutExpiry time.Duration
	var biosVersionTimeoutExpiry time.Duration
	var bmcVersionTimeoutExpiry time.Duration
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.StringVar(&leaderElectionNamespace, "leader-election-namespace", "",
		"Namespace used for leader election. Defaults to the pod namespace when running in-cluster.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	flag.StringVar(&webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	flag.StringVar(&webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	flag.IntVar(&webhookPort, "webhook-port", 9443, "Port the webhook server listens on. "+
		"Defaults to 9443. Set -1 to disable the webhook server.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	flag.StringVar(&sanitizationNamespace, "sanitization-namespace", "",
		"Namespace where sanitization ServerClaims are created.")
	flag.StringVar(&sanitizationImage, "sanitization-image", "", "OS image for the sanitization job.")
	cli.TolerationsVar(&sanitizationTolerations, "sanitization-tolerations", sanitizationTolerations,
		"Tolerations on the sanitization claim. Formatted key=[value]:effect.")
	flag.BoolVar(&enableDiscovery, "enable-discovery", false,
		"Enable the server discovery flow: claim Servers tainted with the Undiscovered taint, "+
			"boot metalprobe on them and record the reported data in Metadata objects.")
	flag.StringVar(&discoveryNamespace, "discovery-namespace", "",
		"Namespace where discovery ServerClaims, ignition secrets and Metadata objects are created. "+
			"Defaults to --manager-namespace.")
	flag.StringVar(&probeImage, "probe-image", "", "Image of the metalprobe agent run during discovery.")
	flag.StringVar(&probeOSImage, "probe-os-image", "", "OS image for the discovery boot of a Server.")
	flag.BoolVar(&probeEnableSSH, "probe-enable-ssh", false,
		"Generate a per-server ephemeral ECDSA SSH keypair and inject it into the discovery ignition. "+
			"The public and private key are stored in the server's ignition secret.")
	flag.BoolVar(&probeEnablePasswd, "probe-enable-passwd", false,
		"Generate a per-server random 16-char alphanumeric password and inject it into the discovery ignition. "+
			"The plaintext password is stored in the server's ignition secret.")
	flag.StringVar(&probeUser, "probe-user", "metal",
		"Username created in the discovery ignition when --probe-enable-ssh or --probe-enable-passwd is set. "+
			"Stored in the server's ignition secret under 'probe-user'.")
	flag.StringVar(&probeNTPServers, "probe-ntp-servers", "",
		"Space-separated NTP server hostnames to configure in the discovery ignition via systemd-timesyncd.")
	flag.StringVar(&registryURL, "registry-url", "", "Externally reachable URL of the discovery registry. "+
		"Falls back to the REGISTRY_ADDRESS env var and --registry-bind-address port.")
	flag.StringVar(&registryBindAddress, "registry-bind-address", ":10000",
		"Address the discovery registry HTTP server binds to.")
	flag.DurationVar(&registryDataMaxAge, "registry-data-max-age", 2*time.Minute,
		"Maximum age of registry data to accept for discovery completion.")
	flag.DurationVar(&registryResyncInterval, "registry-resync-interval", 10*time.Second,
		"Interval at which the registry is polled for new server discovery data.")
	flag.StringVar(&reportBaseURL, "report-base-url", "",
		"Base URL of the sanitization callback server "+
			"(e.g. http://metal-maintenance-operator.my-ns.svc.cluster.local:8082). "+
			"Sanitizers POST to <base-url>/<sanitizationUID> when done.")
	flag.StringVar(&sanitizedServerAddress, "sanitized-server-address", ":8082",
		"Address the sanitization callback HTTP server binds to. "+
			"Sanitizers running on bare metal POST here to report completion.")
	flag.DurationVar(&sanitizationTokenExpiry, "sanitization-token-expiry", 24*time.Hour,
		"How long a sanitization JWT token is valid. "+
			"Must exceed the longest expected sanitization (wipe) duration.")
	flag.DurationVar(&discoveryTokenExpiry, "discovery-token-expiry", 10*time.Minute,
		"How long a discovery JWT token is valid. "+
			"Should be longer than the maximum expected discovery boot duration.")
	flag.StringVar(&managerNamespace, "manager-namespace", "",
		"Namespace the manager runs in (used for BMC/BIOS controller secrets and boot configs).")
	flag.StringVar(&configMapCacheNamespaces, "configmap-cache-namespaces", "",
		"Comma-separated white-list of additional namespaces the manager's ConfigMap cache watches.")
	flag.StringVar(&secretCacheNamespaces, "secret-cache-namespaces", "",
		"Comma-separated white-list of namespaces the manager's Secret cache watches. When set, reads of Secrets "+
			"outside these namespaces through the manager client fail. "+
			"--manager-namespace and --sanitization-namespace are added automatically. "+
			"A non-empty value must name at least one namespace. Empty leaves the cache unrestricted.")
	flag.StringVar(&defaultProtocol, "default-protocol", string(metalv1alpha1.HTTPProtocolScheme),
		"Default BMC protocol scheme (e.g. https).")
	flag.BoolVar(&skipCertValidation, "skip-cert-validation", false,
		"Skip TLS certificate validation for BMC connections.")
	flag.DurationVar(&resyncInterval, "resync-interval", 2*time.Minute,
		"Resync interval for BMC/BIOS maintenance controllers.")
	var bootstrapRetryDelay time.Duration
	flag.DurationVar(&bootstrapRetryDelay, "bmcuser-bootstrap-retry-delay", 30*time.Second,
		"Back-off before re-attempting a BMCUser credential prove that has not yet succeeded "+
			"(e.g. a freshly created BMC account that does not authenticate immediately).")
	var defaultFailedAutoRetryCountInt int
	flag.IntVar(&defaultFailedAutoRetryCountInt, "default-failed-auto-retry-count", 3,
		"Number of automatic retries before a maintenance task is marked failed.")
	flag.DurationVar(&biosSettingsTimeoutExpiry, "bios-settings-timeout-expiry", 30*time.Minute,
		"Timeout for BIOS settings application before the task is considered expired.")
	flag.DurationVar(&rebootTimeoutExpiry, "reboot-timeout-expiry", 10*time.Minute,
		"Timeout waiting for a server to complete a reboot/power-cycle before the task is considered expired.")
	flag.DurationVar(&biosVersionTimeoutExpiry, "bios-version-timeout-expiry", 60*time.Minute,
		"Timeout for a BIOS version upgrade, measured from when the upgrade is issued until the new version "+
			"is verified, before the BIOSVersion is marked Failed. A value <= 0 disables the timeout.")
	flag.DurationVar(&bmcVersionTimeoutExpiry, "bmc-version-timeout-expiry", 60*time.Minute,
		"Timeout for a BMC version upgrade, measured from when the upgrade is issued until the new version "+
			"is verified, before the BMCVersion is marked Failed. A value <= 0 disables the timeout.")
	var minBMCResetInterval time.Duration
	flag.DurationVar(&minBMCResetInterval, "min-bmc-reset-interval", 24*time.Hour,
		"Minimum time that must have passed since a BMC's last completed reset to reissue another reset.")

	var dnsRecordTemplatePath string
	flag.StringVar(&dnsRecordTemplatePath, "dns-record-template-path", "",
		"Path to the DNS record template file. When set, a DNS record is created for each BMC using the template. "+
			"The template is a Go text/template that produces any Kubernetes resource YAML targeting a DNS CRD.")

	// FirmwareUpdate ConfigMap flags. When --firmwareupdate-config-name is
	// set, a live-reloading configloader.Loader watches the named ConfigMap
	// and the FirmwareUpdateReconciler prefers its values over its own
	// built-in defaults (ResyncInterval, DefaultFailedAutoRetryCount,
	// MaxRepositoryPasses, MinBMCResetInterval, ScheduledJobPowerOnTimeout,
	// RepositoryCheckInterval) for any field the ConfigMap sets, falling back
	// to those defaults otherwise. Empty (the default) disables the feature
	// entirely, leaving the FirmwareUpdate controller on its built-in
	// defaults.
	var (
		firmwareUpdateConfigName      string
		firmwareUpdateConfigNamespace string
	)
	flag.StringVar(&firmwareUpdateConfigName, "firmwareupdate-config-name", "",
		"Name of the ConfigMap holding FirmwareUpdate controller overrides. Leave empty (the default) to disable "+
			"ConfigMap-based overrides.")
	flag.StringVar(&firmwareUpdateConfigNamespace, "firmwareupdate-config-namespace", "",
		"Namespace of the FirmwareUpdate ConfigMap. Defaults to POD_NAMESPACE. Ignored when "+
			"--firmwareupdate-config-name is empty.")

	var (
		bmcUserConfigName      string
		bmcUserConfigNamespace string
	)
	flag.StringVar(&bmcUserConfigName, "bmcuser-config-name", "",
		"Name of the ConfigMap holding BMCUser password-policy overrides (per-vendor max length and special "+
			"characters, and the global fallback length). Leave empty (the default) to disable ConfigMap-based overrides.")
	flag.StringVar(&bmcUserConfigNamespace, "bmcuser-config-namespace", "",
		"Namespace of the BMCUser ConfigMap. Defaults to POD_NAMESPACE. Ignored when --bmcuser-config-name is empty.")

	opts := zap.Options{
		Development: true,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	if defaultFailedAutoRetryCountInt < 0 || defaultFailedAutoRetryCountInt > maxFailedAutoRetryCount {
		setupLog.Error(nil, "Failed to start FirmwareUpdate controller: invalid --default-failed-auto-retry-count value",
			"value", defaultFailedAutoRetryCountInt, "min", 0, "max", maxFailedAutoRetryCount)
		os.Exit(1)
	}

	if sanitizationNamespace == "" {
		setupLog.Error(nil, "Must specify --sanitization-namespace")
		os.Exit(1)
	}
	if sanitizationImage == "" {
		setupLog.Error(nil, "Must specify --sanitization-image")
		os.Exit(1)
	}
	if reportBaseURL == "" {
		setupLog.Error(nil, "Must specify --report-base-url")
		os.Exit(1)
	}
	if managerNamespace == "" {
		managerNamespace = os.Getenv("POD_NAMESPACE")
	}
	if managerNamespace == "" {
		setupLog.Error(nil, "Manager configuration omitted --manager-namespace and POD_NAMESPACE is not set")
		os.Exit(1)
	}
	secretCacheNS, err := parseSecretCacheNamespaces(secretCacheNamespaces)
	if err != nil {
		setupLog.Error(err, "Invalid --secret-cache-namespaces")
		os.Exit(1)
	}

	if discoveryNamespace == "" {
		discoveryNamespace = managerNamespace
	}

	if resyncInterval <= 0 {
		setupLog.Error(nil, "Must specify a positive --resync-interval")
		os.Exit(1)
	}

	if enableDiscovery {
		if registryResyncInterval <= 0 {
			setupLog.Error(nil, "Must specify a positive --registry-resync-interval when discovery is enabled")
			os.Exit(1)
		}
		if registryDataMaxAge <= 0 {
			setupLog.Error(nil, "Must specify a positive --registry-data-max-age when discovery is enabled")
			os.Exit(1)
		}
		if probeImage == "" {
			setupLog.Error(nil, "Must specify --probe-image when discovery is enabled")
			os.Exit(1)
		}
		if probeOSImage == "" {
			setupLog.Error(nil, "Must specify --probe-os-image when discovery is enabled")
			os.Exit(1)
		}
		if registryURL == "" {
			registryAddr := os.Getenv("REGISTRY_ADDRESS")
			if registryAddr == "" {
				setupLog.Error(nil, "Must specify --registry-url or REGISTRY_ADDRESS when discovery is enabled")
				os.Exit(1)
			}
			registryURL, err = registryFallbackURL(registryAddr, registryBindAddress)
			if err != nil {
				setupLog.Error(err, "Invalid --registry-bind-address")
				os.Exit(1)
			}
		}
	}

	if firmwareUpdateConfigName != "" && firmwareUpdateConfigNamespace == "" {
		firmwareUpdateConfigNamespace = os.Getenv("POD_NAMESPACE")
		if firmwareUpdateConfigNamespace == "" {
			setupLog.Error(nil,
				"FirmwareUpdate ConfigMap namespace resolution failed: neither "+
					"--firmwareupdate-config-namespace nor POD_NAMESPACE is set")
			os.Exit(1)
		}
	}

	if bmcUserConfigName != "" && bmcUserConfigNamespace == "" {
		bmcUserConfigNamespace = os.Getenv("POD_NAMESPACE")
		if bmcUserConfigNamespace == "" {
			setupLog.Error(nil,
				"BMCUser ConfigMap namespace resolution failed: neither "+
					"--bmcuser-config-namespace nor POD_NAMESPACE is set")
			os.Exit(1)
		}
	}

	dnsRecordTemplate := ""
	if dnsRecordTemplatePath != "" {
		var err error
		dnsRecordTemplate, err = dns.LoadTemplate(dnsRecordTemplatePath)
		if err != nil {
			setupLog.Error(err, "Unable to load DNS record template")
			os.Exit(1)
		}
		setupLog.Info("Loaded DNS record template", "path", dnsRecordTemplatePath)
	}
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	enableWebhooks = os.Getenv("ENABLE_WEBHOOKS") != "false"
	if enableWebhooks {
		webhookServerOptions := webhook.Options{
			TLSOpts: tlsOpts,
			Port:    webhookPort,
		}
		if len(webhookCertPath) > 0 {
			setupLog.Info("Initializing webhook certificate watcher using provided certificates",
				"webhook-cert-path", webhookCertPath, "webhook-cert-name", webhookCertName, "webhook-cert-key", webhookCertKey)
			webhookServerOptions.CertDir = webhookCertPath
			webhookServerOptions.CertName = webhookCertName
			webhookServerOptions.KeyName = webhookCertKey
		}
		webhookServer = webhook.NewServer(webhookServerOptions)
	}

	// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. The Metrics options configure the server.
	// More info:
	// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/server
	// - https://book.kubebuilder.io/reference/metrics.html
	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service accounts
		// can access the metrics endpoint. The RBAC are configured in 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/filters#WithAuthenticationAndAuthorization
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// If the certificate is not specified, controller-runtime will automatically
	// generate self-signed certificates for the metrics server. While convenient for development and testing,
	// this setup is not recommended for production.
	//
	// TODO(user): If you enable certManager, uncomment the following lines:
	// - [METRICS-WITH-CERTS] at config/default/kustomization.yaml to generate and use certificates
	// managed by cert-manager for the metrics server.
	// - [PROMETHEUS-WITH-CERTS] at config/prometheus/kustomization.yaml for TLS certification.
	if len(metricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)
		metricsServerOptions.CertDir = metricsCertPath
		metricsServerOptions.CertName = metricsCertName
		metricsServerOptions.KeyName = metricsCertKey
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                  scheme,
		Metrics:                 metricsServerOptions,
		WebhookServer:           webhookServer,
		HealthProbeBindAddress:  probeAddr,
		LeaderElection:          enableLeaderElection,
		LeaderElectionID:        "88d880f0.metal.ironcore.dev",
		LeaderElectionNamespace: leaderElectionNamespace,
		Cache: cache.Options{
			ByObject: cacheByObject(
				configMapCacheByObject(
					splitAndTrim(configMapCacheNamespaces),
					namedConfigMapRefs(
						firmwareUpdateConfigNamespace, firmwareUpdateConfigName,
						bmcUserConfigNamespace, bmcUserConfigName,
					)...,
				),
				secretCacheByObject(
					secretCacheNS,
					managerNamespace, sanitizationNamespace,
				),
			),
		},
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		// LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	accessor := conditionutils.NewAccessor(conditionutils.AccessorOptions{})
	bmcOpts := metalv1alpha1bmc.Options{
		BasicAuth:            true,
		PowerPollingInterval: 5 * time.Second,
		PowerPollingTimeout:  2 * time.Minute,
	}
	protocol := metalv1alpha1.ProtocolScheme(defaultProtocol)

	const hmacKeyName = "metal-maintenance-operator-hmac-key"
	const sanitizationSigningKeyName = "metal-maintenance-operator-sanitization-signing-key"
	bootstrapClient, err := client.New(mgr.GetConfig(), client.Options{Scheme: mgr.GetScheme()})
	if err != nil {
		setupLog.Error(err, "Failed to create bootstrap client for HMAC signing key")
		os.Exit(1)
	}
	hmacKey, err := utils.EnsureHMACKey(context.Background(), bootstrapClient, managerNamespace, hmacKeyName)
	if err != nil {
		setupLog.Error(err, "Failed to ensure HMAC signing key")
		os.Exit(1)
	}
	sanitizationSigningKey, err := utils.EnsureSigningKey(
		context.Background(), bootstrapClient, managerNamespace, sanitizationSigningKeyName)
	if err != nil {
		setupLog.Error(err, "Failed to ensure sanitization signing key")
		os.Exit(1)
	}
	discoverySigningKey, err := utils.EnsureSigningKey(
		context.Background(), bootstrapClient, managerNamespace, token.DiscoveryTokenSigningSecretName)
	if err != nil {
		setupLog.Error(err, "Failed to ensure discovery signing key")
		os.Exit(1)
	}

	if err = (&vendorconsolectrl.ConsoleReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create Console controller")
		os.Exit(1)
	}

	if enableDiscovery {
		registryServer := registry.NewServer(ctrl.Log.WithName("registry"), registryBindAddress, discoverySigningKey)
		if err := mgr.Add(registryServer); err != nil {
			setupLog.Error(err, "Unable to add registry server runnable")
			os.Exit(1)
		}

		if err = (&discoveryctrl.ServerDiscoveryReconciler{
			Client:             mgr.GetClient(),
			Scheme:             mgr.GetScheme(),
			DiscoveryNamespace: discoveryNamespace,
			ProbeOSImage:       probeOSImage,
			IgnitionProvider: (&ignition.DiscoveryProvider{
				ProbeImage:   probeImage,
				RegistryURL:  registryURL,
				EnableSSH:    probeEnableSSH,
				EnablePasswd: probeEnablePasswd,
				User:         probeUser,
				SigningKey:   discoverySigningKey,
				TokenExpiry:  discoveryTokenExpiry,
				NTPServers:   probeNTPServers,
			}).Ignition,
			IgnitionSecretNeedsUpdate: func(secret *corev1.Secret) bool {
				return len(discoverySigningKey) > 0 &&
					!bytes.Contains(secret.Data["ignition"], []byte("--registry-token="))
			},
			Registry:           registryServer,
			RegistryDataMaxAge: registryDataMaxAge,
			ResyncInterval:     registryResyncInterval,
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "Unable to create ServerDiscovery controller")
			os.Exit(1)
		}
		setupLog.Info("Enabled server discovery", "registryURL", registryURL)
	}

	if err = (&maintenancectrl.ServerSanitizationReconciler{
		Client:                  mgr.GetClient(),
		Scheme:                  mgr.GetScheme(),
		SanitizationNamespace:   sanitizationNamespace,
		SanitizationImage:       sanitizationImage,
		SanitizationTolerations: sanitizationTolerations,
		SigningKey:              sanitizationSigningKey,
		TokenExpiry:             sanitizationTokenExpiry,
		SanitizationIgnitionProvider: (&ignition.SanitizationProvider{
			ReportBaseURL: reportBaseURL,
			SigningKey:    sanitizationSigningKey,
			TokenExpiry:   sanitizationTokenExpiry,
		}).Ignition,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create ServerSanitization controller")
		os.Exit(1)
	}

	if err = (&server.SanitizedHandler{
		Client:                mgr.GetClient(),
		SanitizationNamespace: sanitizationNamespace,
		Address:               sanitizedServerAddress,
		SigningKey:            sanitizationSigningKey,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create Sanitized handler")
		os.Exit(1)
	}

	if err = (&readinessctrl.ServerWiringReconciler{
		Client:             mgr.GetClient(),
		Scheme:             mgr.GetScheme(),
		DiscoveryNamespace: discoveryNamespace,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create ServerWiring controller")
		os.Exit(1)
	}

	// Registers every field indexer used across the operator's reconcilers
	// (ServerMaintenance/BIOSSettings by ServerRef, BMCSettings/Server by
	// BMCRef) in one place.
	if err := indexers.RegisterAll(context.Background(), mgr.GetFieldIndexer()); err != nil {
		setupLog.Error(err, "Manager failed to register field indexers")
		os.Exit(1)
	}

	if err = (&maintenancectrl.ServerMaintenanceReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create ServerMaintenance controller")
		os.Exit(1)
	}

	if err = (&baseboardctrl.BMCSettingsReconciler{
		Client:                      mgr.GetClient(),
		ManagerNamespace:            managerNamespace,
		DefaultProtocol:             protocol,
		SkipCertValidation:          skipCertValidation,
		Scheme:                      mgr.GetScheme(),
		ResyncInterval:              resyncInterval,
		Conditions:                  accessor,
		BMCOptions:                  bmcOpts,
		DefaultFailedAutoRetryCount: int32(defaultFailedAutoRetryCountInt),
		HMACKey:                     hmacKey,
		MinBMCResetInterval:         minBMCResetInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create BMCSettings controller")
		os.Exit(1)
	}

	if err = (&baseboardctrl.BMCVersionReconciler{
		Client:                      mgr.GetClient(),
		ManagerNamespace:            managerNamespace,
		DefaultProtocol:             protocol,
		SkipCertValidation:          skipCertValidation,
		Scheme:                      mgr.GetScheme(),
		ResyncInterval:              resyncInterval,
		Conditions:                  accessor,
		BMCOptions:                  bmcOpts,
		DefaultFailedAutoRetryCount: int32(defaultFailedAutoRetryCountInt),
		UpgradeTimeoutExpiry:        bmcVersionTimeoutExpiry,
		MinBMCResetInterval:         minBMCResetInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create BMCVersion controller")
		os.Exit(1)
	}

	if err = (&baseboardctrl.BMCCertificateReconciler{
		Client:             mgr.GetClient(),
		ManagerNamespace:   managerNamespace,
		DefaultProtocol:    protocol,
		SkipCertValidation: skipCertValidation,
		Scheme:             mgr.GetScheme(),
		ResyncInterval:     resyncInterval,
		Conditions:         accessor,
		BMCOptions:         bmcOpts,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create BMCCertificate controller")
		os.Exit(1)
	}

	if err = (&baseboardctrl.BMCSettingsSetReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create BMCSettingsSet controller")
		os.Exit(1)
	}

	if err = (&baseboardctrl.BMCVersionSetReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create BMCVersionSet controller")
		os.Exit(1)
	}

	if err = (&systemctrl.BIOSSettingsReconciler{
		Client:                      mgr.GetClient(),
		ManagerNamespace:            managerNamespace,
		DefaultProtocol:             protocol,
		SkipCertValidation:          skipCertValidation,
		Scheme:                      mgr.GetScheme(),
		ResyncInterval:              resyncInterval,
		Conditions:                  accessor,
		BMCOptions:                  bmcOpts,
		DefaultFailedAutoRetryCount: int32(defaultFailedAutoRetryCountInt),
		TimeoutExpiry:               biosSettingsTimeoutExpiry,
		RebootTimeoutExpiry:         rebootTimeoutExpiry,
		MinBMCResetInterval:         minBMCResetInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create BIOSSettings controller")
		os.Exit(1)
	}

	if err = (&systemctrl.BIOSVersionReconciler{
		Client:                      mgr.GetClient(),
		ManagerNamespace:            managerNamespace,
		DefaultProtocol:             protocol,
		SkipCertValidation:          skipCertValidation,
		Scheme:                      mgr.GetScheme(),
		ResyncInterval:              resyncInterval,
		Conditions:                  accessor,
		BMCOptions:                  bmcOpts,
		DefaultFailedAutoRetryCount: int32(defaultFailedAutoRetryCountInt),
		RebootTimeoutExpiry:         rebootTimeoutExpiry,
		UpgradeTimeoutExpiry:        biosVersionTimeoutExpiry,
		MinBMCResetInterval:         minBMCResetInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create BIOSVersion controller")
		os.Exit(1)
	}

	var firmwareUpdateConfigLoader *configloader.Loader[config.FirmwareUpdateConfig]
	if firmwareUpdateConfigName != "" && firmwareUpdateConfigNamespace != "" {
		firmwareUpdateConfigLoader = &configloader.Loader[config.FirmwareUpdateConfig]{
			Cache:     mgr.GetCache(),
			Client:    mgr.GetClient(),
			Namespace: firmwareUpdateConfigNamespace,
			Name:      firmwareUpdateConfigName,
			Parse:     config.ParseFirmwareUpdateConfig,
			Log:       ctrl.Log.WithName("firmwareupdate-config-loader"),
		}
		if err := mgr.Add(firmwareUpdateConfigLoader); err != nil {
			setupLog.Error(err, "Unable to register FirmwareUpdate ConfigMap loader")
			os.Exit(1)
		}
		setupLog.Info("Enabled FirmwareUpdate ConfigMap overrides",
			"configMap", firmwareUpdateConfigNamespace+"/"+firmwareUpdateConfigName)
	}

	if err = (&systemctrl.FirmwareUpdateReconciler{
		Client:             mgr.GetClient(),
		ManagerNamespace:   managerNamespace,
		DefaultProtocol:    protocol,
		SkipCertValidation: skipCertValidation,
		Scheme:             mgr.GetScheme(),
		Conditions:         accessor,
		BMCOptions:         bmcOpts,
		ConfigLoader:       firmwareUpdateConfigLoader,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create FirmwareUpdate controller")
		os.Exit(1)
	}

	if err = (&systemctrl.BIOSSettingsSetReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create BIOSSettingsSet controller")
		os.Exit(1)
	}

	if err = (&systemctrl.BIOSVersionSetReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create BIOSVersionSet controller")
		os.Exit(1)
	}

	if err = (&systemctrl.FirmwareUpdateSetReconciler{
		Client:         mgr.GetClient(),
		Scheme:         mgr.GetScheme(),
		ResyncInterval: resyncInterval,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Unable to create FirmwareUpdateSet controller")
		os.Exit(1)
	}

	if enableWebhooks {
		if err = webhookbaseboardv1alpha1.SetupBMCSettingsWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to set up BMCSettings webhook")
			os.Exit(1)
		}

		if err = webhookbaseboardv1alpha1.SetupBMCVersionWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to set up BMCVersion webhook")
			os.Exit(1)
		}

		if err = webhookbaseboardv1alpha1.SetupBMCUserWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to set up BMCUser webhook")
			os.Exit(1)
		}

		if err = webhooksystemv1alpha1.SetupBIOSSettingsWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to set up BIOSSettings webhook")
			os.Exit(1)
		}

		if err = webhooksystemv1alpha1.SetupBIOSVersionWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to set up BIOSVersion webhook")
			os.Exit(1)
		}

		if err = webhooksystemv1alpha1.SetupFirmwareUpdateWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to set up FirmwareUpdate webhook")
			os.Exit(1)
		}
	}

	var bmcUserConfigLoader *configloader.Loader[config.BMCUserConfig]
	if bmcUserConfigName != "" && bmcUserConfigNamespace != "" {
		bmcUserConfigLoader = &configloader.Loader[config.BMCUserConfig]{
			Cache:     mgr.GetCache(),
			Client:    mgr.GetClient(),
			Namespace: bmcUserConfigNamespace,
			Name:      bmcUserConfigName,
			Parse:     config.ParseBMCUserConfig,
			Log:       ctrl.Log.WithName("bmcuser-config-loader"),
		}
		if err := mgr.Add(bmcUserConfigLoader); err != nil {
			setupLog.Error(err, "Unable to register BMCUser ConfigMap loader")
			os.Exit(1)
		}
		setupLog.Info("Enabled BMCUser ConfigMap overrides",
			"configMap", bmcUserConfigNamespace+"/"+bmcUserConfigName)
	}

	if err = (&baseboardctrl.BMCUserReconciler{
		Client:              mgr.GetClient(),
		Scheme:              mgr.GetScheme(),
		ManagerNamespace:    managerNamespace,
		DefaultProtocol:     protocol,
		SkipCertValidation:  skipCertValidation,
		BMCOptions:          bmcOpts,
		BootstrapRetryDelay: bootstrapRetryDelay,
		ConfigLoader:        bmcUserConfigLoader,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create BMCUser controller")
		os.Exit(1)
	}
	if err = (&baseboardctrl.BMCUserSetReconciler{
		Client:             mgr.GetClient(),
		Scheme:             mgr.GetScheme(),
		ManagerNamespace:   managerNamespace,
		ResyncInterval:     resyncInterval,
		DefaultProtocol:    protocol,
		SkipCertValidation: skipCertValidation,
		BMCOptions:         bmcOpts,
		ConfigLoader:       bmcUserConfigLoader,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create BMCUserSet controller")
		os.Exit(1)
	}
	if err = (&baseboardctrl.BMCUserRotationReconciler{
		Client:             mgr.GetClient(),
		Scheme:             mgr.GetScheme(),
		DefaultProtocol:    protocol,
		SkipCertValidation: skipCertValidation,
		BMCOptions:         bmcOpts,
		ResyncInterval:     resyncInterval,
		ConfigLoader:       bmcUserConfigLoader,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create BMCUserRotation controller")
		os.Exit(1)
	}

	if dnsRecordTemplate != "" {
		if err = (&baseboardctrl.BMCDNSRecordReconciler{
			Client:            mgr.GetClient(),
			Scheme:            mgr.GetScheme(),
			ManagerNamespace:  managerNamespace,
			DNSRecordTemplate: dnsRecordTemplate,
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "Unable to create BMCDNSRecord controller")
			os.Exit(1)
		}
		setupLog.Info("Enabled BMC DNS record creation")
	}
	// +kubebuilder:scaffold:builder

	if err := metrics.NewFirmwareStateCollector(mgr.GetClient(), ctrlmetrics.Registry); err != nil {
		setupLog.Error(err, "Unable to register FirmwareStateCollector")
		os.Exit(1)
	}
	if err := metrics.NewSettingsStateCollector(mgr.GetClient(), ctrlmetrics.Registry); err != nil {
		setupLog.Error(err, "Unable to register SettingsStateCollector")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

// namedConfigMapRef identifies a single ConfigMap (namespace+name) the
// manager's cache should be able to field-selector-restrict to.
type namedConfigMapRef struct {
	Namespace string
	Name      string
}

// namedConfigMapRefs builds the list of namedConfigMapRefs for
// configMapCacheByObject from each feature's namespace/name pair.
// Incompletely-configured features are silently skipped.
func namedConfigMapRefs(
	firmwareUpdateConfigNS, firmwareUpdateConfigName string,
	bmcUserConfigNS, bmcUserConfigName string,
) []namedConfigMapRef {
	var refs []namedConfigMapRef
	if firmwareUpdateConfigName != "" && firmwareUpdateConfigNS != "" {
		refs = append(refs, namedConfigMapRef{Namespace: firmwareUpdateConfigNS, Name: firmwareUpdateConfigName})
	}
	if bmcUserConfigName != "" && bmcUserConfigNS != "" {
		refs = append(refs, namedConfigMapRef{Namespace: bmcUserConfigNS, Name: bmcUserConfigName})
	}
	return refs
}

// configMapCacheByObject returns a ByObject map that restricts the manager's
// ConfigMap informer to an explicit allow-list of namespaces: each entry in
// namedRefs (field-selector restricted to that single ConfigMap's name) plus
// extraNamespaces (e.g. "kube-system", via --configmap-cache-namespaces),
// which BMCSettings/BIOSSettings configMapKeyRef variables may reference.
//
// Field selectors can't OR multiple literal ConfigMap names together, so if
// two namedRefs share the same namespace with different names, that
// namespace falls back to unrestricted access (same as an extraNamespaces
// entry) rather than silently dropping one of them.
func configMapCacheByObject(extraNamespaces []string, namedRefs ...namedConfigMapRef) map[client.Object]cache.ByObject {
	namespaces := map[string]cache.Config{}
	for _, ref := range namedRefs {
		newSelector := fields.OneTermEqualSelector("metadata.name", ref.Name)
		if existing, ok := namespaces[ref.Namespace]; ok {
			if existing.FieldSelector == nil || existing.FieldSelector.String() != newSelector.String() {
				namespaces[ref.Namespace] = cache.Config{}
				continue
			}
		}
		namespaces[ref.Namespace] = cache.Config{
			FieldSelector: newSelector,
		}
	}
	for _, ns := range extraNamespaces {
		if ns == "" {
			continue
		}
		// Overwrite any existing entry (e.g. a field-selector-restricted
		// namedRefs entry) so an explicitly opted-in namespace always gets
		// unrestricted access, even when it duplicates one of namedRefs'
		// namespaces.
		namespaces[ns] = cache.Config{}
	}
	if len(namespaces) == 0 {
		return nil
	}
	return map[client.Object]cache.ByObject{
		&corev1.ConfigMap{}: {
			Namespaces: namespaces,
		},
	}
}

// secretCacheByObject restricts the manager's Secret informer to extraNamespaces plus alwaysNamespaces
// (the namespaces the operator itself needs). A Secret outside them cannot be read through the
// manager's client. An empty extraNamespaces means no restriction, so existing setups keep working.
func secretCacheByObject(extraNamespaces []string, alwaysNamespaces ...string) map[client.Object]cache.ByObject {
	if len(extraNamespaces) == 0 {
		return nil
	}
	namespaces := map[string]cache.Config{}
	for _, ns := range append(slices.Clone(extraNamespaces), alwaysNamespaces...) {
		if ns != "" {
			namespaces[ns] = cache.Config{}
		}
	}
	return map[client.Object]cache.ByObject{
		&corev1.Secret{}: {Namespaces: namespaces},
	}
}

// cacheByObject merges ByObject maps, skipping nil ones; it returns nil if all are nil.
func cacheByObject(maps ...map[client.Object]cache.ByObject) map[client.Object]cache.ByObject {
	var merged map[client.Object]cache.ByObject
	for _, m := range maps {
		for obj, byObject := range m {
			if merged == nil {
				merged = map[client.Object]cache.ByObject{}
			}
			merged[obj] = byObject
		}
	}
	return merged
}

func registryFallbackURL(host, bindAddress string) (string, error) {
	_, port, err := net.SplitHostPort(bindAddress)
	if err != nil {
		return "", err
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

// parseSecretCacheNamespaces parses --secret-cache-namespaces. A non-empty value that names no namespace is
// rejected so a typo cannot silently leave the Secret cache unrestricted.
func parseSecretCacheNamespaces(s string) ([]string, error) {
	namespaces := splitAndTrim(s)
	if s != "" && len(namespaces) == 0 {
		return nil, fmt.Errorf("value %q names no namespace; leave the flag empty to keep the Secret cache unrestricted", s)
	}
	return namespaces, nil
}

// splitAndTrim splits a comma-separated list, trims whitespace from each
// element, and drops empty elements.
func splitAndTrim(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
