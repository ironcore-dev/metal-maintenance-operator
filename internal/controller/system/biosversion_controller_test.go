// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package system

import (
	"time"

	"github.com/ironcore-dev/controller-utils/conditionutils"
	"github.com/ironcore-dev/controller-utils/metautils"
	"github.com/ironcore-dev/metal-maintenance-operator/api"
	maintenancev1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/maintenance/v1alpha1"
	systemv1alpha1 "github.com/ironcore-dev/metal-maintenance-operator/api/system/v1alpha1"
	"github.com/ironcore-dev/metal-maintenance-operator/bmc"
	constants "github.com/ironcore-dev/metal-maintenance-operator/internal/constants"
	testutils "github.com/ironcore-dev/metal-maintenance-operator/internal/testutil"
	bmcutils "github.com/ironcore-dev/metal-maintenance-operator/pkg/bmcutils"
	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	. "sigs.k8s.io/controller-runtime/pkg/envtest/komega"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("BIOSVersion Controller", func() {
	ns := SetupTest(nil)

	var (
		server    *metalv1alpha1.Server
		bmcSecret *metalv1alpha1.BMCSecret
	)
	const upgradeServerBiosVersion string = "P80 v1.45 (12/06/2017)"

	BeforeEach(func(ctx SpecContext) {
		By("Creating a BMCSecret")
		bmcSecret = &metalv1alpha1.BMCSecret{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-",
			},
			Data: map[string][]byte{
				metalv1alpha1.BMCSecretUsernameKeyName: []byte("foo"),
				metalv1alpha1.BMCSecretPasswordKeyName: []byte("bar"),
			},
		}
		Expect(k8sClient.Create(ctx, bmcSecret)).To(Succeed())

		By("Creating a Server")
		server = &metalv1alpha1.Server{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-maintenance-",
			},
			Spec: metalv1alpha1.ServerSpec{
				SystemUUID: "38947555-7742-3448-3784-823347823834",
				BMC: &metalv1alpha1.BMCAccess{
					Protocol: metalv1alpha1.Protocol{
						Name: metalv1alpha1.ProtocolRedfishLocal,
						Port: MockServerPort,
					},
					Address: MockServerIP,
					BMCSecretRef: v1.LocalObjectReference{
						Name: bmcSecret.Name,
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, server)).To(Succeed())

		By("Ensuring that the Server is in available state")
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateAvailable
		})).Should(Succeed())
	})

	AfterEach(func(ctx SpecContext) {
		Expect(k8sClient.Delete(ctx, server)).To(Succeed())
		Expect(k8sClient.Delete(ctx, bmcSecret)).To(Succeed())
		EnsureCleanState()
		mockServers[0].ResetUpgradeTask(server.Spec.SystemURI)
	})

	It("should successfully mark completed if no BIOS version change", func(ctx SpecContext) {
		By("Ensuring that the server has Available state")
		Eventually(Object(server)).Should(
			HaveField("Status.State", metalv1alpha1.ServerStateAvailable),
		)
		By("Creating a BIOSVersion")
		biosVersion := &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-",
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{
						Version:                 mockUpServerBiosVersion,
						Image:                   api.ImageSpec{URI: mockUpServerBiosVersion},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())

		By("Ensuring that BIOS upgrade has completed")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateCompleted),
		)

		By("Ensuring that BIOS upgrade Conditions has not created")
		Consistently(Object(biosVersion)).Should(
			HaveField("Status.Conditions", BeNil()),
		)

		By("Ensuring that the Maintenance resource has NOT been created")
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Consistently(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))

		By("Deleting the BIOSVersion")
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())

		By("Ensuring that the BiosVersion has been removed")
		Eventually(Get(biosVersion)).Should(Satisfy(apierrors.IsNotFound))
		Consistently(Get(biosVersion)).Should(Satisfy(apierrors.IsNotFound))
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should successfully Start and monitor Upgrade task to completion", func(ctx SpecContext) {
		// mocked at
		// metal-operator/bmc/redfish_local.go mockedBIOS*
		// note: ImageURI need to have the version string.

		acc := conditionutils.NewAccessor(conditionutils.AccessorOptions{})

		By("Ensuring that the server has Available state")
		Eventually(Object(server)).Should(
			HaveField("Status.State", metalv1alpha1.ServerStateAvailable),
		)
		By("Creating a BIOSVersion")
		biosVersion := &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-",
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{
						Version:                 upgradeServerBiosVersion,
						Image:                   api.ImageSpec{URI: upgradeServerBiosVersion},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())

		By("Ensuring that the biosVersion has entered Inprogress state")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateInProgress),
		)

		By("Ensuring that the Maintenance resource has been created")
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", Not(BeEmpty())))

		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns.Name,
				Name:      biosVersion.Name,
			},
		}
		Eventually(Get(serverMaintenance)).Should(Succeed())

		By("Ensuring that the Maintenance resource has been referenced by biosVersion")
		Eventually(Object(biosVersion)).Should(
			HaveField("Spec.ServerMaintenanceRef", &metalv1alpha1.ObjectReference{
				Namespace: serverMaintenance.Namespace,
				Name:      serverMaintenance.Name,
			}),
		)

		By("Ensuring that Server in Maintenance state")
		Eventually(Object(server)).Should(testutils.ServerParkedFor(serverMaintenance))

		By("Ensuring that both BMCVersion and BIOSVersion report consistent InProgress state while waiting on maintenance")
		// This test verifies that both version CRDs use the same state enum value when waiting on maintenance
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateInProgress),
		)

		ensureBiosVersionConditionTransition(acc, biosVersion)

		By("Ensuring that BIOS upgrade has completed")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateCompleted),
		)

		By("Ensuring that BIOSVersion has removed Maintenance")
		Eventually(Object(biosVersion)).Should(
			HaveField("Spec.ServerMaintenanceRef", BeNil()),
		)
		Consistently(Object(biosVersion)).Should(
			HaveField("Spec.ServerMaintenanceRef", BeNil()),
		)

		Consistently(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))

		By("Deleting the BIOSVersion")
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())

		By("Ensuring that the BiosVersion has been removed")
		Eventually(Get(biosVersion)).Should(Satisfy(apierrors.IsNotFound))
		Consistently(Get(biosVersion)).Should(Satisfy(apierrors.IsNotFound))
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should upgrade servers BIOS when in reserved state", func(ctx SpecContext) {
		// mocked at
		// metal-operator/bmc/redfish_local.go mockedBIOS*
		// note: ImageURI need to have the version string.

		acc := conditionutils.NewAccessor(conditionutils.AccessorOptions{})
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
		Eventually(Object(server)).Should(
			HaveField("Status.State", metalv1alpha1.ServerStateReserved),
		)

		By("Creating a BIOSVersion")
		biosVersion := &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-",
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{
						Version:                 upgradeServerBiosVersion,
						Image:                   api.ImageSpec{URI: upgradeServerBiosVersion},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())

		By("Ensuring that the biosVersion has entered Inprogress state")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateInProgress),
		)

		By("Ensuring that the Maintenance resource has been created")
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", Not(BeEmpty())))

		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns.Name,
				Name:      biosVersion.Name,
			},
		}
		Eventually(Get(serverMaintenance)).Should(Succeed())

		By("Ensuring that the Maintenance resource has been referenced by biosVersion")
		Eventually(Object(biosVersion)).Should(
			HaveField("Spec.ServerMaintenanceRef", &metalv1alpha1.ObjectReference{
				Namespace: serverMaintenance.Namespace,
				Name:      serverMaintenance.Name,
			}),
		)

		By("Ensuring that the biosVersion has Inprogress state and waiting")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateInProgress),
		)

		By("Approving the maintenance")
		Eventually(Update(serverClaim, func() {
			metautils.SetLabel(serverClaim, maintenancev1alpha1.ServerMaintenanceApprovedLabelKey, trueValue)
		})).Should(Succeed())

		By("Ensuring that Server in Maintenance state")
		Eventually(Object(server)).Should(testutils.ServerParkedFor(serverMaintenance))

		ensureBiosVersionConditionTransition(acc, biosVersion)

		By("Ensuring that BIOS upgrade has completed")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateCompleted),
		)

		By("Ensuring that BIOSVersion has removed Maintenance")
		Eventually(Object(biosVersion)).Should(
			HaveField("Spec.ServerMaintenanceRef", BeNil()),
		)
		Consistently(Object(biosVersion)).Should(
			HaveField("Spec.ServerMaintenanceRef", BeNil()),
		)

		Consistently(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))

		By("Deleting the BIOSVersion")
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())

		By("Ensuring that the BiosVersion has been removed")
		Eventually(Get(biosVersion)).Should(Satisfy(apierrors.IsNotFound))
		Consistently(Get(biosVersion)).Should(Satisfy(apierrors.IsNotFound))

		// cleanup
		Expect(k8sClient.Delete(ctx, serverClaim)).To(Succeed())
		Eventually(Object(server)).Should(SatisfyAll(
			testutils.ServerNotParked,
			HaveField("Status.State", Not(Equal(metalv1alpha1.ServerStateReserved))),
		))
	})

	It("should allow retry using annotation", func(ctx SpecContext) {
		failedAutoRetryCount := 2
		By("Creating a BIOSVersion")
		biosVersion := &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-",
				Annotations: map[string]string{
					constants.OperationAnnotation: constants.OperationAnnotationRetry,
				},
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{
						Version:                 upgradeServerBiosVersion + " fail",
						Image:                   api.ImageSpec{URI: upgradeServerBiosVersion + " fail"},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
						RetryPolicy:             &api.RetryPolicy{MaxAttempts: new(int32(failedAutoRetryCount))},
					},
				},
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())

		By("Ensuring that the BIOS Version has started retry and FailedAttempts is set")
		Eventually(func(g Gomega) bool {
			g.Expect(Get(biosVersion)()).To(Succeed())
			return biosVersion.Status.FailedAttempts > int32(0)
		}).WithPolling((1 * time.Millisecond)).Should(BeTrue())

		Eventually(Object(biosVersion)).Should(SatisfyAll(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateFailed),
			HaveField("Status.FailedAttempts", Equal(int32(failedAutoRetryCount))),
		))

		Eventually(Object(biosVersion)).Should(
			HaveField("ObjectMeta.Annotations", Not(HaveKey(constants.OperationAnnotation))),
		)

		By("Ensuring that the BIOSVersion has not been changed")
		Consistently(Object(biosVersion), "250ms").Should(SatisfyAll(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateFailed),
			HaveField("Status.FailedAttempts", Equal(int32(failedAutoRetryCount))),
		))

		// cleanup
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())
		// clean up maintenance if any, as the test not auto delete child objects
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Expect(k8sClient.List(ctx, &serverMaintenanceList)).To(Succeed())
		for _, maintenance := range serverMaintenanceList.Items {
			if metav1.IsControlledBy(&maintenance, biosVersion) {
				Expect(k8sClient.Delete(ctx, &maintenance)).To(Succeed())
			}
		}
		Eventually(func(g Gomega) int {
			g.Expect(k8sClient.List(ctx, &serverMaintenanceList, client.InNamespace(ns.Name))).To(Succeed())
			owned := 0
			for i := range serverMaintenanceList.Items {
				if metav1.IsControlledBy(&serverMaintenanceList.Items[i], biosVersion) {
					owned++
				}
			}
			return owned
		}).Should(Equal(0))
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should reset the completion condition on the Server when a previously Completed BIOSVersion drifts", func(ctx SpecContext) {
		By("Creating a BIOSVersion with a CompletionConditionType, matching the current version")
		biosVersion := &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-drift-reset-",
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{
						Version:                 mockUpServerBiosVersion,
						Image:                   api.ImageSpec{URI: mockUpServerBiosVersion},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
					ReadinessGating: api.ReadinessGating{
						CompletionConditionType: "BIOSVersionUpgraded",
					},
				},
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())

		By("Ensuring that BIOS upgrade has completed")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateCompleted),
		)

		By("Ensuring the completion condition has been patched True onto the Server")
		Eventually(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BIOSVersionUpgraded"),
					HaveField("Status", metav1.ConditionTrue),
				),
			)),
		)

		By("Simulating drift/restart by requesting a different version than what is installed")
		Eventually(Update(biosVersion, func() {
			biosVersion.Spec.Version = upgradeServerBiosVersion
			biosVersion.Spec.Image = api.ImageSpec{URI: upgradeServerBiosVersion}
		})).Should(Succeed())

		By("Ensuring the completion condition is reset away from True on the Server once drift is detected")
		Eventually(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BIOSVersionUpgraded"),
					HaveField("Status", Not(Equal(metav1.ConditionTrue))),
				),
			)),
		)

		By("Ensuring the BIOSVersion re-upgrades and reaches Completed again")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateCompleted),
		)

		By("Ensuring the completion condition is patched True again once re-completed")
		Eventually(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BIOSVersionUpgraded"),
					HaveField("Status", metav1.ConditionTrue),
				),
			)),
		)

		By("Deleting the BIOSVersion")
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should release a held ServerMaintenance while readiness gates are not satisfied", func(ctx SpecContext) {
		By("Creating a BIOSVersion with a ReadinessGate that is not satisfied on the Server")
		biosVersion := &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-release-maintenance-",
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{
						Version:                 upgradeServerBiosVersion,
						Image:                   api.ImageSpec{URI: upgradeServerBiosVersion},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyOwnerApproval,
					},
					ReadinessGating: api.ReadinessGating{
						ReadinessGates: []metalv1alpha1.ConditionRequirement{{
							Type:           "SomePrerequisiteReady",
							RequiredStatus: metav1.ConditionTrue,
						}},
					},
				},
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())
		Eventually(Object(biosVersion)).Should(HaveField("Status.State", systemv1alpha1.BIOSVersionStatePending))

		By("Simulating a ServerMaintenance carried over into Pending, as after a retry")
		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns.Name, Name: biosVersion.Name},
			Spec: maintenancev1alpha1.ServerMaintenanceSpec{
				Policy:    maintenancev1alpha1.ServerMaintenancePolicyOwnerApproval,
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(controllerutil.SetControllerReference(biosVersion, serverMaintenance, k8sClient.Scheme())).To(Succeed())
		Expect(k8sClient.Create(ctx, serverMaintenance)).To(Succeed())
		Eventually(Update(biosVersion, func() {
			biosVersion.Spec.ServerMaintenanceRef = &metalv1alpha1.ObjectReference{
				Namespace: serverMaintenance.Namespace,
				Name:      serverMaintenance.Name,
			}
		})).Should(Succeed())

		By("Ensuring the ServerMaintenance is released although the BIOSVersion stays Pending")
		Eventually(Object(biosVersion)).Should(SatisfyAll(
			HaveField("Spec.ServerMaintenanceRef", BeNil()),
			HaveField("Status.State", systemv1alpha1.BIOSVersionStatePending),
		))
		Eventually(Get(serverMaintenance)).Should(Satisfy(apierrors.IsNotFound))

		By("Deleting the BIOSVersion")
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())
	})

	It("should wait for readiness gates to be satisfied before starting the upgrade", func(ctx SpecContext) {
		By("Creating a BIOSVersion with a ReadinessGate that is not yet satisfied on the Server")
		biosVersion := &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-readiness-gate-",
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{
						Version:                 upgradeServerBiosVersion,
						Image:                   api.ImageSpec{URI: upgradeServerBiosVersion},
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
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())

		By("Ensuring that the BIOSVersion remains Pending because the readiness gate is not satisfied")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStatePending),
		)
		Consistently(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStatePending),
		)

		By("Ensuring the ReadinessGatesSatisfied condition is False on the BIOSVersion")
		Eventually(Object(biosVersion)).Should(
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

		By("Ensuring that the BIOSVersion now proceeds and reaches Completed")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateCompleted),
		)

		By("Deleting the BIOSVersion")
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})

	It("should stay Completed and skip re-actuation when readiness gates become unsatisfied again after completion", func(ctx SpecContext) {
		By("Satisfying the readiness gate on the Server up front")
		Eventually(UpdateStatus(server, func() {
			apimeta.SetStatusCondition(&server.Status.Conditions, metav1.Condition{
				Type:   "SiblingGateReady",
				Status: metav1.ConditionTrue,
				Reason: "Ready",
			})
		})).Should(Succeed())

		By("Creating a BIOSVersion gated on that condition, with a CompletionConditionType")
		biosVersion := &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-readiness-gate-recheck-",
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{
						Version:                 upgradeServerBiosVersion,
						Image:                   api.ImageSpec{URI: upgradeServerBiosVersion},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
					ReadinessGating: api.ReadinessGating{
						ReadinessGates: []metalv1alpha1.ConditionRequirement{
							{
								Type:           "SiblingGateReady",
								RequiredStatus: metav1.ConditionTrue,
							},
						},
						CompletionConditionType: "BIOSVersionGateRecheckUpgraded",
					},
				},
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())

		By("Ensuring the BIOSVersion reaches Completed")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateCompleted),
		)

		By("Ensuring the completion condition has been patched True onto the Server")
		Eventually(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BIOSVersionGateRecheckUpgraded"),
					HaveField("Status", metav1.ConditionTrue),
				),
			)),
		)

		By("Flipping the readiness gate back to unsatisfied on the Server")
		Eventually(UpdateStatus(server, func() {
			apimeta.SetStatusCondition(&server.Status.Conditions, metav1.Condition{
				Type:   "SiblingGateReady",
				Status: metav1.ConditionFalse,
				Reason: "NoLongerReady",
			})
		})).Should(Succeed())

		By("Ensuring the ReadinessGatesSatisfied condition goes False on the BIOSVersion")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", ConditionReadinessGatesSatisfied),
					HaveField("Status", metav1.ConditionFalse),
					HaveField("Reason", ReasonReadinessGatesNotSatisfied),
				),
			)),
		)

		By("Ensuring the BIOSVersion stays Completed and does not re-actuate")
		Consistently(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateCompleted),
		)

		By("Ensuring the completion condition on the Server is left untouched (still True) while gates are unsatisfied")
		Consistently(Object(server)).Should(
			HaveField("Status.Conditions", ContainElement(
				SatisfyAll(
					HaveField("Type", "BIOSVersionGateRecheckUpgraded"),
					HaveField("Status", metav1.ConditionTrue),
				),
			)),
		)

		By("Deleting the BIOSVersion")
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})
})

var _ = Describe("BIOSVersion Controller with BMCRef BMC", func() {

	ns := SetupTest(nil)

	var (
		server    *metalv1alpha1.Server
		bmcObj    *metalv1alpha1.BMC
		bmcSecret *metalv1alpha1.BMCSecret
	)
	const upgradeServerBiosVersion = "P80 v1.45 (12/06/2017)"
	BeforeEach(func(ctx SpecContext) {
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
		bmcObj = &metalv1alpha1.BMC{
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
		Expect(k8sClient.Create(ctx, bmcObj)).To(Succeed())

		By("Ensuring that the Server resource will be created")
		server = &metalv1alpha1.Server{
			ObjectMeta: metav1.ObjectMeta{
				Name: bmcutils.GetServerNameFromBMCandIndex(0, bmcObj),
			},
		}
		Eventually(Get(server)).Should(Succeed())

		By("Ensuring that the Server is in available state")
		Eventually(UpdateStatus(server, func() {
			server.Status.State = metalv1alpha1.ServerStateAvailable
		})).Should(Succeed())
	})

	AfterEach(func(ctx SpecContext) {
		Expect(k8sClient.Delete(ctx, server)).To(Succeed())
		Expect(k8sClient.Delete(ctx, bmcObj)).To(Succeed())
		Expect(k8sClient.Delete(ctx, bmcSecret)).To(Succeed())
		EnsureCleanState()
		mockServers[0].ResetUpgradeTask(server.Spec.SystemURI)
	})
	It("should successfully Start and monitor Upgrade task to completion", func(ctx SpecContext) {
		// mocked at
		// metal-operator/bmc/redfish_local.go mockedBIOS*
		// note: ImageURI need to have the version string.

		acc := conditionutils.NewAccessor(conditionutils.AccessorOptions{})

		By("Ensuring that the server has Available state")
		Eventually(Object(server)).Should(
			HaveField("Status.State", metalv1alpha1.ServerStateAvailable),
		)
		By("Creating a BIOSVersion")
		biosVersion := &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-",
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{
						Version:                 upgradeServerBiosVersion,
						Image:                   api.ImageSpec{URI: upgradeServerBiosVersion},
						ServerMaintenancePolicy: maintenancev1alpha1.ServerMaintenancePolicyEnforced,
					},
				},
				ServerRef: &v1.LocalObjectReference{Name: server.Name},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())

		By("Ensuring that the biosVersion has entered Inprogress state")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateInProgress),
		)

		By("Ensuring that the Maintenance resource has been created")
		var serverMaintenanceList maintenancev1alpha1.ServerMaintenanceList
		Eventually(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", Not(BeEmpty())))

		serverMaintenance := &maintenancev1alpha1.ServerMaintenance{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns.Name,
				Name:      biosVersion.Name,
			},
		}
		Eventually(Get(serverMaintenance)).Should(Succeed())

		By("Ensuring that the Maintenance resource has been referenced by biosVersion")
		Eventually(Object(biosVersion)).Should(
			HaveField("Spec.ServerMaintenanceRef", &metalv1alpha1.ObjectReference{
				Namespace: serverMaintenance.Namespace,
				Name:      serverMaintenance.Name,
			}),
		)

		By("Ensuring that Server in Maintenance state")
		Eventually(Object(server)).Should(testutils.ServerParkedFor(serverMaintenance))

		ensureBiosVersionConditionTransition(acc, biosVersion)

		By("Ensuring that BIOS upgrade has completed")
		Eventually(Object(biosVersion)).Should(
			HaveField("Status.State", systemv1alpha1.BIOSVersionStateCompleted),
		)

		By("Ensuring that BIOSVersion has removed Maintenance")
		Eventually(Object(biosVersion)).Should(
			HaveField("Spec.ServerMaintenanceRef", BeNil()),
		)
		Consistently(Object(biosVersion)).Should(
			HaveField("Spec.ServerMaintenanceRef", BeNil()),
		)

		Consistently(ObjectList(&serverMaintenanceList)).Should(HaveField("Items", BeEmpty()))

		By("Deleting the BIOSVersion")
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())

		By("Ensuring that the BiosVersion has been removed")
		Eventually(Get(biosVersion)).Should(Satisfy(apierrors.IsNotFound))
		Consistently(Get(biosVersion)).Should(Satisfy(apierrors.IsNotFound))
		Eventually(Object(server)).Should(testutils.ServerNotParked)
	})
})

func ensureBiosVersionConditionTransition(acc *conditionutils.Accessor, biosVersion *systemv1alpha1.BIOSVersion) {
	GinkgoHelper()
	By("Ensuring that BIOS Conditions have reached expected state 'biosVersionUpgradeIssued'")
	condIssue := &metav1.Condition{}
	Eventually(
		func(g Gomega) int {
			g.Expect(Get(biosVersion)()).To(Succeed())
			return len(biosVersion.Status.Conditions)
		}).Should(BeNumerically(">=", 1))
	Eventually(
		func(g Gomega) bool {
			g.Expect(Get(biosVersion)()).To(Succeed())
			g.Expect(acc.FindSlice(biosVersion.Status.Conditions, constants.ConditionVersionUpgradeIssued, condIssue)).To(BeTrue())
			return condIssue.Status == metav1.ConditionTrue
		}).Should(BeTrue())

	By("Ensuring that BIOSVersion has updated the taskStatus with taskURI")
	Eventually(func(g Gomega) {
		g.Expect(Get(biosVersion)()).To(Succeed())
		g.Expect(biosVersion.Status.UpgradeTask).NotTo(BeNil())
		g.Expect(biosVersion.Status.UpgradeTask.URI).To(Equal(bmc.DummyMockTaskForUpgrade))
	}).Should(Succeed())

	By("Ensuring that BIOS Conditions have reached expected state 'biosVersionUpgradeCompleted'")
	condComplete := &metav1.Condition{}
	Eventually(
		func(g Gomega) int {
			g.Expect(Get(biosVersion)()).To(Succeed())
			return len(biosVersion.Status.Conditions)
		}).Should(BeNumerically(">=", 2))
	Eventually(
		func(g Gomega) bool {
			g.Expect(Get(biosVersion)()).To(Succeed())
			g.Expect(acc.FindSlice(biosVersion.Status.Conditions, constants.ConditionVersionUpgradeCompleted, condComplete)).To(BeTrue())
			return condComplete.Status == metav1.ConditionTrue
		}).Should(BeTrue())

	By("Ensuring that BIOS Conditions have reached expected state 'biosVersionUpgradeRebootServerPoweroff'")
	rebootStart := &metav1.Condition{}
	Eventually(
		func(g Gomega) int {
			g.Expect(Get(biosVersion)()).To(Succeed())
			return len(biosVersion.Status.Conditions)
		}).Should(BeNumerically(">=", 3))
	Eventually(
		func(g Gomega) bool {
			g.Expect(Get(biosVersion)()).To(Succeed())
			g.Expect(acc.FindSlice(biosVersion.Status.Conditions, ConditionUpgradeRebootIssued, rebootStart)).To(BeTrue())
			return rebootStart.Status == metav1.ConditionTrue
		}).Should(BeTrue())

	By("Ensuring that BIOS Conditions have reached expected state 'biosVersionUpgradeRebootServerPowerOn'")
	rebootComplete := &metav1.Condition{}
	Eventually(func(g Gomega) int {
		g.Expect(Get(biosVersion)()).To(Succeed())
		return len(biosVersion.Status.Conditions)
	}).Should(BeNumerically(">=", 4))
	Eventually(func(g Gomega) bool {
		g.Expect(Get(biosVersion)()).To(Succeed())
		g.Expect(acc.FindSlice(biosVersion.Status.Conditions, ConditionUpgradePowerOn, rebootComplete)).To(BeTrue())
		return rebootComplete.Status == metav1.ConditionTrue
	}).Should(BeTrue())

	By("Ensuring that BIOS Conditions have reached expected state 'biosVersionUpgradeVerificationCondition'")
	verificationComplete := &metav1.Condition{}
	Eventually(func(g Gomega) int {
		g.Expect(Get(biosVersion)()).To(Succeed())
		return len(biosVersion.Status.Conditions)
	}).Should(BeNumerically(">=", 5))
	Eventually(func(g Gomega) bool {
		g.Expect(Get(biosVersion)()).To(Succeed())
		g.Expect(acc.FindSlice(biosVersion.Status.Conditions, constants.ConditionVersionUpgradeVerification, verificationComplete)).To(BeTrue())
		return verificationComplete.Status == metav1.ConditionTrue
	}).Should(BeTrue())
}

var _ = Describe("BIOSVersion upgrade timeout", func() {
	var (
		acc         *conditionutils.Accessor
		biosVersion *systemv1alpha1.BIOSVersion
	)

	BeforeEach(func(ctx SpecContext) {
		acc = conditionutils.NewAccessor(conditionutils.AccessorOptions{})
		biosVersion = &systemv1alpha1.BIOSVersion{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "timeout-",
				Annotations:  map[string]string{constants.OperationAnnotation: constants.OperationAnnotationIgnore},
			},
			Spec: systemv1alpha1.BIOSVersionSpec{
				BIOSVersionTemplate: systemv1alpha1.BIOSVersionTemplate{
					VersionTemplate: api.VersionTemplate{Version: "1.0", Image: api.ImageSpec{URI: "1.0"}},
				},
				ServerRef: &v1.LocalObjectReference{Name: "no-such-server"},
			},
		}
		Expect(k8sClient.Create(ctx, biosVersion)).To(Succeed())
	})

	AfterEach(func(ctx SpecContext) {
		Expect(k8sClient.Delete(ctx, biosVersion)).To(Succeed())
	})

	// issued puts the BIOSVersion InProgress with the upgrade issued at the given time.
	issued := func(ctx SpecContext, at time.Time) {
		Eventually(UpdateStatus(biosVersion, func() {
			biosVersion.Status.State = systemv1alpha1.BIOSVersionStateInProgress
			biosVersion.Status.Conditions = []metav1.Condition{{
				Type:               constants.ConditionVersionUpgradeIssued,
				Status:             metav1.ConditionTrue,
				Reason:             constants.ReasonUpgradeIssued,
				Message:            "issued",
				LastTransitionTime: metav1.NewTime(at),
			}}
		})).Should(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(biosVersion), biosVersion)).To(Succeed())
	}

	It("fails the BIOSVersion once the upgrade exceeds the timeout, even though its server cannot be reached", func(ctx SpecContext) {
		r := &BIOSVersionReconciler{Client: k8sClient, Conditions: acc, UpgradeTimeoutExpiry: time.Minute}
		issued(ctx, time.Now().Add(-2*time.Minute))

		// the referenced server does not exist, so any attempt to reach the BMC would return an error
		requeue, err := r.transitionState(ctx, biosVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(requeue).To(BeFalse())

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(biosVersion), biosVersion)).To(Succeed())
		Expect(biosVersion.Status.State).To(Equal(systemv1alpha1.BIOSVersionStateFailed))
		Expect(apimeta.FindStatusCondition(biosVersion.Status.Conditions, constants.ConditionVersionUpgradeTimedOut)).To(
			HaveField("Reason", constants.ReasonVersionUpgradeTimedOut),
		)
	})

	It("keeps the BIOSVersion InProgress within the timeout", func(ctx SpecContext) {
		r := &BIOSVersionReconciler{Client: k8sClient, Conditions: acc, UpgradeTimeoutExpiry: time.Hour}
		issued(ctx, time.Now().Add(-time.Minute))

		timedOut, err := r.checkUpgradeTimeout(ctx, biosVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(timedOut).To(BeFalse())

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(biosVersion), biosVersion)).To(Succeed())
		Expect(biosVersion.Status.State).To(Equal(systemv1alpha1.BIOSVersionStateInProgress))
		Expect(apimeta.FindStatusCondition(biosVersion.Status.Conditions, constants.ConditionVersionUpgradeTimedOut)).To(BeNil())
	})

	It("does not time out when the timeout is disabled", func(ctx SpecContext) {
		r := &BIOSVersionReconciler{Client: k8sClient, Conditions: acc}
		issued(ctx, time.Now().Add(-24*time.Hour))

		timedOut, err := r.checkUpgradeTimeout(ctx, biosVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(timedOut).To(BeFalse())
	})

	DescribeTable("does not time out a finished BIOSVersion that still carries the old issued condition",
		func(ctx SpecContext, state systemv1alpha1.BIOSVersionState) {
			r := &BIOSVersionReconciler{Client: k8sClient, Conditions: acc, UpgradeTimeoutExpiry: time.Minute}
			issued(ctx, time.Now().Add(-24*time.Hour))
			Eventually(UpdateStatus(biosVersion, func() { biosVersion.Status.State = state })).Should(Succeed())

			timedOut, err := r.checkUpgradeTimeout(ctx, biosVersion)
			Expect(err).NotTo(HaveOccurred())
			Expect(timedOut).To(BeFalse())

			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(biosVersion), biosVersion)).To(Succeed())
			Expect(biosVersion.Status.State).To(Equal(state))
			Expect(apimeta.FindStatusCondition(biosVersion.Status.Conditions, constants.ConditionVersionUpgradeTimedOut)).To(BeNil())
		},
		Entry("Completed", systemv1alpha1.BIOSVersionStateCompleted),
		Entry("Failed", systemv1alpha1.BIOSVersionStateFailed),
	)

	It("does not time out a retried BIOSVersion whose conditions were cleared", func(ctx SpecContext) {
		r := &BIOSVersionReconciler{Client: k8sClient, Conditions: acc, UpgradeTimeoutExpiry: time.Minute}
		issued(ctx, time.Now().Add(-24*time.Hour))
		// a retry keeps only the retry marker, so the old issued condition is gone
		Eventually(UpdateStatus(biosVersion, func() {
			biosVersion.Status.Conditions = []metav1.Condition{{
				Type:               constants.ConditionRetryOfFailedResourceIssued,
				Status:             metav1.ConditionTrue,
				Reason:             constants.ReasonRetryOfFailedResourceIssued,
				Message:            "retry",
				LastTransitionTime: metav1.Now(),
			}}
		})).Should(Succeed())

		timedOut, err := r.checkUpgradeTimeout(ctx, biosVersion)
		Expect(err).NotTo(HaveOccurred())
		Expect(timedOut).To(BeFalse())
	})
})
