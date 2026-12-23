/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package endpointsliceexport

import (
	"bytes"
	"io"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/common/metrics"
)

var _ = Describe("EndpointSliceImport admission", func() {
	It("reserves creation and source annotations for the chart's hub identity", func() {
		helm, err := exec.LookPath("helm")
		if err != nil {
			Skip("Helm is required to exercise the rendered admission policy")
		}
		chart := filepath.Join("..", "..", "..", "..", "charts", "hub-net-controller-manager")
		manifest, err := exec.Command(helm, "template", "admission-test", chart,
			"--kube-version", "1.35.0",
			"--set", "fleetSystemNamespace=custom-system,fullnameOverride=custom-hub",
			"--show-only", "templates/endpointsliceimport-admission.yaml").Output()
		Expect(err).NotTo(HaveOccurred())
		decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifest), 4096)
		policy := &admissionv1.ValidatingAdmissionPolicy{}
		binding := &admissionv1.ValidatingAdmissionPolicyBinding{}
		for _, obj := range []client.Object{policy, binding} {
			Expect(decoder.Decode(obj)).To(Succeed())
		}
		Expect(decoder.Decode(&struct{}{})).To(MatchError(io.EOF))

		newWriter := func(username string) client.Client {
			cfg := rest.CopyConfig(hubTestEnv.Config)
			// Give each test identity RBAC access so a denial proves admission ran.
			cfg.Impersonate = rest.ImpersonationConfig{UserName: username, Groups: []string{"system:masters"}}
			c, err := client.New(cfg, client.Options{Scheme: hubClient.Scheme()})
			Expect(err).NotTo(HaveOccurred())
			return c
		}
		hub := newWriter("system:serviceaccount:custom-system:custom-hub-sa")
		member := newWriter("system:serviceaccount:custom-system:member-agent")
		clusterController := newWriter("system:kube-controller-manager")
		namespaceController := newWriter("system:serviceaccount:kube-system:namespace-controller")
		source := ipv4EndpointSliceExport()
		source.Namespace = hubNSForMemberC
		source.UID = "source-uid"
		newImport := func() *fleetnetv1alpha1.EndpointSliceImport {
			obj := legacyEndpointSliceImport(hubNSForMemberB, source.Spec)
			obj.Name = ""
			obj.GenerateName = "admission-test-"
			obj.UID = ""
			return obj
		}

		Expect(hubClient.Create(ctx, policy)).To(Succeed())
		DeferCleanup(func() { Expect(hubClient.Delete(ctx, policy)).To(Succeed()) })
		Expect(hubClient.Create(ctx, binding)).To(Succeed())
		DeferCleanup(func() {
			Expect(hubClient.Delete(ctx, binding)).To(Succeed())
			Eventually(func() error {
				return member.Create(ctx, newImport(), client.DryRunAll)
			}, eventuallyTimeout, eventuallyInterval).Should(Succeed())
		})

		const denial = "Only the hub networking controller may"
		Eventually(func() error {
			return member.Create(ctx, newImport(), client.DryRunAll)
		}, eventuallyTimeout, eventuallyInterval).Should(MatchError(ContainSubstring(denial)))

		obj := newImport()
		Expect(hub.Create(ctx, obj)).To(Succeed())
		DeferCleanup(func() { Expect(hub.Delete(ctx, obj)).To(Succeed()) })
		forged := obj.DeepCopy()
		setEndpointSliceImportSource(forged, source)
		Expect(member.Update(ctx, forged)).To(MatchError(ContainSubstring(denial)))
		setEndpointSliceImportSource(obj, source)
		Expect(hub.Update(ctx, obj)).To(Succeed())

		forgedSpec := obj.DeepCopy()
		forgedSpec.Spec.Endpoints[0].Addresses[0] = "192.0.2.1"
		Expect(member.Update(ctx, forgedSpec)).To(MatchError(ContainSubstring(denial)))
		Expect(hub.Update(ctx, forgedSpec)).To(Succeed())
		forgedControllerSpec := forgedSpec.DeepCopy()
		forgedControllerSpec.Spec.Endpoints[0].Addresses[0] = "192.0.2.2"
		Expect(namespaceController.Update(ctx, forgedControllerSpec)).To(MatchError(ContainSubstring(denial)))
		obj = forgedSpec
		Expect(member.Delete(ctx, obj.DeepCopy(), client.DryRunAll)).To(MatchError(ContainSubstring(denial)))
		Expect(clusterController.Delete(ctx, obj.DeepCopy(), client.DryRunAll)).To(MatchError(ContainSubstring(denial)))
		Expect(hub.Delete(ctx, obj.DeepCopy(), client.DryRunAll)).To(Succeed())
		Expect(namespaceController.Delete(ctx, obj.DeepCopy(), client.DryRunAll)).To(Succeed())

		patch := client.RawPatch(types.MergePatchType,
			[]byte(`{"metadata":{"annotations":{"`+endpointSliceImportSourceUIDAnnotation+`":"changed"}}}`))
		Expect(member.Patch(ctx, obj.DeepCopy(), patch)).To(MatchError(ContainSubstring(denial)))
		removed := obj.DeepCopy()
		removed.Annotations = nil
		Expect(member.Update(ctx, removed)).To(MatchError(ContainSubstring(denial)))

		obj.Finalizers = []string{"networking.fleet.azure.com/endpointsliceimport-cleanup"}
		obj.Annotations[metrics.MetricsAnnotationLastObservedGeneration] = "1"
		Expect(member.Update(ctx, obj)).To(Succeed())
		forgedOwnerReferences := obj.DeepCopy()
		forgedOwnerReferences.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: "v1",
			Kind:       "ConfigMap",
			Name:       "unrelated",
			UID:        types.UID("unrelated"),
		}}
		Expect(member.Update(ctx, forgedOwnerReferences)).To(MatchError(ContainSubstring(denial)))
		obj.Finalizers = nil
		Expect(member.Update(ctx, obj)).To(Succeed())
	})
})
