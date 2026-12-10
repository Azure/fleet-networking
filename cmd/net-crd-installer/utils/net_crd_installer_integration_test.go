/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package utils

import (
	"fmt"
	"time"

	"github.com/google/go-cmp/cmp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

const (
	crdName         = "testresources.test.kubernetes-fleet.io"
	originalCRDPath = "./original_crds/test.kubernetes-fleet.io_testresources.yaml"
	updatedCRDPath  = "./updated_crds/test.kubernetes-fleet.io_testresources.yaml"
	randomLabelKey  = "random-label.io"
)
const (
	eventuallyDuration = time.Minute * 1
	eventuallyInterval = time.Millisecond * 250
)

// TODO(Arvindthiru): compare the whole CRD spec object.

// This test verifies the behavior of the CRD installer when E2E mode is set to true.
// It ensures that the installer can create a CRD, update it with new fields, and handle ownership label correctly.
// The original CRD has 4 properties, and the updated CRD has a new property to simulate CRD upgrade.
var _ = Describe("Test CRD Installer, Create and Update CRD, E2E mode set to true", Ordered, func() {
	It("should create original CRD", func() {
		crd, err := getCRDFromPath(originalCRDPath, scheme)
		Expect(err).NotTo(HaveOccurred(), "should get CRD from path %s", originalCRDPath)
		Expect(InstallCRD(ctx, k8sClient, crd, true)).To(Succeed())
	})

	It("should verify original CRD installation", func() {
		ensureCRDExistsWithLabels(map[string]string{
			crdInstallerLabelKey: "true",
			// Azure managed label should not be set in E2E tests.
		})
		crd := &apiextensionsv1.CustomResourceDefinition{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, crd)).NotTo(HaveOccurred(), "CRD %s should be installed", crdName)
		spec := fetchSpecJSONSchemaProperties(crd)
		// Original CRD should have 4 properties defined in spec.
		Expect(len(spec.Properties)).Should(Equal(4), "CRD %s should have 4 properties defined in spec", crdName)
		Expect(spec.Properties["bar"].Type).Should(Equal("string"), "CRD %s should have 'bar' property of type string defined in properties", crdName)
		_, ok := spec.Properties["newField"]
		Expect(ok).To(BeFalse(), "CRD %s should not have 'newField' property defined in properties", crdName)
	})

	It("update the CRD to add a random label", func() {
		updateCRDLabels(crdName, map[string]string{randomLabelKey: "true"})
	})

	It("should update the CRD with new field in spec with crdinstaller label", func() {
		crd, err := getCRDFromPath(updatedCRDPath, scheme)
		Expect(err).NotTo(HaveOccurred(), "should get CRD from path %s", updatedCRDPath)
		Expect(InstallCRD(ctx, k8sClient, crd, true)).To(Succeed())
	})

	It("should verify updated CRD", func() {
		// ensure we don't overwrite the random label.
		ensureCRDExistsWithLabels(map[string]string{
			randomLabelKey:       "true",
			crdInstallerLabelKey: "true",
			// Azure managed label should not be set in E2E tests.
		})
		crd := &apiextensionsv1.CustomResourceDefinition{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, crd)).NotTo(HaveOccurred(), "CRD %s should be installed", crdName)
		spec := fetchSpecJSONSchemaProperties(crd)
		// Updated CRD should have 5 properties defined in spec.
		Expect(len(spec.Properties)).Should(Equal(5), "CRD %s should have 5 properties defined in spec", crdName)
		Expect(spec.Properties["bar"].Type).Should(Equal("string"), "CRD %s should have 'bar' property of type string defined in properties", crdName)
		_, ok := spec.Properties["newField"]
		Expect(ok).To(BeTrue(), "CRD %s should have 'newField' property defined in properties", crdName)
		Expect(spec.Properties["newField"].Type).Should(Equal("string"), "CRD %s should have 'newField' property of type string defined in properties", crdName)
	})

	It("should delete the CRD", func() {
		crd := &apiextensionsv1.CustomResourceDefinition{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, crd)).NotTo(HaveOccurred(), "CRD %s should exist before deletion", crdName)
		Expect(k8sClient.Delete(ctx, crd)).To(Succeed(), "CRD %s should be deleted successfully", crdName)

		Eventually(func() bool {
			return apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, crd))
		}, eventuallyDuration, eventuallyInterval).Should(BeTrue(), "CRD %s should be deleted", crdName)
	})
})

// This test verifies the behavior of the CRD installer when E2E mode is set to false.
// It ensures that the installer can create a CRD, update it with new fields, and handle ownership label correctly.
// The original CRD has 4 properties, and the updated CRD has a new property to simulate CRD upgrade.
var _ = Describe("Test CRD Installer, Create and Update CRD, E2E mode set to false", Ordered, func() {
	It("should create original CRD", func() {
		crd, err := getCRDFromPath(originalCRDPath, scheme)
		Expect(err).NotTo(HaveOccurred(), "should get CRD from path %s", originalCRDPath)
		Expect(InstallCRD(ctx, k8sClient, crd, false)).To(Succeed())
	})

	It("should verify original CRD installation", func() {
		ensureCRDExistsWithLabels(map[string]string{
			crdInstallerLabelKey: "true",
			azureManagedLabelKey: fleetLabelValue,
		})
		crd := &apiextensionsv1.CustomResourceDefinition{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, crd)).NotTo(HaveOccurred(), "CRD %s should be installed", crdName)
		spec := fetchSpecJSONSchemaProperties(crd)
		// Original CRD should have 4 properties defined in spec.
		Expect(len(spec.Properties)).Should(Equal(4), "CRD %s should have 4 properties defined in spec", crdName)
		Expect(spec.Properties["bar"].Type).Should(Equal("string"), "CRD %s should have 'bar' property of type string defined in properties", crdName)
		_, ok := spec.Properties["newField"]
		Expect(ok).To(BeFalse(), "CRD %s should not have 'newField' property defined in properties", crdName)
	})

	It("update the CRD to add a random label", func() {
		updateCRDLabels(crdName, map[string]string{randomLabelKey: "true"})
	})

	It("should update the CRD with new field in spec with crdinstaller label", func() {
		crd, err := getCRDFromPath(updatedCRDPath, scheme)
		Expect(err).NotTo(HaveOccurred(), "should get CRD from path %s", updatedCRDPath)
		Expect(InstallCRD(ctx, k8sClient, crd, false)).To(Succeed())
	})

	It("should verify updated CRD", func() {
		// ensure we don't overwrite the random label.
		ensureCRDExistsWithLabels(map[string]string{
			randomLabelKey:       "true",
			crdInstallerLabelKey: "true",
			azureManagedLabelKey: fleetLabelValue,
		})
		crd := &apiextensionsv1.CustomResourceDefinition{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, crd)).NotTo(HaveOccurred(), "CRD %s should be installed", crdName)
		spec := fetchSpecJSONSchemaProperties(crd)
		// Updated CRD should have 5 properties defined in spec.
		Expect(len(spec.Properties)).Should(Equal(5), "CRD %s should have 5 properties defined in spec", crdName)
		Expect(spec.Properties["bar"].Type).Should(Equal("string"), "CRD %s should have 'bar' property of type string defined in properties", crdName)
		_, ok := spec.Properties["newField"]
		Expect(ok).To(BeTrue(), "CRD %s should have 'newField' property defined in properties", crdName)
		Expect(spec.Properties["newField"].Type).Should(Equal("string"), "CRD %s should have 'newField' property of type string defined in properties", crdName)
	})

	It("should delete the CRD", func() {
		crd := &apiextensionsv1.CustomResourceDefinition{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, crd)).NotTo(HaveOccurred(), "CRD %s should exist before deletion", crdName)
		Expect(k8sClient.Delete(ctx, crd)).To(Succeed(), "CRD %s should be deleted successfully", crdName)

		Eventually(func() bool {
			return apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, crd))
		}, eventuallyDuration, eventuallyInterval).Should(BeTrue(), "CRD %s should be deleted", crdName)
	})
})

var _ = Describe("AFD GatewayClass installation", func() {
	classKey := types.NamespacedName{Name: "azure-fleet-afd"}

	It("fails when the GatewayClass CRD is missing", func() {
		err := InstallAFDGatewayClass(ctx, k8sClient)
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected missing CRD error, got %v", err)
		Expect(err).To(MatchError(ContainSubstring("gatewayclasses.gateway.networking.k8s.io")))
	})

	It("fails when the installed GatewayClass CRD does not serve v1", func() {
		createTestGatewayClassCRD("v1beta1")
		Expect(InstallAFDGatewayClass(ctx, k8sClient)).To(MatchError(ContainSubstring("does not serve v1")))
	})

	It("creates the default class after the CRD is ready and leaves it unchanged on retry", func() {
		createTestGatewayClassCRD("v1")
		Expect(InstallAFDGatewayClass(ctx, k8sClient)).To(Succeed())
		var created gatewayv1.GatewayClass
		Expect(k8sClient.Get(ctx, classKey, &created)).To(Succeed())
		Expect(created.Spec.ControllerName).To(Equal(gatewayv1.GatewayController("networking.fleet.azure.com/afd")))
		Expect(created.Spec.ParametersRef).To(BeNil())

		Expect(InstallAFDGatewayClass(ctx, k8sClient)).To(Succeed())
		var existing gatewayv1.GatewayClass
		Expect(k8sClient.Get(ctx, classKey, &existing)).To(Succeed())
		Expect(existing.ResourceVersion).To(Equal(created.ResourceVersion))
	})

	It("rejects a same-name class owned by another controller", func() {
		crd := createTestGatewayClassCRD("v1")
		Eventually(func() error {
			return k8sClient.Create(ctx, &gatewayv1.GatewayClass{
				ObjectMeta: metav1.ObjectMeta{Name: classKey.Name},
				Spec:       gatewayv1.GatewayClassSpec{ControllerName: "example.com/other"},
			})
		}, eventuallyDuration, eventuallyInterval).Should(Succeed(), "expected CRD %s to serve GatewayClasses", crd.Name)

		Expect(InstallAFDGatewayClass(ctx, k8sClient)).To(MatchError(ContainSubstring(`existing class has controllerName "example.com/other"`)))
		var existing gatewayv1.GatewayClass
		Expect(k8sClient.Get(ctx, classKey, &existing)).To(Succeed())
		Expect(existing.Spec.ControllerName).To(Equal(gatewayv1.GatewayController("example.com/other")))
	})
})

func createTestGatewayClassCRD(version string) *apiextensionsv1.CustomResourceDefinition {
	preserveUnknown := true
	crd := &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "gatewayclasses.gateway.networking.k8s.io",
			Annotations: map[string]string{apiextensionsv1.KubeAPIApprovedAnnotation: "unapproved, envtest fixture"},
		},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: gatewayv1.GroupName,
			Scope: apiextensionsv1.ClusterScoped,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: "gatewayclasses", Kind: "GatewayClass"},
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{
				Name: version, Served: true, Storage: true,
				Schema: &apiextensionsv1.CustomResourceValidation{
					OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{Type: "object", XPreserveUnknownFields: &preserveUnknown},
				},
			}},
		},
	}
	Expect(k8sClient.Create(ctx, crd)).To(Succeed())
	DeferCleanup(func() {
		Expect(k8sClient.Delete(ctx, crd)).To(Succeed())
		Eventually(func() bool {
			var existing apiextensionsv1.CustomResourceDefinition
			return apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Name: crd.Name}, &existing))
		}, eventuallyDuration, eventuallyInterval).Should(BeTrue(), "CRD %s should be deleted", crd.Name)
	})
	return crd
}

func updateCRDLabels(crdName string, labels map[string]string) {
	Eventually(func() error {
		var crd apiextensionsv1.CustomResourceDefinition
		if err := k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, &crd); err != nil {
			return err
		}
		crd.Labels = labels
		return k8sClient.Update(ctx, &crd)
	}, eventuallyDuration, eventuallyInterval).ShouldNot(HaveOccurred(), "CRD %s label should be updated successfully", crdName)
}

func fetchSpecJSONSchemaProperties(crd *apiextensionsv1.CustomResourceDefinition) apiextensionsv1.JSONSchemaProps {
	Expect(len(crd.Spec.Versions)).Should(Equal(1), "CRD %s should have exactly one version", crdName)
	v1alpha1Version := crd.Spec.Versions[0]
	Expect(v1alpha1Version.Name).Should(Equal("v1alpha1"), "CRD %s should have version v1alpha1", crdName)
	Expect(v1alpha1Version.Schema).ShouldNot(BeNil(), "CRD %s should have a schema defined", crdName)
	Expect(v1alpha1Version.Schema.OpenAPIV3Schema).ShouldNot(BeNil(), "CRD %s should have OpenAPIV3Schema defined", crdName)
	Expect(v1alpha1Version.Schema.OpenAPIV3Schema.Properties["spec"]).ShouldNot(BeNil(), "CRD %s should have spec defined in Properties", crdName)
	return v1alpha1Version.Schema.OpenAPIV3Schema.Properties["spec"]
}

func ensureCRDExistsWithLabels(wantLabels map[string]string) {
	Eventually(func() error {
		crd := &apiextensionsv1.CustomResourceDefinition{}
		err := k8sClient.Get(ctx, types.NamespacedName{Name: crdName}, crd)
		if err != nil {
			return err
		}
		if diff := cmp.Diff(wantLabels, crd.GetLabels()); diff != "" {
			return fmt.Errorf("crd labels mismatch (-want, +got) :\n%s", diff)
		}
		return nil
	}, eventuallyDuration, eventuallyInterval).ShouldNot(HaveOccurred(), "CRD %s should exist with labels %v", crdName)
}
