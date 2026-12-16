// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package baseboard

import (
	"context"
	"errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "sigs.k8s.io/controller-runtime/pkg/envtest/komega"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ironcore-dev/controller-utils/metautils"
	"github.com/ironcore-dev/metal-maintenance-operator/api"
	baseboardv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/baseboard/v1alpha1"
	maintenancev1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/maintenance/v1alpha1"
	"github.com/ironcore-dev/metal-maintenance-operator/bmc"
	constants "github.com/ironcore-dev/metal-maintenance-operator/internal/constants"
	testutils "github.com/ironcore-dev/metal-maintenance-operator/internal/testutil"
	bmcutils "github.com/ironcore-dev/metal-maintenance-operator/pkg/bmcutils"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	"github.com/stmcginnis/gofish/schemas"
)

type flowDiffTestClient struct {
	attributes schemas.SettingsAttributes
}

// FetchETags satisfies the BMC client interface; returns nil for unit tests that don't exercise ETag fetching.
func (c *flowDiffTestClient) FetchETags(context.Context, []string) (map[string]string, error) {
	return nil, nil
}

// GetBMCAttributeValues returns the pre-seeded attribute values for the requested keys.
func (c *flowDiffTestClient) GetBMCAttributeValues(_ context.Context, req bmc.GetBMCAttributeValuesRequest) (schemas.SettingsAttributes, error) {
	current := make(schemas.SettingsAttributes, len(req.Attributes))
	for key := range req.Attributes {
		if value, ok := c.attributes[key]; ok {
			current[key] = value
		}
	}
	return current, nil
}

var _ = Describe("BMCSettings Controller", func() {
	ns := SetupTest(nil)

	var (
		server    *metalv1alpha1.Server
		bmc       *metalv1alpha1.BMC
		bmcSecret *metalv1alpha1.BMCSecret
	)

	BeforeEach(func(ctx SpecContext) {
		By("Creating a BMCSecret")
		bmcSecret = &metalv1alpha1.BMCSecret{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-secret-",
			},
			Data: map[string][]byte{
				metalv1alpha1.BMCSecretUsernameKeyName: []byte("foo"),
				metalv1alpha1.BMCSecretPasswordKeyName: []byte("bar"),
			},
		}
		Expect(k8sClient.Create(ctx, bmcSecret)).To(Succeed())

		By("Creating a BMC resource")
		bmc = &metalv1alpha1.BMC{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-",
			},
			Spec: metalv1alpha1.BMCSpec{
				Endpoint: &metalv1alpha1.InlineEndpoint{
					IP:         metalv1alpha1.MustParseIP(MockServerIP),
					MACAddress: "23:11:8A:33:CF:EA",
				},
				Protocol: metalv1alpha1.Protocol{
					Name: metalv1alpha1.ProtocolRedfishLocal,
					Port: MockServerPort,
				},
				BMCSecretRef: v1.LocalObjectReference{
					Name: bmcSecret.Name,
				},
			},
		}
		Expect(k8sClient.Create(ctx, bmc)).To(Succeed())

		By("Ensuring that the Server resource will be created")
		server = &metalv1alpha1.Server{
			ObjectMeta: metav1.ObjectMeta{
				Name: bmcutils.GetServerNameFromBMCandIndex(0, bmc),
			},
			Spec: metalv1alpha1.ServerSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
			},
		}
		Expect(k8sClient.Create(ctx, server)).To(Succeed())

		By("Ensuring that the Server is in an available state")
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateAvailable
		})).Should(Succeed())

		Eventually(UpdateStatus(bmc, func() {
			bmc.Status.State = metalv1alpha1.BMCStateEnabled
		})).Should(Succeed())

		// The version gate in the controller requires bmc.Status.FirmwareVersion to match
		// spec.version. The sim-bmc controller populates it asynchronously from the mock, so wait
		// for it here to keep the version gate from parking tests in Pending under load.
		Eventually(Object(bmc)).Should(HaveField("Status.FirmwareVersion", mockUpServerBMCVersion))
	})

	AfterEach(func(ctx SpecContext) {
		Expect(k8sClient.Delete(ctx, bmc)).To(Succeed())
		// The simulated BMC controller deletes its discovered Server on BMC
		// deletion, so the Server may already be gone by the time we get here.
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, server))).To(Succeed())
		Expect(k8sClient.Delete(ctx, bmcSecret)).To(Succeed())
		EnsureCleanState()
		mockServers[0].ResetBMCSettings("BMC")
	})

	It("should successfully patch BMCSettings reference to referred BMC", func(ctx SpecContext) {
		By("Creating a BMCSettings")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				}},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		Eventually(Object(settings)).Should(SatisfyAny(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		// cleanup
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
	})

	It("should move to completed if no BMCSettings changes to referred BMC", func(ctx SpecContext) {
		By("Creating a BMCSettings")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-nochange",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				}},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Deleting the BMCSettings")
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
	})

	It("should update the setting if BMCSettings changes requested in Available State", func(ctx SpecContext) {
		bmcSetting := map[string]string{"abc": "changed-bmc-setting"}

		By("update the server state to Available state")
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateAvailable
			server.Status.PowerState = metalv1alpha1.ServerOffPowerState
		})).Should(Succeed())

		By("Creating a BMCSettings")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-change",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				}},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings has reached next state")
		Eventually(Object(settings)).Should(SatisfyAny(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateInProgress),
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Ensuring that the Maintenance resource has been deleted")
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))
		Consistently(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))
		Consistently(Object(settings)).Should(SatisfyAll(
			HaveField("Spec.ServerMaintenanceRefs", BeNil()),
		))

		By("Deleting the BMCSettings")
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())

		// cleanup
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should create maintenance and wait for its approval before applying settings", func(ctx SpecContext) {
		bmcSetting := map[string]string{"abc": "changed-to-req-server-maintenance-through-ownerapproved"}

		// Put server in reserved state and create a BMC setting with OwnerApproved policy that needs reboot
		By("Creating an Ignition secret")
		ignitionSecret := &v1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:    ns.Name,
				GenerateName: "test-",
			},
			Data: nil,
		}
		Expect(k8sClient.Create(ctx, ignitionSecret)).To(Succeed())

		By("Creating a ServerClaim")
		serverClaim := &metalv1alpha1.ServerClaim{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:    ns.Name,
				GenerateName: "test-",
			},
			Spec: metalv1alpha1.ServerClaimSpec{
				Power:             metalv1alpha1.PowerOn,
				ServerRef:         &v1.LocalObjectReference{Name: server.Name},
				IgnitionSecretRef: &v1.LocalObjectReference{Name: ignitionSecret.Name},
				Image:             "foo:bar",
			},
		}
		Expect(k8sClient.Create(ctx, serverClaim)).To(Succeed())

		By("Ensuring that the Server has been claimed")
		Eventually(Update(server, func() {
			server.Spec.ServerClaimRef = &metalv1alpha1.ImmutableObjectReference{
				Name:      serverClaim.Name,
				Namespace: serverClaim.Namespace,
			}
		})).Should(Succeed())
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateReserved
		})).Should(Succeed())

		By("Creating a BMCSettings")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-change",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyOwnerApproval,
					},
				}},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		Eventually(Object(settings)).Should(SatisfyAny(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateInProgress),
		))

		By("Ensuring that the Maintenance resource has been created")
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", HaveLen(1)))

		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns.Name,
				Name:      serverMaintenanceList.Items[0].Name,
			},
		}
		Eventually(Get(serverMaintenance)).Should(Succeed())

		By("Ensuring that the Maintenance resource has been referenced by BMCSettings resource")
		Eventually(Object(settings)).Should(
			HaveField("Spec.ServerMaintenanceRefs",
				[]api.ServerMaintenanceRefItem{{
					ServerMaintenanceRef: &metalv1alpha1.ObjectReference{
						Namespace: serverMaintenance.Namespace,
						Name:      serverMaintenance.Name,
					}}}),
		)

		Eventually(Object(settings)).Should(SatisfyAny(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateInProgress),
		))

		By("Approving the maintenance")
		Eventually(Update(serverClaim, func() {
			metautils.SetAnnotation(serverClaim, maintenancev1alpha1.ServerMaintenanceApprovedLabelKey, trueValue)
			metautils.SetLabel(serverClaim, maintenancev1alpha1.ServerMaintenanceApprovedLabelKey, trueValue)
		})).Should(Succeed())

		Eventually(Object(settings)).Should(SatisfyAny(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateInProgress),
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Ensuring that the Maintenance resource has been deleted")
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))
		Consistently(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))
		Consistently(Object(settings)).Should(SatisfyAll(
			HaveField("Spec.ServerMaintenanceRefs", BeNil()),
		))

		By("Deleting the BMCSettings")
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())

		// cleanup
		Expect(k8sClient.Delete(ctx, serverClaim)).To(Succeed())
		Eventually(Update(server, func() {
			server.Spec.ServerClaimRef = nil
		})).Should(Succeed())
		Eventually(Object(server)).Should(SatisfyAll(
			testutils.ServerNotParked,
			HaveField("Status.State", Not(Equal(metalv1alpha1.ServerStateReserved))),
		))
	})

	It("should wait for upgrade and reconcile when BMCSettings version is correct", func(ctx SpecContext) {
		bmcSetting := map[string]string{"fooreboot": "145"}

		By("Updating the server state to Available")
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateAvailable
			server.Status.PowerState = metalv1alpha1.ServerOffPowerState
		})).Should(Succeed())

		By("Creating a BMCSettings")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-upgrade",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "2.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				}},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings resource state is Pending while waiting for version upgrade")
		Eventually(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStatePending),
		)

		By("Ensuring that the serverMaintenance not ref. while waiting for upgrade")
		Consistently(Object(settings)).Should(SatisfyAll(
			HaveField("Spec.ServerMaintenanceRefs", BeNil()),
		))

		By("Simulate the server BMCSettings version update by matching the spec version")
		Eventually(Update(settings, func() {
			settings.Spec.Version = "1.45.455b66-rev4"
		})).Should(Succeed())

		By("Ensuring that the BMCSettings resource has completed upgrade and moved to InProgress")
		Eventually(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateInProgress),
		)

		By("Ensuring that the Maintenance resource has been created")
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", HaveLen(1)))

		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns.Name,
				Name:      serverMaintenanceList.Items[0].Name,
			},
		}
		Eventually(Get(serverMaintenance)).Should(Succeed())

		By("Ensuring that the BMCSettings resource has moved to next state")
		Eventually(Object(settings)).Should(SatisfyAny(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateInProgress),
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Ensuring that the Maintenance resource has been deleted")
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))
		Consistently(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))
		Consistently(Object(settings)).Should(SatisfyAll(
			HaveField("Spec.ServerMaintenanceRefs", BeNil()),
		))

		By("Deleting the BMCSetting resource")
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings resource is removed")
		Eventually(Get(settings)).Should(Satisfy(apierrors.IsNotFound))
		Consistently(Get(settings)).Should(Satisfy(apierrors.IsNotFound))

		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should allow retry using annotation", func(ctx SpecContext) {
		// Settings that do not require reboot (mocked in bmc/redfish_local.go)
		bmcSetting := map[string]string{"fooreboot": "145"}

		By("Updating the server state to Available")
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateAvailable
			server.Status.PowerState = metalv1alpha1.ServerOffPowerState
		})).Should(Succeed())

		By("Creating a BMCSettings")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-upgrade",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				}},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Moving to Failed state")
		Eventually(UpdateStatus(settings, func() {
			settings.Status.State = baseboardv1alpha1.BMCSettingsStateFailed
		})).Should(Succeed())

		Eventually(Update(settings, func() {
			settings.Annotations = map[string]string{
				constants.OperationAnnotation: constants.OperationAnnotationRetry,
			}
		})).Should(Succeed())

		Eventually(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		)

		By("Ensuring that the Maintenance resource has been deleted")
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))

		// cleanup
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should replace missing BMCSettings ref in server", func(ctx SpecContext) {
		// Settings that do not require reboot (mocked in bmc/redfish_local.go)
		bmcSetting := map[string]string{"fooreboot": "145"}

		By("Updating the server state to Available")
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateAvailable
			server.Status.PowerState = metalv1alpha1.ServerOffPowerState
		})).Should(Succeed())

		By("Creating a BMCSettings")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-upgrade",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				}},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		By("Forcing deletion of the object by removing finalizers")
		Eventually(func() error {
			err := Update(settings, func() {
				settings.Finalizers = []string{}
			})()
			if apierrors.IsNotFound(err) {
				return nil
			}
			return err
		}).Should(Succeed())
		By("check if maintenance has been created on the server and delete if its present")
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		cleanupStaleServerMaintenance := func() error {
			_, err := ObjectList(&serverMaintenanceList)()
			if err != nil {
				return err
			}
			for _, item := range serverMaintenanceList.Items {
				if len(item.OwnerReferences) == 0 || item.OwnerReferences[0].UID != settings.UID {
					continue
				}
				By(fmt.Sprintf("Deleting the ServerMaintenance created by BMCSettings %v", item.Name))
				if err := client.IgnoreNotFound(k8sClient.Delete(ctx, &item)); err != nil {
					return err
				}
				Eventually(func() error {
					err := Update(&item, func() {
						item.Finalizers = []string{}
					})()
					if apierrors.IsNotFound(err) {
						return nil
					}
					return err
				}).Should(Succeed())
			}

			if err := Get(server)(); err != nil {
				return err
			}
			return nil
		}
		Eventually(cleanupStaleServerMaintenance).Should(Succeed())
		Consistently(cleanupStaleServerMaintenance).Should(Succeed())

		By("creation of new BMCSettings with same spec")
		bmcSettings2 := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-recreate-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				}},
		}
		Expect(k8sClient.Create(ctx, bmcSettings2)).To(Succeed())

		Eventually(Object(bmcSettings2)).Should(SatisfyAny(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateInProgress),
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		Eventually(Object(bmcSettings2)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Ensuring that the Maintenance resource has been deleted")
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))

		Expect(k8sClient.Delete(ctx, bmcSettings2)).To(Succeed())
		Eventually(Get(bmcSettings2)).Should(Satisfy(apierrors.IsNotFound))
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("Should allow retry using annotation", func(ctx SpecContext) {
		// settings which does not reboot. mocked at
		// metal-operator/bmc/redfish_local.go defaultMockedBMCSetting
		bmcSetting := map[string]string{"UnknownData": "145"}

		failedAutoRetryCount := 2

		By("update the server state to Available  state")
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateAvailable
			server.Status.PowerState = metalv1alpha1.ServerOffPowerState
		})).Should(Succeed())

		By("Creating a BMCSetting")
		bmcSettings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:    ns.Name,
				GenerateName: "test-bmc-upgrade",
				Annotations: map[string]string{
					constants.OperationAnnotation: constants.OperationAnnotationRetry,
				},
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						RetryPolicy:             &api.RetryPolicy{MaxAttempts: new(int32(failedAutoRetryCount))},
					},
				}},
		}
		Expect(k8sClient.Create(ctx, bmcSettings)).To(Succeed())

		By("Ensuring that the BMC setting has started retry and FailedAttempts is set")
		Eventually(func(g Gomega) bool {
			g.Expect(Get(bmcSettings)()).To(Succeed())
			return bmcSettings.Status.FailedAttempts > int32(0)
		}).WithPolling((1 * time.Millisecond)).Should(BeTrue())

		Eventually(Object(bmcSettings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateFailed),
			HaveField("Status.FailedAttempts", Equal(int32(failedAutoRetryCount))),
		))

		Eventually(Object(bmcSettings)).Should(
			HaveField("ObjectMeta.Annotations", Not(HaveKey(constants.OperationAnnotation))),
		)

		By("Ensuring that the BMC setting has not been changed")
		Consistently(Object(bmcSettings), "250ms").Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateFailed),
			HaveField("Status.FailedAttempts", Equal(int32(failedAutoRetryCount))),
		))

		// cleanup
		Expect(k8sClient.Delete(ctx, bmcSettings)).To(Succeed())
		// clean up maintenance if any, as the test not auto delete child objects
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Expect(k8sClient.List(ctx, &serverMaintenanceList)).To(Succeed())
		for _, maintenance := range serverMaintenanceList.Items {
			if metav1.IsControlledBy(&maintenance, bmcSettings) {
				Expect(k8sClient.Delete(ctx, &maintenance)).To(Succeed())
			}
		}
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should apply BMCSettings with a value resolved from a Secret variable", func(ctx SpecContext) {
		By("Creating a Secret containing the setting value")
		varSecret := &v1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:    ns.Name,
				GenerateName: "test-var-secret-",
				Labels:       map[string]string{constants.VariableSourceLabel: constants.VariableSourceLabelValue},
			},
			Data: map[string][]byte{
				"bmc-setting": []byte("changed-via-secret"),
			},
		}
		Expect(k8sClient.Create(ctx, varSecret)).To(Succeed())
		DeferCleanup(k8sClient.Delete, varSecret)

		By("Creating a BMCSettings with a secretKeyRef variable")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-var-secret-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: map[string]string{"abc": "$(SETTING_VAL)"}}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						Variables: []api.Variable{
							{
								Key: "SETTING_VAL",
								ValueFrom: &api.VariableSourceValueFrom{
									SecretKeyRef: &api.NamespacedKeySelector{
										Name:      varSecret.Name,
										Namespace: ns.Name,
										Key:       "bmc-setting",
									},
								},
							},
						},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings reaches Applied state after variable resolution")
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Ensuring the resolved secret value was written to the BMC (not the raw placeholder)")
		Expect(mockServers[0].GetBMCSettingAttr("BMC")).To(HaveKeyWithValue("abc", "changed-via-secret"))
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
	})

	It("should apply BMCSettings with a value resolved from a ConfigMap variable", func(ctx SpecContext) {
		By("Creating a ConfigMap containing the setting value")
		varCM := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:    ns.Name,
				GenerateName: "test-var-cm-",
				Labels:       map[string]string{constants.VariableSourceLabel: constants.VariableSourceLabelValue},
			},
			Data: map[string]string{
				"bmc-setting": "changed-via-configmap",
			},
		}
		Expect(k8sClient.Create(ctx, varCM)).To(Succeed())
		DeferCleanup(k8sClient.Delete, varCM)

		By("Creating a BMCSettings with a configMapKeyRef variable")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-var-cm-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: map[string]string{"abc": "$(SETTING_VAL)"}}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						Variables: []api.Variable{
							{
								Key: "SETTING_VAL",
								ValueFrom: &api.VariableSourceValueFrom{
									ConfigMapKeyRef: &api.NamespacedKeySelector{
										Name:      varCM.Name,
										Namespace: ns.Name,
										Key:       "bmc-setting",
									},
								},
							},
						},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings reaches Applied state after variable resolution")
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Ensuring the resolved ConfigMap value was written to the BMC (not the raw placeholder)")
		Expect(mockServers[0].GetBMCSettingAttr("BMC")).To(HaveKeyWithValue("abc", "changed-via-configmap"))
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
	})

	It("should apply BMCSettings with a value resolved from a fieldRef variable", func(ctx SpecContext) {
		By("Creating a BMCSettings with a fieldRef variable pointing to spec.bmcRef.name")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-var-field-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: map[string]string{"abc": "$(BMC_NAME)"}}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						Variables: []api.Variable{
							{
								Key: "BMC_NAME",
								ValueFrom: &api.VariableSourceValueFrom{
									FieldRef: &api.FieldRefSelector{
										FieldPath: "spec.bmcRef.name",
									},
								},
							},
						},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings reaches Applied state with the field value substituted")
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Ensuring the resolved field value (BMC object name) was written to the BMC")
		Expect(mockServers[0].GetBMCSettingAttr("BMC")).To(HaveKeyWithValue("abc", bmc.Name))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
	})

	It("should apply BMCSettings with a single value composed from multiple variables", func(ctx SpecContext) {
		By("Creating a ConfigMap containing the domain part")
		domainCM := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:    ns.Name,
				GenerateName: "test-var-domain-cm-",
				Labels:       map[string]string{constants.VariableSourceLabel: constants.VariableSourceLabelValue},
			},
			Data: map[string]string{
				"search-domain": "example.com",
			},
		}
		Expect(k8sClient.Create(ctx, domainCM)).To(Succeed())
		DeferCleanup(k8sClient.Delete, domainCM)

		By("Creating a BMCSettings where 'abc' is built from $(BmcName).$(SearchDomain)")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-var-multi-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: map[string]string{"abc": "$(BmcName).$(SearchDomain)"}}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						// Both placeholders resolved from different sources into one value.
						Variables: []api.Variable{
							{
								Key: "BmcName",
								ValueFrom: &api.VariableSourceValueFrom{
									FieldRef: &api.FieldRefSelector{
										FieldPath: "spec.bmcRef.name",
									},
								},
							},
							{
								Key: "SearchDomain",
								ValueFrom: &api.VariableSourceValueFrom{
									ConfigMapKeyRef: &api.NamespacedKeySelector{
										Name:      domainCM.Name,
										Namespace: ns.Name,
										Key:       "search-domain",
									},
								},
							},
						},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings reaches Applied state with both variables substituted")
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Ensuring both resolved variable values were concatenated and written to the BMC")
		Expect(mockServers[0].GetBMCSettingAttr("BMC")).To(HaveKeyWithValue("abc", bmc.Name+".example.com"))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
	})

	It("should apply BMCSettings where a later variable key references an earlier variable (chaining)", func(ctx SpecContext) {
		// This mirrors the sample YAML pattern:
		//   - key: BmcName          → fieldRef: spec.bmcRef.name  → e.g. "test-bmc-xxxxx"
		//   - key: LicenseKey       → configMapKeyRef.key: "$(BmcName)"
		//                              i.e. the ConfigMap key is the resolved BmcName
		//   settings: abc: "$(LicenseKey)"

		By("Creating a ConfigMap whose key is the BMC object name")
		// We don't know the generated bmc name yet, so we create the ConfigMap after
		// the bmc name is known from the outer BeforeEach.
		licensesCM := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:    ns.Name,
				GenerateName: "test-licenses-cm-",
				Labels:       map[string]string{constants.VariableSourceLabel: constants.VariableSourceLabelValue},
			},
			// The key is the BMC object name; value is the license string.
			Data: map[string]string{
				bmc.Name: "license-key-for-" + bmc.Name,
			},
		}
		Expect(k8sClient.Create(ctx, licensesCM)).To(Succeed())
		DeferCleanup(k8sClient.Delete, licensesCM)

		By("Creating a BMCSettings with chained variables: BmcName feeds into the ConfigMap key for LicenseKey")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-var-chain-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: map[string]string{"abc": "$(LicenseKey)"}}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						Variables: []api.Variable{
							{
								// Step 1: resolve BmcName from the object's own field.
								Key: "BmcName",
								ValueFrom: &api.VariableSourceValueFrom{
									FieldRef: &api.FieldRefSelector{
										FieldPath: "spec.bmcRef.name",
									},
								},
							},
							{
								// Step 2: use the already-resolved $(BmcName) as the ConfigMap key.
								Key: "LicenseKey",
								ValueFrom: &api.VariableSourceValueFrom{
									ConfigMapKeyRef: &api.NamespacedKeySelector{
										Name:      licensesCM.Name,
										Namespace: ns.Name,
										Key:       "$(BmcName)", // expanded to bmc.Name at resolution time
									},
								},
							},
						},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings reaches Applied state — chained variable resolved correctly")
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		))

		By("Ensuring the chained variable (LicenseKey looked up via BmcName) was written to the BMC")
		Expect(mockServers[0].GetBMCSettingAttr("BMC")).To(HaveKeyWithValue("abc", "license-key-for-"+bmc.Name))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
	})

	It("should reset the completion condition on the Server when a previously Applied BMCSettings drifts", func(ctx SpecContext) {
		bmcSetting := map[string]string{"abc": "initial-drift-value"}

		By("Creating a BMCSettings with a CompletionConditionType")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-drift-reset-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
					ReadinessGating: api.ReadinessGating{
						CompletionConditionType: "BMCSettingsApplied",
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings has reached Applied state")
		Eventually(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		)

		By("Ensuring the completion condition has been patched True onto the Server")
		Eventually(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BMCSettingsApplied"),
					HaveField("Status", metav1.ConditionTrue),
				),
			)),
		)

		By("Simulating drift by changing the desired settings")
		Eventually(Update(settings, func() {
			settings.Spec.SettingsFlow[0].Settings = map[string]string{"abc": "drifted-value"}
		})).Should(Succeed())

		By("Ensuring the completion condition is reset away from True on the Server once drift is detected")
		Eventually(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BMCSettingsApplied"),
					HaveField("Status", Not(Equal(metav1.ConditionTrue))),
				),
			)),
		)

		By("Ensuring the BMCSettings re-applies and moves back to Applied")
		Eventually(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		)

		By("Ensuring the completion condition is patched True again once re-applied")
		Eventually(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BMCSettingsApplied"),
					HaveField("Status", metav1.ConditionTrue),
				),
			)),
		)

		By("Deleting the BMCSettings")
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should periodically repair external drift after initially matching settings reach Applied", func(ctx SpecContext) {
		const desiredValue = "periodic-drift-test"
		mockServers[0].SetBMCSettingAttr("BMC", "abc", desiredValue)
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{GenerateName: "test-bmc-periodic-drift-"},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						SettingsFlow: []api.SettingsFlowItem{{
							Name: "settings", Priority: 1,
							Settings: map[string]string{"abc": desiredValue},
						}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())
		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))
		Consistently(Object(settings), 500*time.Millisecond).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
			HaveField("Status.AppliedETags", BeEmpty()),
		))

		By("Changing only the BMC without updating any Kubernetes resource")
		mockServers[0].SetBMCSettingAttr("BMC", "abc", "externally-changed")
		Eventually(func() map[string]any {
			return mockServers[0].GetBMCSettingAttr("BMC")
		}).Should(HaveKeyWithValue("abc", desiredValue))
		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should apply settings without waiting on a BMC version when Spec.Version is not set", func(ctx SpecContext) {
		bmcSetting := map[string]string{"abc": "no-version-value"}

		By("Creating a BMCSettings without a Version")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-no-version-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings reaches Applied state without waiting on a version match")
		Eventually(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		)

		By("Deleting the BMCSettings")
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should wait for readiness gates to be satisfied before applying settings", func(ctx SpecContext) {
		bmcSetting := map[string]string{"abc": "readiness-gate-value"}

		By("Creating a BMCSettings with a ReadinessGate that is not yet satisfied on the Server")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-readiness-gate-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
					ReadinessGating: api.ReadinessGating{
						ReadinessGates: []metalv1alpha1.ConditionRequirement{
							{
								Type:           "SomePrerequisiteReady",
								RequiredStatus: metav1.ConditionTrue,
							},
						},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring that the BMCSettings remains Pending because the readiness gate is not satisfied")
		Eventually(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStatePending),
		)
		Consistently(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStatePending),
		)

		By("Ensuring the ReadinessGatesSatisfied condition is False on the BMCSettings")
		Eventually(Object(settings)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", ConditionReadinessGatesSatisfied),
					HaveField("Status", metav1.ConditionFalse),
					HaveField("Reason", ReasonReadinessGatesNotSatisfied),
				),
			)),
		)

		By("Satisfying the readiness gate on the Server")
		Eventually(UpdateStatus(server, func() {
			apimeta.SetStatusCondition(&server.Status.Conditions, metav1.Condition{
				Type:   "SomePrerequisiteReady",
				Status: metav1.ConditionTrue,
				Reason: "Ready",
			})
		})).Should(Succeed())

		By("Ensuring that the BMCSettings now proceeds and reaches Applied")
		Eventually(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		)

		By("Deleting the BMCSettings")

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should release held ServerMaintenances while readiness gates are not satisfied", func(ctx SpecContext) {
		By("Creating a BMCSettings with a ReadinessGate that is not satisfied on the Server")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-release-maintenance-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: map[string]string{"abc": "release-value"}}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyOwnerApproval,
					},
					ReadinessGating: api.ReadinessGating{
						ReadinessGates: []metalv1alpha1.ConditionRequirement{{
							Type:           "SomePrerequisiteReady",
							RequiredStatus: metav1.ConditionTrue,
						}},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())
		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStatePending))

		By("Simulating a ServerMaintenance carried over into Pending, as after a retry")
		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns.Name, Name: settings.Name},
			Spec: maintenancev1alpha1.ServerMaintenanceSpec{
				Policy:    maintenancev1alpha1.ServerMaintenancePolicyOwnerApproval,
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(controllerutil.SetControllerReference(settings, serverMaintenance, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, serverMaintenance)).To(Succeed())
		Eventually(Update(settings, func() {
			settings.Spec.ServerMaintenanceRefs = []api.ServerMaintenanceRefItem{{
				ServerMaintenanceRef: &metalv1alpha1.ObjectReference{
					Namespace: serverMaintenance.Namespace,
					Name:      serverMaintenance.Name,
				},
			}}
		})).Should(Succeed())

		By("Ensuring the ServerMaintenance is released although the BMCSettings stays Pending")
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Spec.ServerMaintenanceRefs", BeNil()),
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStatePending),
		))
		Eventually(Get(serverMaintenance)).Should(Satisfy(apierrors.IsNotFound))

		By("Deleting the BMCSettings")
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
	})

	It("should release the ServerMaintenance and revert to Pending when readiness gates break while waiting for approval", func(ctx SpecContext) {
		By("Satisfying the readiness gate on the Server up front")
		Eventually(UpdateStatus(server, func() {
			apimeta.SetStatusCondition(&server.Status.Conditions, metav1.Condition{
				Type:   "SomePrerequisiteReady",
				Status: metav1.ConditionTrue,
				Reason: "Ready",
			})
		})).Should(Succeed())

		By("Creating an Ignition secret and a ServerClaim so the maintenance needs approval")
		ignitionSecret := &v1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns.Name, GenerateName: "test-"},
		}
		Expect(k8sClient.Create(ctx, ignitionSecret)).To(Succeed())
		serverClaim := &metalv1alpha1.ServerClaim{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns.Name, GenerateName: "test-"},
			Spec: metalv1alpha1.ServerClaimSpec{
				Power:             metalv1alpha1.PowerOn,
				ServerRef:         &v1.LocalObjectReference{Name: server.Name},
				IgnitionSecretRef: &v1.LocalObjectReference{Name: ignitionSecret.Name},
				Image:             "foo:bar",
			},
		}
		Expect(k8sClient.Create(ctx, serverClaim)).To(Succeed())
		Eventually(Update(server, func() {
			server.Spec.ServerClaimRef = &metalv1alpha1.ImmutableObjectReference{
				Name:      serverClaim.Name,
				Namespace: serverClaim.Namespace,
			}
		})).Should(Succeed())
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateReserved
		})).Should(Succeed())

		By("Creating a BMCSettings gated on the condition")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{GenerateName: "test-bmc-gate-break-"},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: map[string]string{"abc": "gate-break-value"}}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyOwnerApproval,
					},
					ReadinessGating: api.ReadinessGating{
						ReadinessGates: []metalv1alpha1.ConditionRequirement{{
							Type:           "SomePrerequisiteReady",
							RequiredStatus: metav1.ConditionTrue,
						}},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring it requested maintenance and waits for approval")
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateInProgress),
			HaveField("Spec.ServerMaintenanceRefs", HaveLen(1)),
		))
		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns.Name,
				Name:      settings.Spec.ServerMaintenanceRefs[0].ServerMaintenanceRef.Name,
			},
		}
		Eventually(Get(serverMaintenance)).Should(Succeed())

		By("Breaking the readiness gate on the Server")
		Eventually(UpdateStatus(server, func() {
			apimeta.SetStatusCondition(&server.Status.Conditions, metav1.Condition{
				Type:   "SomePrerequisiteReady",
				Status: metav1.ConditionFalse,
				Reason: "DriftDetected",
			})
		})).Should(Succeed())

		By("Ensuring the maintenance request is withdrawn and the BMCSettings reverts to Pending")
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStatePending),
			HaveField("Spec.ServerMaintenanceRefs", BeNil()),
		))
		Eventually(Get(serverMaintenance)).Should(Satisfy(apierrors.IsNotFound))

		By("Deleting the BMCSettings")
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
	})

	It("should stay Applied and skip re-actuation when readiness gates become unsatisfied again after completion", func(ctx SpecContext) {
		bmcSetting := map[string]string{"abc": "readiness-gate-recheck-value"}

		By("Satisfying the readiness gate on the Server up front")
		Eventually(UpdateStatus(server, func() {
			apimeta.SetStatusCondition(&server.Status.Conditions, metav1.Condition{
				Type:   "SiblingGateReady",
				Status: metav1.ConditionTrue,
				Reason: "Ready",
			})
		})).Should(Succeed())

		By("Creating a BMCSettings gated on that condition, with a CompletionConditionType")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-readiness-gate-recheck-",
			},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmc.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: bmcSetting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
					ReadinessGating: api.ReadinessGating{
						ReadinessGates: []metalv1alpha1.ConditionRequirement{
							{
								Type:           "SiblingGateReady",
								RequiredStatus: metav1.ConditionTrue,
							},
						},
						CompletionConditionType: "BMCSettingsGateRecheckApplied",
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		By("Ensuring the BMCSettings reaches Applied")
		Eventually(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		)

		By("Ensuring the completion condition has been patched True onto the Server")
		Eventually(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BMCSettingsGateRecheckApplied"),
					HaveField("Status", metav1.ConditionTrue),
				),
			)),
		)

		// Clearing the ServerMaintenance refs bumps the generation, which resets and re-applies the settings once.
		By("Waiting for the post-completion maintenance cleanup to settle")
		Eventually(Object(settings)).Should(Satisfy(func(s *baseboardv1alpha1.BMCSettings) bool {
			return len(s.Spec.ServerMaintenanceRefs) == 0 &&
				s.Status.State == baseboardv1alpha1.BMCSettingsStateApplied &&
				s.Status.ObservedGeneration == s.Generation
		}))

		By("Ensuring the BMCSettings is stably Applied before flipping the gate")
		Consistently(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		)

		By("Flipping the readiness gate back to unsatisfied on the Server")
		Eventually(UpdateStatus(server, func() {
			apimeta.SetStatusCondition(&server.Status.Conditions, metav1.Condition{
				Type:   "SiblingGateReady",
				Status: metav1.ConditionFalse,
				Reason: "NoLongerReady",
			})
		})).Should(Succeed())

		By("Ensuring the ReadinessGatesSatisfied condition goes False on the BMCSettings")
		Eventually(Object(settings)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", ConditionReadinessGatesSatisfied),
					HaveField("Status", metav1.ConditionFalse),
					HaveField("Reason", ReasonReadinessGatesNotSatisfied),
				),
			)),
		)

		By("Ensuring the BMCSettings stays Applied and does not re-actuate")
		Consistently(Object(settings)).Should(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
		)

		By("Ensuring the completion condition on the Server is left untouched (still True) while gates are unsatisfied")
		Consistently(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BMCSettingsGateRecheckApplied"),
					HaveField("Status", metav1.ConditionTrue),
				),
			)),
		)

		By("Deleting the BMCSettings")
		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	const (
		uri          = "/redfish/v1/Managers/BMC/Settings"
		storedETag   = `W/"v1"`
		currentETag  = `W/"v1"`
		changedETag  = `W/"v2"`
		desiredValue = "ntp.example.com"
	)

	storedEntry := func(etag, vHash string) baseboardv1alpha1.BMCSettingsApplyResultEntry {
		return baseboardv1alpha1.BMCSettingsApplyResultEntry{URI: uri, ETag: etag, ValueHash: vHash}
	}

	It("falls back to value-map GET when no stored entry", func() {
		result := classifyKey("k", desiredValue, baseboardv1alpha1.BMCSettingsApplyResultEntry{}, "", false, false, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, testHMACKey)
		Expect(result.needsValueGet).To(BeTrue())
		Expect(result.needsApply).To(BeFalse())
	})

	It("falls back to value-map GET when stored ETag is empty", func() {
		result := classifyKey("k", desiredValue, storedEntry("", ""), currentETag, true, false, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, testHMACKey)
		Expect(result.needsValueGet).To(BeTrue())
	})

	It("falls back to value-map GET when currentETag is empty (POST-based resource gone)", func() {
		result := classifyKey("k", desiredValue, storedEntry(storedETag, hmacValueHash(testHMACKey, desiredValue)), "", true, false, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, testHMACKey)
		Expect(result.needsValueGet).To(BeTrue())
	})

	It("falls back to value-map GET when ETag unchanged but ValueHash empty (pre-HMAC upgrade path)", func() {
		result := classifyKey("k", desiredValue, storedEntry(storedETag, ""), currentETag, true, false, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, testHMACKey)
		Expect(result.needsValueGet).To(BeTrue())
		Expect(result.needsApply).To(BeFalse())
	})

	It("fast-path skips key when ETag unchanged and value fingerprint unchanged", func() {
		result := classifyKey("k", desiredValue, storedEntry(storedETag, hmacValueHash(testHMACKey, desiredValue)), currentETag, true, false, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, testHMACKey)
		Expect(result.needsApply).To(BeFalse())
		Expect(result.needsValueGet).To(BeFalse())
	})

	It("triggers re-apply when ETag unchanged but desired value changed (Secret rotation)", func() {
		result := classifyKey("k", "new-ntp.example.com", storedEntry(storedETag, hmacValueHash(testHMACKey, desiredValue)), currentETag, true, false, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, testHMACKey)
		Expect(result.needsApply).To(BeTrue())
		Expect(result.needsValueGet).To(BeFalse())
	})

	It("requests value-map GET when ETag changed for readable key", func() {
		result := classifyKey("k", desiredValue, storedEntry(storedETag, hmacValueHash(testHMACKey, desiredValue)), changedETag, true, false, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, testHMACKey)
		Expect(result.needsValueGet).To(BeTrue())
	})

	Context("write-only key, conservative policy, ETag changed", func() {
		It("skips when desired value fingerprint unchanged", func() {
			result := classifyKey("k", desiredValue, storedEntry(storedETag, hmacValueHash(testHMACKey, desiredValue)), changedETag, true, true, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, testHMACKey)
			Expect(result.needsApply).To(BeFalse())
			Expect(result.needsValueGet).To(BeFalse())
		})

		It("re-applies when desired value fingerprint changed", func() {
			result := classifyKey("k", "rotated-value", storedEntry(storedETag, hmacValueHash(testHMACKey, desiredValue)), changedETag, true, true, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, testHMACKey)
			Expect(result.needsApply).To(BeTrue())
		})
	})

	Context("write-only key, strict policy", func() {
		It("re-applies when ETag changed", func() {
			result := classifyKey("k", desiredValue, storedEntry(storedETag, hmacValueHash(testHMACKey, desiredValue)), changedETag, true, true, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, testHMACKey)
			Expect(result.needsApply).To(BeTrue())
		})
		It("skips when ETag unchanged (no external write detected)", func() {
			result := classifyKey("k", desiredValue, storedEntry(storedETag, hmacValueHash(testHMACKey, desiredValue)), storedETag, true, true, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, testHMACKey)
			Expect(result.needsApply).To(BeFalse())
			Expect(result.needsValueGet).To(BeFalse())
		})
	})
})

var _ = Describe("hmacValueHash", func() {
	It("produces a stable fingerprint for the same key and value", func() {
		hash := hmacValueHash(testHMACKey, "ntp.example.com")
		Expect(hash).NotTo(BeEmpty())
		Consistently(func() string {
			return hmacValueHash(testHMACKey, "ntp.example.com")
		}).Should(Equal(hash))
	})

	It("produces a different fingerprint when the key differs", func() {
		otherKey := make([]byte, 32)
		Expect(hmacValueHash(otherKey, "ntp.example.com")).ToNot(Equal(hmacValueHash(testHMACKey, "ntp.example.com")))
	})

	It("produces a different fingerprint when the value differs", func() {
		Expect(hmacValueHash(testHMACKey, "value-a")).ToNot(Equal(hmacValueHash(testHMACKey, "value-b")))
	})
})

var _ = Describe("refreshedETags", func() {
	const uri = "/redfish/v1/Managers/BMC/Settings"

	It("returns nil when no ETags changed", func() {
		stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
			"key1": {URI: uri, ETag: `W/"v1"`, ValueHash: "hash1"},
		}
		current := map[string]string{uri: `W/"v1"`}
		updated := refreshedETags(stored, current, nil)
		Expect(updated).To(BeNil())
	})

	It("returns updated entry when ETag changed and key is not in diff", func() {
		stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
			"key1": {URI: uri, ETag: `W/"v1"`, ValueHash: "hash1"},
		}
		current := map[string]string{uri: `W/"v2"`}
		updated := refreshedETags(stored, current, map[string]struct{}{})
		Expect(updated).To(HaveKey("key1"))
		Expect(updated["key1"].ETag).To(Equal(`W/"v2"`))
		Expect(updated["key1"].ValueHash).To(Equal("hash1"))
	})

	It("does not include keys that are in the diff set", func() {
		stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
			"key1": {URI: uri, ETag: `W/"v1"`, ValueHash: "hash1"},
		}
		current := map[string]string{uri: `W/"v2"`}
		diffKeys := map[string]struct{}{"key1": {}}
		updated := refreshedETags(stored, current, diffKeys)
		Expect(updated).To(BeNil())
	})

	It("does not include keys where currentETag is empty", func() {
		stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
			"key1": {URI: uri, ETag: `W/"v1"`, ValueHash: "hash1"},
		}
		current := map[string]string{uri: ""}
		updated := refreshedETags(stored, current, nil)
		Expect(updated).To(BeNil())
	})
})

// testHMACKey is a fixed 32-byte non-zero key used in unit tests.
var testHMACKey = []byte{
	0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
	0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10,
	0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18,
	0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f, 0x20,
}

// fakeEtagDriftClient is an in-memory stand-in for the etagDriftClient interface used in etagAwareDiff unit tests.
type fakeEtagDriftClient struct {
	// etags maps resource URI -> current ETag. "" or absent means the fetch
	// should behave as if the resource is unreachable (e.g. 404 for a POST-based
	// ephemeral resource).
	etags map[string]string
	// fetchErr, if set, makes FetchETags return an error (simulating a transient
	// BMC failure); the caller must fall back to the full value-map GET.
	fetchErr error
	// values holds the BMC's current readable attribute values. Keys absent from
	// this map are treated as write-only (the BMC does not return them).
	values map[string]any

	// fetchETagsCalls and getValuesCalls record how many times each method was
	// invoked, so tests can assert the fast-path really avoided a BMC call.
	fetchETagsCalls int
	getValuesCalls  int
	lastGetKeys     map[string]string
}

func (f *fakeEtagDriftClient) FetchETags(_ context.Context, uris []string) (map[string]string, error) {
	f.fetchETagsCalls++
	if f.fetchErr != nil {
		return nil, f.fetchErr
	}
	result := make(map[string]string, len(uris))
	for _, u := range uris {
		result[u] = f.etags[u]
	}
	return result, nil
}

func (f *fakeEtagDriftClient) GetBMCAttributeValues(_ context.Context, req bmc.GetBMCAttributeValuesRequest) (schemas.SettingsAttributes, error) {
	f.getValuesCalls++
	f.lastGetKeys = req.Attributes
	result := schemas.SettingsAttributes{}
	for key := range req.Attributes {
		if val, ok := f.values[key]; ok {
			result[key] = val
		}
		// Absent from f.values => write-only; simply not included in the response,
		// matching the real BMC's behaviour for write-only keys.
	}
	return result, nil
}

var _ = Describe("etagAwareDiff", func() {
	const (
		uri         = "/redfish/v1/Managers/BMC/Settings"
		storedETag  = `W/"v1"`
		changedETag = `W/"v2"`
	)

	var r *BMCSettingsReconciler

	BeforeEach(func() {
		r = &BMCSettingsReconciler{HMACKey: testHMACKey}
	})

	storedEntry := func(value string) baseboardv1alpha1.BMCSettingsApplyResultEntry {
		return baseboardv1alpha1.BMCSettingsApplyResultEntry{
			URI: uri, ETag: storedETag, ValueHash: hmacValueHash(testHMACKey, value),
		}
	}

	Context("first reconcile — no stored ETags", func() {
		It("performs the full value-map GET and does not call FetchETags", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{values: map[string]any{"ntp": "ntp.example.com"}}
			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"ntp": "ntp.example.com"},
				nil, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty())
			Expect(client.fetchETagsCalls).To(Equal(0))
			Expect(client.getValuesCalls).To(Equal(1))
		})
	})

	Context("ETag unchanged", func() {
		It("skips the key without any BMC GET when the desired value is also unchanged", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{etags: map[string]string{uri: storedETag}}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"ntp": storedEntry("ntp.example.com")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"ntp": "ntp.example.com"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty())
			Expect(client.fetchETagsCalls).To(Equal(1))
			Expect(client.getValuesCalls).To(Equal(0), "fast-path must not issue a value-map GET")
		})

		It("re-applies when the desired value changed (Secret/ConfigMap rotation), despite ETag match", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{etags: map[string]string{uri: storedETag}}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"ntp": storedEntry("old.example.com")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"ntp": "new.example.com"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKeyWithValue("ntp", "new.example.com"))
			Expect(client.getValuesCalls).To(Equal(0), "value change is detected without a GET")
		})
	})

	Context("ETag changed, readable key", func() {
		It("issues a value-map GET and finds no drift, leaving the key out of the diff", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: changedETag},
				values: map[string]any{"ntp": "ntp.example.com"},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"ntp": storedEntry("ntp.example.com")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"ntp": "ntp.example.com"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty())
			Expect(client.getValuesCalls).To(Equal(1), "an ETag change on a readable key must be confirmed via GET")
		})

		It("issues a value-map GET and re-applies when the value actually drifted", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: changedETag},
				values: map[string]any{"ntp": "someone-else.example.com"},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"ntp": storedEntry("ntp.example.com")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"ntp": "ntp.example.com"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKeyWithValue("ntp", "ntp.example.com"))
		})
	})

	Context("ETag changed, write-only key", func() {
		It("Conservative: skips re-apply when the desired value fingerprint is unchanged", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: changedETag},
				values: map[string]any{}, // write-only key: absent from GET response
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"password": storedEntry("s3cret")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"password": "s3cret"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty(), "conservative mode accepts the undetectable drift risk")
		})

		It("Conservative: treats nil-valued key (e.g. BMC returns password:null) same as absent — skips re-apply when value unchanged", func(ctx SpecContext) {
			// Simulates Dell iDRAC returning NTPConfigGroup.1.NTP1SecurityKey: null.
			// The key IS in the map but has no readable value.
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: changedETag},
				values: map[string]any{"password": nil}, // present but null — write-only behaviour
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"password": storedEntry("s3cret")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"password": "s3cret"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty(), "nil value treated as write-only: conservative skips when value fingerprint unchanged")
		})

		It("Strict: skips nil key when ETag unchanged (no external write detected)", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: storedETag},
				values: map[string]any{"password": nil},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"password": storedEntry("s3cret")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"password": "s3cret"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty(), "Strict: ETag unchanged means nothing touched the resource — skip")
		})

		It("Strict: re-applies nil key when ETag changed (drift signal present)", func(ctx SpecContext) {
			// ETag changed on the resource → Strict assumes our write-only key drifted.
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: changedETag}, // ETag CHANGED
				values: map[string]any{"password": nil},     // null value — write-only
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"password": storedEntry("s3cret")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"password": "s3cret"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKeyWithValue("password", "s3cret"), "Strict: ETag changed → re-apply write-only null key")
		})

		It("Conservative: re-applies when the desired value fingerprint changed", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: changedETag},
				values: map[string]any{},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"password": storedEntry("old-secret")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"password": "rotated-secret"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKeyWithValue("password", "rotated-secret"))
		})

		It("Strict: skips absent key when ETag unchanged (no external write detected)", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: storedETag},
				values: map[string]any{},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"password": storedEntry("s3cret")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"password": "s3cret"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty(), "Strict: ETag unchanged means nothing touched the resource — skip")
		})

		Context("verifyOnly mode (post-apply verification phase)", func() {
			It("Strict: skips write-only key when ETag fetch fails and fingerprint matches", func(ctx SpecContext) {
				// ETag fetch fails → currentETag="" → needsValueGet → GET → absent key → fingerprint fallback.
				// Without verifyOnly=true the fallback uses Strict policy and includes the key.
				client := &fakeEtagDriftClient{
					fetchErr: errors.New("bmc unreachable"),
					values:   map[string]any{},
				}
				stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"password": storedEntry("s3cret")}

				diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"password": "s3cret"},
					stored, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, true)

				Expect(err).NotTo(HaveOccurred())
				Expect(diff).To(BeEmpty(), "verifyOnly: fingerprint match must suppress re-apply even when ETag fetch failed")
			})

			It("Strict: still re-applies write-only key when desired value changed (verifyOnly does not suppress value-change diff)", func(ctx SpecContext) {
				client := &fakeEtagDriftClient{
					etags:  map[string]string{uri: storedETag},
					values: map[string]any{},
				}
				stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"password": storedEntry("old-secret")}

				diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"password": "rotated-secret"},
					stored, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, true)

				Expect(err).NotTo(HaveOccurred())
				Expect(diff).To(HaveKeyWithValue("password", "rotated-secret"))
			})
		})
	})

	Context("POST-based key", func() {
		It("always takes the idempotency fast-path regardless of ETag state (ApplyMethod=POST, value unchanged)", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: storedETag}, // unchanged
				values: map[string]any{"cert": "same-cert"},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"POST /certs": {URI: uri, ETag: storedETag, ValueHash: hmacValueHash(testHMACKey, "same-cert"), ApplyMethod: baseboardv1alpha1.ApplyMethodPost},
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"POST /certs": "same-cert"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty())
			Expect(client.getValuesCalls).To(Equal(0), "POST-based keys must not issue a GET (idempotency fast-path)")
		})

		It("falls back to re-POST without GET when value changed (ApplyMethod=POST, value changed)", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{}, // FetchETags returns "" for the URI (404)
				values: map[string]any{"cert": "same-cert"},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"POST /certs": {URI: uri, ETag: storedETag, ValueHash: hmacValueHash(testHMACKey, "old-cert"), ApplyMethod: baseboardv1alpha1.ApplyMethodPost},
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"POST /certs": "new-cert"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKeyWithValue("POST /certs", "new-cert"), "POST key must be re-applied when value changed")
			Expect(client.getValuesCalls).To(Equal(0), "POST keys must not issue a GET even when re-applying")
		})

		// Write-only POST keys are create-only; skip re-apply when the value fingerprint is unchanged.
		It("write-only POST: skips re-apply when desired value fingerprint is unchanged", func(ctx SpecContext) {
			// The BMC never returns subscription data in GET responses.
			client := &fakeEtagDriftClient{
				etags:  map[string]string{}, // no ETag for POST resources
				values: map[string]any{},    // write-only: absent from GET response
			}
			postKey := "POST /redfish/v1/EventService/Subscriptions"
			payload := `{"Context":"test","Destination":"https://test.example.com/events","Protocol":"Redfish"}`
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				postKey: {
					URI:         "/redfish/v1/EventService/Subscriptions/1",
					ETag:        "", // POST responses typically have no ETag
					ValueHash:   hmacValueHash(testHMACKey, payload),
					ApplyMethod: baseboardv1alpha1.ApplyMethodPost,
				},
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{postKey: payload},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty(), "POST key must not be re-applied when desired value is unchanged")
			Expect(client.getValuesCalls).To(Equal(0), "POST keys must not issue a GET")
		})

		It("write-only POST: skips re-apply even when ApplyMethod is missing (legacy entry — key name prefix used)", func(ctx SpecContext) {
			// Simulates a BMCSettings written by an older version of the controller
			// where ApplyMethod was not yet stored (omitempty on empty value).
			client := &fakeEtagDriftClient{
				etags:  map[string]string{},
				values: map[string]any{},
			}
			postKey := "POST /redfish/v1/EventService/Subscriptions"
			payload := `{"Context":"test","Destination":"https://test.example.com/events","Protocol":"Redfish"}`
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				postKey: {
					URI:         "/redfish/v1/EventService/Subscriptions/1",
					ETag:        "",
					ValueHash:   hmacValueHash(testHMACKey, payload),
					ApplyMethod: "", // as if deserialized from JSON without applyMethod field
				},
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{postKey: payload},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty(), "POST key must not be re-applied even when ApplyMethod is absent (uses key prefix)")
			Expect(client.getValuesCalls).To(Equal(0), "POST keys must not issue a GET")
		})

		It("write-only POST: re-applies when desired value changed (e.g. new subscription destination)", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{},
				values: map[string]any{},
			}
			postKey := "POST /redfish/v1/EventService/Subscriptions"
			oldPayload := `{"Context":"test","Destination":"https://old.example.com/events","Protocol":"Redfish"}`
			newPayload := `{"Context":"test","Destination":"https://new.example.com/events","Protocol":"Redfish"}`
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				postKey: {
					URI:         "/redfish/v1/EventService/Subscriptions/1",
					ETag:        "",
					ValueHash:   hmacValueHash(testHMACKey, oldPayload),
					ApplyMethod: baseboardv1alpha1.ApplyMethodPost,
				},
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{postKey: newPayload},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKeyWithValue(postKey, newPayload), "POST key must be re-applied when payload changed")
		})

		It("write-only POST: re-applies when no stored ValueHash (first idempotency guard)", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{},
				values: map[string]any{},
			}
			postKey := "POST /redfish/v1/EventService/Subscriptions"
			payload := `{"Context":"test","Destination":"https://test.example.com/events","Protocol":"Redfish"}`
			// Simulates a BMCSettings applied before the ValueHash was captured.
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				postKey: {
					URI:         "/redfish/v1/EventService/Subscriptions/1",
					ETag:        "",
					ValueHash:   "", // no stored hash
					ApplyMethod: baseboardv1alpha1.ApplyMethodPost,
				},
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{postKey: payload},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKeyWithValue(postKey, payload), "POST key must be re-applied when ValueHash is absent")
		})
	})

	readbackResourceKeySpecs := func(method, desiredBody string) {
		const (
			resourceURI = "/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1"
		)
		resourceKey := method + " syslog-recipient-1"

		It("skips a previously applied resource when its ETag and desired hash are unchanged", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags: map[string]string{resourceURI: storedETag},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				resourceKey: {
					URI: resourceURI, ETag: storedETag,
					ValueHash:   hmacValueHash(testHMACKey, desiredBody),
					ApplyMethod: method,
				},
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{resourceKey: desiredBody},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty())
			Expect(client.getValuesCalls).To(Equal(0))
		})

		It("reads and repairs a resource after its ETag changes and its managed fields drift", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{resourceURI: changedETag},
				values: map[string]any{resourceKey: `{"Id":"1","RecipientSettings":{"RecipientName":"someone-else"}}`},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				resourceKey: {
					URI: resourceURI, ETag: storedETag,
					ValueHash:   hmacValueHash(testHMACKey, desiredBody),
					ApplyMethod: method,
				},
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{resourceKey: desiredBody},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKeyWithValue(resourceKey, desiredBody))
			Expect(client.getValuesCalls).To(Equal(1))
		})

		It("recreates a resource that is missing even when the desired hash is unchanged", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{resourceURI: ""},
				values: map[string]any{resourceKey: ""},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				resourceKey: {
					URI: resourceURI, ETag: storedETag,
					ValueHash:   hmacValueHash(testHMACKey, desiredBody),
					ApplyMethod: method,
				},
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{resourceKey: desiredBody},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKeyWithValue(resourceKey, desiredBody))
			Expect(client.getValuesCalls).To(Equal(1))
		})

		It("refreshes the desired fingerprint when a changed payload already matches the BMC", func(ctx SpecContext) {
			updatedBody := `{"verify":{"method":"GET","uri":"/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1","expected":{"RecipientSettings":{"RecipientName":"updated-syslog"}}},"steps":[{"when":"NotFound","method":"POST","uri":"/redfish/v1/Managers/1/Oem/Lenovo/Recipients/","body":{"Id":"1","RecipientSettings":{"RecipientName":"updated-syslog"}}},{"when":"Different","method":"PATCH","uri":"/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1","body":{"RecipientSettings":{"RecipientName":"updated-syslog"}}}]}`
			client := &fakeEtagDriftClient{
				etags:  map[string]string{resourceURI: storedETag},
				values: map[string]any{resourceKey: updatedBody},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				resourceKey: {
					URI: resourceURI, ETag: storedETag,
					ValueHash:   hmacValueHash(testHMACKey, desiredBody),
					ApplyMethod: method,
				},
			}

			diff, _, backfillHashes, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{resourceKey: updatedBody},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty())
			Expect(backfillHashes).To(HaveKeyWithValue(resourceKey, hmacValueHash(testHMACKey, updatedBody)))
			Expect(client.getValuesCalls).To(Equal(1))
		})
	}

	Context("MULTISTEP readback resource keys", func() {
		readbackResourceKeySpecs(baseboardv1alpha1.ApplyMethodMultiStep, `{"verify":{"method":"GET","uri":"/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1","expected":{"RecipientSettings":{"RecipientName":"test-syslog"}}},"steps":[{"when":"NotFound","method":"POST","uri":"/redfish/v1/Managers/1/Oem/Lenovo/Recipients/","body":{"Id":"1","RecipientSettings":{"RecipientName":"test-syslog"}}},{"when":"Different","method":"PATCH","uri":"/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1","body":{"RecipientSettings":{"RecipientName":"test-syslog"}}}]}`)
	})

	Context("MULTISTEP validation after variable resolution", func() {
		It("accepts a resolved definition and ignores other keys", func() {
			Expect(validateMultiStepSettings(map[string]string{
				"MULTISTEP syslog-recipient-1": `{"verify":{"method":"GET","uri":"/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1","expected":{"RecipientSettings":{"RecipientName":"test-syslog"}}},"steps":[{"when":"NotFound","method":"POST","uri":"/redfish/v1/Managers/1/Oem/Lenovo/Recipients/","body":{"Id":"1","RecipientSettings":{"RecipientName":"test-syslog"}}},{"when":"Different","method":"PATCH","uri":"/redfish/v1/Managers/1/Oem/Lenovo/Recipients/1","body":{"RecipientSettings":{"RecipientName":"test-syslog"}}}]}`,
				"PATCH /redfish/v1/Managers/1": `{"x":1}`,
			})).To(Succeed())
		})

		It("rejects a resolved definition that is invalid", func() {
			Expect(validateMultiStepSettings(map[string]string{
				"MULTISTEP syslog-recipient-1": `{"verify":{"method":"GET","uri":"/a","expected":{"x":1}},"steps":[]}`,
			})).To(MatchError(ContainSubstring("MULTISTEP syslog-recipient-1")))
		})
	})

	Context("ETag fetch unavailable", func() {
		It("falls back to full value-map GET without a surfaced error when FetchETags errors", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				fetchErr: errors.New("boom"),
				values:   map[string]any{"ntp": "ntp.example.com"},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{"ntp": storedEntry("ntp.example.com")}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"ntp": "ntp.example.com"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty())
			Expect(client.getValuesCalls).To(Equal(1), "must fall back to the value-map GET")
		})
	})

	Context("partial AppliedETags", func() {
		It("uses the fast-path for keys with stored entries and the GET path for keys without", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags: map[string]string{uri: storedETag},
				values: map[string]any{
					"missing-key": "some-value",
				},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"ntp": storedEntry("ntp.example.com"),
				// "missing-key" intentionally has no stored entry.
			}

			diff, _, _, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{
				"ntp":         "ntp.example.com",
				"missing-key": "some-value",
			}, stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty())
			Expect(client.lastGetKeys).To(HaveKey("missing-key"))
			Expect(client.lastGetKeys).NotTo(HaveKey("ntp"), "ntp should have used the fast-path, not the GET")
		})
	})

	Context("ValueHash backfill (pre-HMAC upgrade path)", func() {
		It("backfills ValueHash for a readable key that matched via GET but had no stored fingerprint", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: storedETag},
				values: map[string]any{"ntp": "ntp.example.com"},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"ntp": {URI: uri, ETag: storedETag, ValueHash: ""},
			}

			diff, _, backfill, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"ntp": "ntp.example.com"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty(), "no drift — value matches")
			Expect(backfill).To(HaveKeyWithValue("ntp", hmacValueHash(testHMACKey, "ntp.example.com")),
				"fingerprint must be backfilled so subsequent reconciles use the fast-path")
		})

		It("does not backfill when the key has drift (will be re-applied)", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: storedETag},
				values: map[string]any{"ntp": "old.example.com"},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"ntp": {URI: uri, ETag: storedETag, ValueHash: ""},
			}

			diff, _, backfill, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"ntp": "ntp.example.com"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(HaveKey("ntp"), "drifted — must be applied")
			Expect(backfill).To(BeNil(), "no backfill for keys that need applying")
		})

		It("does not backfill when the stored ValueHash is already set", func(ctx SpecContext) {
			client := &fakeEtagDriftClient{
				etags:  map[string]string{uri: storedETag},
				values: map[string]any{"ntp": "ntp.example.com"},
			}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"ntp": storedEntry("ntp.example.com"),
			}

			diff, _, backfill, err := r.etagAwareDiff(ctx, client, "uuid", map[string]string{"ntp": "ntp.example.com"},
				stored, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)

			Expect(err).NotTo(HaveOccurred())
			Expect(diff).To(BeEmpty())
			Expect(backfill).To(BeNil(), "no backfill needed when ValueHash already present")
			Expect(client.getValuesCalls).To(Equal(0), "fast-path skips the GET entirely")
		})
	})
})

// These specs exercise ETag-based drift detection end to end through the real reconcile loop and mock Redfish server.
var _ = Describe("BMCSettings Controller ETag drift detection", func() {
	_ = SetupTest(nil)

	const bmcSettingsURI = "/redfish/v1/Managers/BMC/Settings"

	var (
		server    *metalv1alpha1.Server
		bmcObj    *metalv1alpha1.BMC
		bmcSecret *metalv1alpha1.BMCSecret
	)

	BeforeEach(func(ctx SpecContext) {
		By("Creating a BMCSecret")
		bmcSecret = &metalv1alpha1.BMCSecret{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-secret-",
			},
			Data: map[string][]byte{
				metalv1alpha1.BMCSecretUsernameKeyName: []byte("foo"),
				metalv1alpha1.BMCSecretPasswordKeyName: []byte("bar"),
			},
		}
		Expect(k8sClient.Create(ctx, bmcSecret)).To(Succeed())

		By("Creating a BMC resource")
		bmcObj = &metalv1alpha1.BMC{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-",
			},
			Spec: metalv1alpha1.BMCSpec{
				Endpoint: &metalv1alpha1.InlineEndpoint{
					IP:         metalv1alpha1.MustParseIP(MockServerIP),
					MACAddress: "23:11:8A:33:CF:EB",
				},
				Protocol: metalv1alpha1.Protocol{
					Name: metalv1alpha1.ProtocolRedfishLocal,
					Port: MockServerPort,
				},
				BMCSecretRef: v1.LocalObjectReference{
					Name: bmcSecret.Name,
				},
			},
		}
		Expect(k8sClient.Create(ctx, bmcObj)).To(Succeed())

		By("Ensuring that the Server resource will be created")
		server = &metalv1alpha1.Server{
			ObjectMeta: metav1.ObjectMeta{
				Name: bmcutils.GetServerNameFromBMCandIndex(0, bmcObj),
			},
			Spec: metalv1alpha1.ServerSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmcObj.Name},
			},
		}
		Expect(k8sClient.Create(ctx, server)).To(Succeed())

		By("Ensuring that the Server is in an available state")
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateAvailable
			server.Status.PowerState = metalv1alpha1.ServerOffPowerState
		})).Should(Succeed())

		Eventually(UpdateStatus(bmcObj, func() {
			bmcObj.Status.State = metalv1alpha1.BMCStateEnabled
		})).Should(Succeed())

		// The version gate in the controller requires bmcObj.Status.FirmwareVersion to match
		// spec.version. The sim-bmc controller populates it asynchronously from the mock, so wait
		// for it here to keep the version gate from parking tests in Pending under load.
		Eventually(Object(bmcObj)).Should(HaveField("Status.FirmwareVersion", mockUpServerBMCVersion))

		// Seed an initial ETag so PATCH responses return a real ETag for the controller to capture.
		mockServers[0].SetResourceETag(bmcSettingsURI, `W/"v0"`)
	})

	AfterEach(func(ctx SpecContext) {
		Expect(k8sClient.Delete(ctx, bmcObj)).To(Succeed())
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, server))).To(Succeed())
		Expect(k8sClient.Delete(ctx, bmcSecret)).To(Succeed())
		EnsureCleanState()
		mockServers[0].ResetBMCSettings("BMC")
	})

	newSettings := func(name string, setting map[string]string) *baseboardv1alpha1.BMCSettings {
		return &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{GenerateName: name},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmcObj.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version:                 "1.45.455b66-rev4",
						SettingsFlow:            []api.SettingsFlowItem{{Name: "flow1", Priority: 1, Settings: setting}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
			},
		}
	}

	// waitForSettled waits until the mock BMC reflects the expected value, guarding against async settle races.
	waitForSettled := func(key, want string) {
		Eventually(func() any {
			return mockServers[0].GetBMCSettingAttr("BMC")[key]
		}).Should(Equal(want))
		Consistently(func() any {
			return mockServers[0].GetBMCSettingAttr("BMC")[key]
		}, "300ms").Should(Equal(want))
	}

	It("records URI, ETag, and value hash in status.appliedETags after a successful apply", func(ctx SpecContext) {
		settings := newSettings("test-etag-apply-", map[string]string{"abc": "etag-test-value"})
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())

		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))

		Eventually(Object(settings)).Should(HaveField("Status.AppliedETags", HaveKey("abc")))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(settings), settings)).To(Succeed())
		entry := settings.Status.AppliedETags["abc"]
		Expect(entry.URI).To(Equal(bmcSettingsURI))
		Expect(entry.ETag).NotTo(BeEmpty())
		Expect(entry.ValueHash).To(Equal(hmacValueHash(testHMACKey, "etag-test-value")))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Get(settings)).Should(MatchError(ContainSubstring("not found")))
	})

	It("fast-path: does not correct out-of-band drift when the ETag is unchanged (documented Conservative-style limitation for the readable path)", func(ctx SpecContext) {
		settings := newSettings("test-etag-fastpath-", map[string]string{"abc": "fastpath-value"})
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())
		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))
		Eventually(Object(settings)).Should(HaveField("Status.AppliedETags", HaveKey("abc")))
		waitForSettled("abc", "fastpath-value")

		By("Silently drifting the BMC attribute without bumping the ETag")
		mockServers[0].SetBMCSettingAttr("BMC", "abc", "drifted-without-etag-bump")

		By("Ensuring the controller does not notice or correct the drift (ETag unchanged -> fast-path skip)")
		Consistently(func() any {
			return mockServers[0].GetBMCSettingAttr("BMC")["abc"]
		}).Should(Equal("drifted-without-etag-bump"))
		Consistently(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Get(settings)).Should(MatchError(ContainSubstring("not found")))
	})

	It("O4: when the ETag changes but the managed value is still correct, refreshes the stored ETag without re-applying", func(ctx SpecContext) {
		settings := newSettings("test-etag-refresh-", map[string]string{"abc": "refresh-value"})
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())
		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))
		Eventually(Object(settings)).Should(HaveField("Status.AppliedETags", HaveKey("abc")))
		waitForSettled("abc", "refresh-value")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(settings), settings)).To(Succeed())
		originalETag := settings.Status.AppliedETags["abc"].ETag

		By("Bumping the resource ETag without changing the managed value (e.g. an unrelated key changed)")
		bumped := mockServers[0].GetResourceETag(bmcSettingsURI)
		Expect(bumped).To(Equal(originalETag))
		mockServers[0].SetResourceETag(bmcSettingsURI, `W/"external-bump-1"`)

		By("Nudging the BMCSettings object so a reconcile re-checks drift")
		Eventually(Update(settings, func() {
			metav1.SetMetaDataAnnotation(&settings.ObjectMeta, "test.metal.ironcore.dev/nudge", fmt.Sprintf("%d", time.Now().UnixNano()))
		})).Should(Succeed())

		By("Ensuring the controller refreshes the stored ETag and does not re-apply")
		Eventually(func() string {
			current := &baseboardv1alpha1.BMCSettings{}
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(settings), current); err != nil {
				return ""
			}
			return current.Status.AppliedETags["abc"].ETag
		}).Should(Equal(`W/"external-bump-1"`))
		Consistently(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))
		Expect(mockServers[0].GetBMCSettingAttr("BMC")["abc"]).To(Equal("refresh-value"))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Get(settings)).Should(MatchError(ContainSubstring("not found")))
	})

	It("re-applies when the ETag changed and the managed value actually drifted", func(ctx SpecContext) {
		settings := newSettings("test-etag-drift-", map[string]string{"abc": "drift-value"})
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())
		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))
		Eventually(Object(settings)).Should(HaveField("Status.AppliedETags", HaveKey("abc")))
		waitForSettled("abc", "drift-value")

		By("Drifting the value and bumping the ETag, simulating an external change to the managed key")
		mockServers[0].SetBMCSettingAttr("BMC", "abc", "someone-elses-value")
		mockServers[0].SetResourceETag(bmcSettingsURI, `W/"external-bump-2"`)

		By("Nudging the BMCSettings object so a reconcile re-checks drift")
		Eventually(Update(settings, func() {
			metav1.SetMetaDataAnnotation(&settings.ObjectMeta, "test.metal.ironcore.dev/nudge", fmt.Sprintf("%d", time.Now().UnixNano()))
		})).Should(Succeed())

		By("Ensuring the controller detects the drift and re-applies the desired value")
		Eventually(func() any {
			return mockServers[0].GetBMCSettingAttr("BMC")["abc"]
		}).Should(Equal("drift-value"))
		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Get(settings)).Should(MatchError(ContainSubstring("not found")))
	})

	It("Strict write-only: reaches Applied and stays there (verifyOnly suppresses infinite re-apply loop)", func(ctx SpecContext) {
		// "abc" is the only key CheckBMCAttributes accepts on the mock; nil makes the GET return it as null (write-only semantics).
		mockServers[0].SetBMCSettingAttr("BMC", "abc", nil)

		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{GenerateName: "test-strict-wo-"},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef:               &v1.LocalObjectReference{Name: bmcObj.Name},
				WriteOnlyDriftPolicy: baseboardv1alpha1.WriteOnlyDriftPolicyStrict,
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version: "1.45.455b66-rev4",
						SettingsFlow: []api.SettingsFlowItem{{
							Name:     "flow1",
							Priority: 1,
							Settings: map[string]string{"abc": "s3cret"},
						}},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			_ = k8sClient.Delete(ctx, settings)
		})

		By("Ensuring the BMCSettings reaches Applied despite a Strict write-only key")
		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))

		By("Ensuring it stays Applied (does not reset to InProgress due to Strict re-apply loop)")
		Consistently(Object(settings), "2s").Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Get(settings)).Should(MatchError(ContainSubstring("not found")))
		mockServers[0].SetBMCSettingAttr("BMC", "abc", "bar")
		mockServers[0].SetResourceETag(bmcSettingsURI, `W/"v0"`)
	})

	It("applies settingsFlow priority groups sequentially, advancing only after each group is verified", func(ctx SpecContext) {
		// Overlapping keys make the intermediate priority value observable.
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{GenerateName: "test-flow-priority-"},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmcObj.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version: "1.45.455b66-rev4",
						SettingsFlow: []api.SettingsFlowItem{
							{Name: "step1", Priority: 1, Settings: map[string]string{"abc": "step1-value"}},
							{Name: "step2", Priority: 2, Settings: map[string]string{"abc": "step2-value"}},
						},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			_ = k8sClient.Delete(ctx, settings)
		})

		By("Waiting for step1 to reach Applied")
		Eventually(func() []baseboardv1alpha1.BMCSettingsFlowStatus {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(settings), settings); err != nil {
				return nil
			}
			return settings.Status.FlowState
		}).Should(ContainElement(baseboardv1alpha1.BMCSettingsFlowStatus{
			Name: "step1", Priority: 1, State: baseboardv1alpha1.BMCSettingsFlowStateApplied,
		}))

		By("Waiting for step2 to reach Applied")
		Eventually(func() []baseboardv1alpha1.BMCSettingsFlowStatus {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(settings), settings); err != nil {
				return nil
			}
			return settings.Status.FlowState
		}).Should(ConsistOf(
			baseboardv1alpha1.BMCSettingsFlowStatus{
				Name: "step1", Priority: 1, State: baseboardv1alpha1.BMCSettingsFlowStateApplied,
			},
			baseboardv1alpha1.BMCSettingsFlowStatus{
				Name: "step2", Priority: 2, State: baseboardv1alpha1.BMCSettingsFlowStateApplied,
			},
		))
		Expect(settings.Status.FlowState[0].Name).To(Equal("step1"), "priority 1 must complete before priority 2")
		Expect(settings.Status.FlowState[1].Name).To(Equal("step2"))

		By("Ensuring the BMCSettings overall state reaches Applied")
		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))

		By("Verifying the BMC has the final priority group's value")
		Eventually(func() any {
			return mockServers[0].GetBMCSettingAttr("BMC")["abc"]
		}).Should(Equal("step2-value"))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Get(settings)).Should(MatchError(ContainSubstring("not found")))
		mockServers[0].SetBMCSettingAttr("BMC", "abc", "bar")
		mockServers[0].SetResourceETag(bmcSettingsURI, `W/"v0"`)
	})

	It("marks matching settingsFlow groups Applied without requesting maintenance", func(ctx SpecContext) {
		mockServers[0].SetBMCSettingAttr("BMC", "abc", "already-correct")
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{GenerateName: "test-flow-noop-"},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCRef: &v1.LocalObjectReference{Name: bmcObj.Name},
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						Version: "1.45.455b66-rev4",
						SettingsFlow: []api.SettingsFlowItem{
							{Name: "step1", Priority: 1, Settings: map[string]string{"abc": "already-correct"}},
							{Name: "step2", Priority: 2, Settings: map[string]string{"abc": "already-correct"}},
						},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, settings)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			_ = k8sClient.Delete(ctx, settings)
		})

		Eventually(Object(settings)).Should(HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied))
		Eventually(Object(settings)).Should(HaveField("Status.FlowState", ConsistOf(
			baseboardv1alpha1.BMCSettingsFlowStatus{Name: "step1", Priority: 1, State: baseboardv1alpha1.BMCSettingsFlowStateApplied},
			baseboardv1alpha1.BMCSettingsFlowStatus{Name: "step2", Priority: 2, State: baseboardv1alpha1.BMCSettingsFlowStateApplied},
		)))
		Expect(settings.Status.ObservedGeneration).To(Equal(settings.Generation))
		Expect(settings.Spec.ServerMaintenanceRefs).To(BeEmpty())

		By("Reapplying an earlier priority after its desired value changes while the final value stays the same")
		prevGeneration := settings.Generation
		Eventually(Update(settings, func() {
			settings.Spec.SettingsFlow[0].Settings["abc"] = "updated-earlier-value"
		})).Should(Succeed())

		By("Waiting for the controller to observe the new generation and stay Applied")
		// The merged final value is unchanged (step2 still writes "already-correct"),
		// so the top-level diff is zero and the controller re-applies without leaving Applied.
		Eventually(Object(settings)).Should(SatisfyAll(
			HaveField("Status.State", baseboardv1alpha1.BMCSettingsStateApplied),
			HaveField("Status.ObservedGeneration", BeNumerically(">", prevGeneration)),
		))

		Expect(k8sClient.Delete(ctx, settings)).To(Succeed())
		Eventually(Get(settings)).Should(MatchError(ContainSubstring("not found")))
		mockServers[0].SetBMCSettingAttr("BMC", "abc", "bar")
		mockServers[0].SetResourceETag(bmcSettingsURI, `W/"v0"`)
	})
})

var _ = Describe("flowGroupDiff", func() {
	It("computes overlapping-key diffs from each priority group's own values", func(ctx SpecContext) {
		settings := &baseboardv1alpha1.BMCSettings{
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						SettingsFlow: []api.SettingsFlowItem{
							{Name: "step1", Priority: 1, Settings: map[string]string{"abc": "step1-value"}},
							{Name: "step2", Priority: 2, Settings: map[string]string{"abc": "step2-value"}},
						},
					},
				},
			},
		}
		bmcObj := &metalv1alpha1.BMC{}
		fakeClient := &flowDiffTestClient{attributes: schemas.SettingsAttributes{"abc": "original"}}
		r := &BMCSettingsReconciler{HMACKey: testHMACKey}
		mergedDiff := schemas.SettingsAttributes{"abc": "step2-value"}

		groupDiff, _, changed, err := r.flowGroupDiff(ctx, settings, bmcObj, fakeClient, mergedDiff, map[string]string{"abc": "step2-value"}, false)
		Expect(err).NotTo(HaveOccurred())
		Expect(changed).To(BeFalse())
		Expect(groupDiff).To(HaveKeyWithValue("abc", "step1-value"))

		fakeClient.attributes["abc"] = "step1-value"
		groupDiff, _, changed, err = r.flowGroupDiff(ctx, settings, bmcObj, fakeClient, mergedDiff, map[string]string{"abc": "step2-value"}, true)
		Expect(err).NotTo(HaveOccurred())
		Expect(changed).To(BeTrue())
		Expect(settings.Status.FlowState).To(ContainElement(HaveField("Name", "step1")))
		Expect(groupDiff).To(HaveKeyWithValue("abc", "step2-value"))

		fakeClient.attributes["abc"] = "step2-value"
		groupDiff, _, changed, err = r.flowGroupDiff(ctx, settings, bmcObj, fakeClient, schemas.SettingsAttributes{}, map[string]string{"abc": "step2-value"}, true)
		Expect(err).NotTo(HaveOccurred())
		Expect(changed).To(BeTrue())
		Expect(groupDiff).To(BeEmpty())
		Expect(settings.Status.FlowState).To(ConsistOf(
			baseboardv1alpha1.BMCSettingsFlowStatus{Name: "step1", Priority: 1, State: baseboardv1alpha1.BMCSettingsFlowStateApplied},
			baseboardv1alpha1.BMCSettingsFlowStatus{Name: "step2", Priority: 2, State: baseboardv1alpha1.BMCSettingsFlowStateApplied},
		))
	})
})

var _ = Describe("clearFlowStateOnGenerationChange", func() {
	It("clears FlowState for an older observed generation regardless of ChangesIssued reason", func() {
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{Generation: 2},
			Status: baseboardv1alpha1.BMCSettingsStatus{
				FlowState: []baseboardv1alpha1.BMCSettingsFlowStatus{
					{Name: "step1", Priority: 1, State: baseboardv1alpha1.BMCSettingsFlowStateApplied},
				},
			},
		}
		changesIssued := &metav1.Condition{
			Reason:             ReasonBMCSettingsVerificationPending,
			ObservedGeneration: 1,
		}

		r := &BMCSettingsReconciler{}
		Expect(r.clearFlowStateOnGenerationChange(settings, changesIssued)).To(BeTrue())

		Expect(settings.Status.FlowState).To(BeNil())
	})

	It("clears FlowState when Status.ObservedGeneration is stale", func() {
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{Generation: 2},
			Status: baseboardv1alpha1.BMCSettingsStatus{
				ObservedGeneration: 1,
				FlowState: []baseboardv1alpha1.BMCSettingsFlowStatus{
					{Name: "step1", Priority: 1, State: baseboardv1alpha1.BMCSettingsFlowStateApplied},
				},
			},
		}

		r := &BMCSettingsReconciler{}
		Expect(r.clearFlowStateOnGenerationChange(settings, &metav1.Condition{})).To(BeTrue())
		Expect(settings.Status.FlowState).To(BeNil())
	})

	It("resets a legacy Applied flow with no generation markers only once", func() {
		settings := &baseboardv1alpha1.BMCSettings{
			ObjectMeta: metav1.ObjectMeta{Generation: 2},
			Spec: baseboardv1alpha1.BMCSettingsSpec{
				BMCSettingsTemplate: baseboardv1alpha1.BMCSettingsTemplate{
					SettingsTemplate: api.SettingsTemplate{
						SettingsFlow: []api.SettingsFlowItem{{Name: "step1", Priority: 1}},
					},
				},
			},
			Status: baseboardv1alpha1.BMCSettingsStatus{
				State: baseboardv1alpha1.BMCSettingsStateApplied,
				FlowState: []baseboardv1alpha1.BMCSettingsFlowStatus{
					{Name: "step1", Priority: 1, State: baseboardv1alpha1.BMCSettingsFlowStateApplied},
				},
			},
		}

		r := &BMCSettingsReconciler{}
		Expect(r.clearFlowStateOnGenerationChange(settings, &metav1.Condition{})).To(BeTrue())
		Expect(settings.Status.FlowState).To(BeNil())
		settings.Status.State = ""
		settings.Status.ObservedGeneration = settings.Generation
		Expect(r.clearFlowStateOnGenerationChange(settings, &metav1.Condition{})).To(BeFalse())
	})
})

// These specs cover buildFallbackDiff — the pure-logic core of the no-ETag fallback path
// in getBMCSettingsDifference. Extracted so tests need no bmc.BMC mock.
var _ = Describe("buildFallbackDiff", func() {
	Context("readable key", func() {
		It("includes key when string value differs", func() {
			current := schemas.SettingsAttributes{"ntp": "old.example.com"}
			diff, errs := buildFallbackDiff(map[string]string{"ntp": "new.example.com"}, current, nil, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("ntp", "new.example.com"))
		})

		It("omits key when string value is unchanged", func() {
			current := schemas.SettingsAttributes{"ntp": "same.example.com"}
			diff, errs := buildFallbackDiff(map[string]string{"ntp": "same.example.com"}, current, nil, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(BeEmpty())
		})

		It("includes bool key when value differs — returns bool, not string", func() {
			current := schemas.SettingsAttributes{"pxe-enabled": true}
			diff, errs := buildFallbackDiff(map[string]string{"pxe-enabled": "false"}, current, nil, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("pxe-enabled", false))
		})

		It("omits bool key when value is unchanged", func() {
			current := schemas.SettingsAttributes{"pxe-enabled": true}
			diff, errs := buildFallbackDiff(map[string]string{"pxe-enabled": "true"}, current, nil, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(BeEmpty())
		})

		It("surfaces error and skips bool key when desired value is not a valid boolean", func() {
			current := schemas.SettingsAttributes{"pxe-enabled": true}
			diff, errs := buildFallbackDiff(map[string]string{"pxe-enabled": "yes"}, current, nil, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).NotTo(BeEmpty())
			Expect(diff).To(BeEmpty())
		})

		It("includes key when absent from GET response (write-only, no null)", func() {
			current := schemas.SettingsAttributes{}
			diff, errs := buildFallbackDiff(map[string]string{"absent-key": "value"}, current, nil, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("absent-key", "value"))
		})

		It("Conservative: skips absent key on subsequent reconcile when stored fingerprint matches", func() {
			current := schemas.SettingsAttributes{}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"absent-key": {URI: "/redfish/v1/Managers/BMC/Settings", ETag: `W/"v1"`, ValueHash: hmacValueHash(testHMACKey, "value")},
			}
			diff, errs := buildFallbackDiff(map[string]string{"absent-key": "value"}, current, stored, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(BeEmpty())
		})

		It("Conservative: re-applies absent key when desired value changed", func() {
			current := schemas.SettingsAttributes{}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"absent-key": {URI: "/redfish/v1/Managers/BMC/Settings", ETag: `W/"v1"`, ValueHash: hmacValueHash(testHMACKey, "old-value")},
			}
			diff, errs := buildFallbackDiff(map[string]string{"absent-key": "new-value"}, current, stored, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("absent-key", "new-value"))
		})

		It("Strict: always applies absent key regardless of stored fingerprint", func() {
			current := schemas.SettingsAttributes{}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"absent-key": {URI: "/redfish/v1/Managers/BMC/Settings", ETag: `W/"v1"`, ValueHash: hmacValueHash(testHMACKey, "value")},
			}
			diff, errs := buildFallbackDiff(map[string]string{"absent-key": "value"}, current, stored, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("absent-key", "value"))
		})
	})

	Context("null-returning write-only key", func() {
		It("Conservative: applies null key on first apply (no stored entry ⇒ fingerprint unknown)", func() {
			current := schemas.SettingsAttributes{"password": nil}
			diff, errs := buildFallbackDiff(map[string]string{"password": "s3cret"}, current, nil, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("password", "s3cret"), "Conservative: null key with no stored entry must be applied")
		})

		It("Conservative: skips null key on subsequent reconcile when stored fingerprint matches", func() {
			current := schemas.SettingsAttributes{"password": nil}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"password": {URI: "/redfish/v1/Managers/BMC/Settings", ETag: `W/"v1"`, ValueHash: hmacValueHash(testHMACKey, "s3cret")},
			}
			diff, errs := buildFallbackDiff(map[string]string{"password": "s3cret"}, current, stored, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(BeEmpty(), "Conservative: null key skipped when stored fingerprint matches")
		})

		It("Conservative: re-applies null key on subsequent reconcile when desired value changed", func() {
			current := schemas.SettingsAttributes{"password": nil}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"password": {URI: "/redfish/v1/Managers/BMC/Settings", ETag: `W/"v1"`, ValueHash: hmacValueHash(testHMACKey, "old-secret")},
			}
			diff, errs := buildFallbackDiff(map[string]string{"password": "rotated-secret"}, current, stored, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("password", "rotated-secret"), "Conservative: re-apply when desired value changed")
		})

		It("Strict: always applies null key regardless of stored fingerprint", func() {
			current := schemas.SettingsAttributes{"password": nil}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"password": {URI: "/redfish/v1/Managers/BMC/Settings", ETag: `W/"v1"`, ValueHash: hmacValueHash(testHMACKey, "s3cret")},
			}
			diff, errs := buildFallbackDiff(map[string]string{"password": "s3cret"}, current, stored, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, false)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("password", "s3cret"), "Strict: null write-only key must always be applied")
		})

		It("mix of null and readable keys: Conservative applies null key on first apply and also diffs readable key", func() {
			current := schemas.SettingsAttributes{"password": nil, "ntp": "old.example.com"}
			diff, errs := buildFallbackDiff(
				map[string]string{"password": "s3cret", "ntp": "new.example.com"},
				current, nil, testHMACKey,
				baseboardv1alpha1.WriteOnlyDriftPolicyConservative, false,
			)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("ntp", "new.example.com"))
			Expect(diff).To(HaveKeyWithValue("password", "s3cret"), "Conservative: null key applied on first apply")
		})
	})

	Context("verifyOnly mode", func() {
		It("Strict: skips absent write-only key when stored fingerprint matches", func() {
			current := schemas.SettingsAttributes{}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"absent-key": {URI: "/redfish/v1/Managers/BMC/Settings", ETag: `W/"v1"`, ValueHash: hmacValueHash(testHMACKey, "value")},
			}
			diff, errs := buildFallbackDiff(map[string]string{"absent-key": "value"}, current, stored, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, true)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(BeEmpty())
		})

		It("Strict: skips null write-only key when stored fingerprint matches", func() {
			current := schemas.SettingsAttributes{"password": nil}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"password": {URI: "/redfish/v1/Managers/BMC/Settings", ETag: `W/"v1"`, ValueHash: hmacValueHash(testHMACKey, "s3cret")},
			}
			diff, errs := buildFallbackDiff(map[string]string{"password": "s3cret"}, current, stored, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, true)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(BeEmpty())
		})

		It("Strict: still includes write-only key when desired value changed", func() {
			current := schemas.SettingsAttributes{}
			stored := map[string]baseboardv1alpha1.BMCSettingsApplyResultEntry{
				"absent-key": {URI: "/redfish/v1/Managers/BMC/Settings", ETag: `W/"v1"`, ValueHash: hmacValueHash(testHMACKey, "old-value")},
			}
			diff, errs := buildFallbackDiff(map[string]string{"absent-key": "new-value"}, current, stored, testHMACKey, baseboardv1alpha1.WriteOnlyDriftPolicyStrict, true)
			Expect(errs).To(BeEmpty())
			Expect(diff).To(HaveKeyWithValue("absent-key", "new-value"))
		})
	})
})
