// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package baseboard

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "sigs.k8s.io/controller-runtime/pkg/envtest/komega"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	metalv1alpha1 "github.com/ironcore-dev/metal-operator/api/v1alpha1"
	bmcutils "github.com/ironcore-dev/metal-operator/pkg/bmcutils"
)

var _ = Describe("BMCDNSRecord Controller", func() {
	ns := SetupTest(nil)

	var (
		bmcObj    *metalv1alpha1.BMC
		bmcSecret *metalv1alpha1.BMCSecret
		server    *metalv1alpha1.Server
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

		hostname := "node001r-bb001.region.example.com"
		By("Creating a BMC resource with a Hostname")
		bmcObj = &metalv1alpha1.BMC{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: "test-bmc-",
				Labels:       map[string]string{"rack": "bb001"},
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
				Hostname: &hostname,
			},
		}
		Expect(k8sClient.Create(ctx, bmcObj)).To(Succeed())

		By("Waiting for the Server resource to be created by the simulated BMC controller")
		server = &metalv1alpha1.Server{
			ObjectMeta: metav1.ObjectMeta{
				Name: bmcutils.GetServerNameFromBMCandIndex(0, bmcObj),
			},
		}
		Eventually(Get(server)).Should(Succeed())
	})

	AfterEach(func(ctx SpecContext) {
		Expect(k8sClient.Delete(ctx, bmcObj)).To(Succeed())
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, server))).To(Succeed())
		Expect(k8sClient.Delete(ctx, bmcSecret)).To(Succeed())
		EnsureCleanState()
	})

	It("should create a DNS record ConfigMap for a BMC with a Hostname", func(ctx SpecContext) {
		By("Waiting for the DNS record ConfigMap to be created")
		dnsRecord := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      bmcObj.Name,
				Namespace: ns.Name,
			},
		}
		Eventually(Object(dnsRecord)).Should(SatisfyAll(
			HaveField("OwnerReferences", ContainElement(
				SatisfyAll(
					HaveField("Kind", "BMC"),
					HaveField("Name", bmcObj.Name),
					HaveField("Controller", HaveValue(BeTrue())),
				),
			)),
			HaveField("Data", HaveKeyWithValue("hostname", "node001r-bb001.region.example.com")),
			HaveField("Data", HaveKeyWithValue("ip", MockServerIP)),
			HaveField("Data", HaveKeyWithValue("recordType", "A")),
			HaveField("Data", HaveKeyWithValue("ttl", "300")),
		))
	})

	It("should clean up the DNS record ConfigMap when the BMC is deleted", func(ctx SpecContext) {
		By("Waiting for the DNS record to be created first")
		dnsRecord := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      bmcObj.Name,
				Namespace: ns.Name,
			},
		}
		Eventually(Get(dnsRecord)).Should(Succeed())

		By("Deleting the BMC resource")
		Expect(k8sClient.Delete(ctx, bmcObj)).To(Succeed())

		By("Ensuring the DNS record is garbage-collected via the owner reference")
		Eventually(Get(dnsRecord)).Should(MatchError(ContainSubstring("not found")))
	})
})
