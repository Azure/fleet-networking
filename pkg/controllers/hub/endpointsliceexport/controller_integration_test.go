/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package endpointsliceexport

import (
	"encoding/json"
	"time"

	"github.com/google/go-cmp/cmp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
)

const (
	eventuallyTimeout    = time.Second * 10
	eventuallyInterval   = time.Millisecond * 250
	consistentlyDuration = time.Millisecond * 1000
	consistentlyInterval = time.Millisecond * 150
)

var (
	svcImportKey            = types.NamespacedName{Namespace: memberUserNS, Name: svcName}
	endpointSliceImportBKey = types.NamespacedName{Namespace: hubNSForMemberB, Name: endpointSliceExportName}
	endpointSliceImportCKey = types.NamespacedName{Namespace: hubNSForMemberC, Name: endpointSliceExportName}
)

// fulfilledSvcInUseByAnnotation returns a fulfilled ServiceInUseBy for annotation use.
func fulfilledSvcInUseByAnnotation() fleetnetv1alpha1.ServiceInUseBy {
	return fleetnetv1alpha1.ServiceInUseBy{
		MemberClusters: map[fleetnetv1alpha1.ClusterNamespace]fleetnetv1alpha1.ClusterID{
			hubNSForMemberB: clusterIDForMemberB,
			hubNSForMemberC: clusterIDForMemberC,
		},
	}
}

// unfulfilledAndRequestedServiceImport returns an empty ServiceImport annotated with ServiceInUseBy data.
func unfulfilledAndRequestedServiceImport() *fleetnetv1alpha1.ServiceImport {
	data, err := json.Marshal(fulfilledSvcInUseByAnnotation())
	if err != nil {
		panic("failed to marshal service in use annotation")
	}

	return &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: memberUserNS,
			Name:      svcName,
			Annotations: map[string]string{
				objectmeta.ServiceImportAnnotationServiceInUseBy: string(data),
			},
		},
	}
}

// fulfillSvcImport fulfills a ServiceImport by updating its status.
func fulfillSvcImport(svcImport *fleetnetv1alpha1.ServiceImport) {
	svcImport.Status = fleetnetv1alpha1.ServiceImportStatus{
		Type: fleetnetv1alpha1.ClusterSetIP,
		Ports: []fleetnetv1alpha1.ServicePort{
			{
				Name:        httpPortName,
				Protocol:    httpPortProtocol,
				AppProtocol: &httpPortAppProtocol,
				Port:        httpPort,
			},
			{
				Name:        tcpPortName,
				Protocol:    tcpPortProtocol,
				AppProtocol: &tcpPortAppProtocol,
				Port:        tcpPort,
			},
		},
		Clusters: []fleetnetv1alpha1.ClusterStatus{
			{
				Cluster: clusterIDForMemberA,
			},
			{
				Cluster: clusterIDForMemberB,
			},
			{
				Cluster: clusterIDForMemberC,
			},
		},
	}
}

var _ = Describe("endpointsliceexport controller", func() {
	Context("deleted endpointsliceexport", func() {
		var (
			endpointSliceExport  *fleetnetv1alpha1.EndpointSliceExport
			svcImport            *fleetnetv1alpha1.ServiceImport
			endpointSliceImportB *fleetnetv1alpha1.EndpointSliceImport
			endpointSliceImportC *fleetnetv1alpha1.EndpointSliceImport
		)

		BeforeEach(func() {
			endpointSliceExport = ipv4EndpointSliceExport()
			// Create the EndpointSliceExport first (before its ServiceImport exists, so that it is not distributed
			// yet) so that the EndpointSliceImports can record it, by UID, as their source.
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())

			endpointSliceImportB = ownedEndpointSliceImport(hubNSForMemberB, endpointSliceExport)
			endpointSliceImportB.UID = ""
			Expect(hubClient.Create(ctx, endpointSliceImportB)).Should(Succeed())

			endpointSliceImportC = ownedEndpointSliceImport(hubNSForMemberC, endpointSliceExport)
			endpointSliceImportC.UID = ""
			Expect(hubClient.Create(ctx, endpointSliceImportC)).Should(Succeed())

			svcImport = unfulfilledAndRequestedServiceImport()
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())

			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			// Confirm that ServiceImport is deleted; this helps make the test less flaky.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should withdraw all endpointsliceimports", func() {
			// Check if all EndpointSliceImports has been withdrawn.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, endpointSliceImportBKey, endpointSliceImportB)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
			Eventually(func() error {
				return hubAPIReader.Get(ctx, endpointSliceImportCKey, endpointSliceImportC)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))

			// Check if the cleanup finalizer has been removed.
			// A cached NotFound can precede observation of the create and delete.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})
	})

	Context("new endpointsliceexport (no service import)", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport

		BeforeEach(func() {
			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Finalizers = []string{}
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			// Wait until all EndpointSliceExport related resources are cleaned up; this helps make the test less flaky.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}

				if err := hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport); !errors.IsNotFound(err) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())
		})

		It("should not distribute endpointslice to member clusters", func() {
			// Check if no EndpointSlice has been distributed.
			Consistently(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}
				return true
			}, consistentlyDuration, consistentlyInterval).Should(BeTrue())

			// Check if the cleanup finalizer has been added.
			Eventually(func() bool {
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				return cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer})
			})
		})
	})

	Context("new endpointsliceexport (owner service is not imported)", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var svcImport *fleetnetv1alpha1.ServiceImport

		BeforeEach(func() {
			svcImport = unfulfilledAndRequestedServiceImport()
			svcImport.Annotations = map[string]string{}
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())

			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Finalizers = []string{}
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			// Wait until all EndpointSliceExport related resources are cleaned up; this helps make the test less flaky.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}

				if err := hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport); !errors.IsNotFound(err) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			// Confirm that ServiceImport is deleted; this helps make the test less flaky.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should not distribute endpointslice to member clusters", func() {
			// Check if no EndpointSlice has been distributed.
			Consistently(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}
				return true
			}, consistentlyDuration, consistentlyInterval).Should(BeTrue())

			// Check if the cleanup finalizer has been added.
			Eventually(func() bool {
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				return cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer})
			})
		})
	})

	Context("new endpointsliceexport (empty serviceimport)", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var svcImport *fleetnetv1alpha1.ServiceImport

		BeforeEach(func() {
			svcImport = unfulfilledAndRequestedServiceImport()
			svcImport.Annotations = map[string]string{}
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())

			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Finalizers = []string{}
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			// Wait until all EndpointSliceExport resources are cleaned up; this helps make the test less flaky.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}

				if err := hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport); !errors.IsNotFound(err) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			// Confirm that ServiceImport is deleted; this helps make the test less flaky.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should not distribute endpointslice to member clusters", func() {
			// Check if no EndpointSlice has been distributed.
			Consistently(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}
				return true
			}, consistentlyDuration, consistentlyInterval).Should(BeTrue())

			// Check if the cleanup finalizer has been added.
			Eventually(func() bool {
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				return cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer})
			})
		})
	})

	Context("new endpointsliceexport (bad service in use annotation)", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var svcImport *fleetnetv1alpha1.ServiceImport

		BeforeEach(func() {
			svcImport = unfulfilledAndRequestedServiceImport()
			svcImport.Annotations = map[string]string{
				objectmeta.ServiceImportAnnotationServiceInUseBy: "xyz",
			}
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())

			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Finalizers = []string{}
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			// Wait until all EndpointSliceExport resources are cleaned up; this helps make the test less flaky.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}

				if err := hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport); !errors.IsNotFound(err) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			// Confirm that ServiceImport is deleted; this helps make the test less flaky.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should not distribute endpointslice to member clusters", func() {
			// Check if no EndpointSlice has been distributed.
			Consistently(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}
				return true
			}, consistentlyDuration, consistentlyInterval).Should(BeTrue())

			// Check if the cleanup finalizer has been added.
			Eventually(func() bool {
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				return cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer})
			})
		})
	})

	Context("no service in use by annotation", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var svcImport *fleetnetv1alpha1.ServiceImport

		BeforeEach(func() {
			svcImport = unfulfilledAndRequestedServiceImport()
			svcImport.Annotations = map[string]string{}
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())

			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Finalizers = []string{}
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			// Wait until all EndpointSliceExport related resources are cleaned up; this helps make the test less flaky.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}

				if err := hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport); !errors.IsNotFound(err) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			// Confirm that ServiceImport is deleted; this helps make the test less flaky.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should not distribute endpointslice to member clusters", func() {
			// Check if no EndpointSlice has been distributed.
			Consistently(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}
				return true
			}, consistentlyDuration, consistentlyInterval).Should(BeTrue())

			// Check if the cleanup finalizer has been added.
			Eventually(func() bool {
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				return cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer})
			})
		})
	})

	Context("endpointsliceexport outside member reserved namespaces", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var svcImport *fleetnetv1alpha1.ServiceImport
		nonReservedEndpointSliceExportKey := types.NamespacedName{Namespace: memberUserNS, Name: endpointSliceExportName}

		BeforeEach(func() {
			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Namespace = memberUserNS
			endpointSliceExport.Finalizers = []string{}
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())

			// Create the ServiceImport after the EndpointSliceExport so that ServiceImport events also attempt
			// to enqueue the EndpointSliceExport.
			svcImport = unfulfilledAndRequestedServiceImport()
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			Eventually(func() error {
				return hubAPIReader.Get(ctx, nonReservedEndpointSliceExportKey, endpointSliceExport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))

			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			// Confirm that ServiceImport is deleted; this helps make the test less flaky.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should not reconcile the endpointsliceexport", func() {
			Consistently(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}
				if len(endpointSliceImportList.Items) != 0 {
					return false
				}

				endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
				if err := hubAPIReader.Get(ctx, nonReservedEndpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}
				return len(endpointSliceExport.Finalizers) == 0
			}, consistentlyDuration, consistentlyInterval).Should(BeTrue())
		})
	})

	Context("new endpointsliceexport", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var svcImport *fleetnetv1alpha1.ServiceImport

		BeforeEach(func() {
			svcImport = unfulfilledAndRequestedServiceImport()
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())

			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Finalizers = []string{}
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			// Wait until all EndpointSliceExport resources are cleaned up; this helps make the test less flaky.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}

				if err := hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport); !errors.IsNotFound(err) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			// Confirm that ServiceImport is deleted; this helps make the test less flaky.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should distribute endpointslice to member clusters", func() {
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())

			// Check if the EndpointSlice has been distributed.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 2 {
					return false
				}

				var endpointSliceImportB *fleetnetv1alpha1.EndpointSliceImport
				var endpointSliceImportC *fleetnetv1alpha1.EndpointSliceImport

				for idx := range endpointSliceImportList.Items {
					endpointSliceImport := endpointSliceImportList.Items[idx]
					switch endpointSliceImport.Namespace {
					case hubNSForMemberB:
						endpointSliceImportB = &endpointSliceImport
					case hubNSForMemberC:
						endpointSliceImportC = &endpointSliceImport
					}
				}

				if endpointSliceImportB == nil || !cmp.Equal(endpointSliceImportB.Spec, endpointSliceExport.Spec) {
					return false
				}
				if endpointSliceImportC == nil || !cmp.Equal(endpointSliceImportC.Spec, endpointSliceExport.Spec) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			// Check if the cleanup finalizer has been added.
			Eventually(func() bool {
				endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				if !cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer}) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())
		})

		It("should adopt a requested legacy import in place when its export name is unique", func() {
			legacyImport := legacyEndpointSliceImport(hubNSForMemberB, endpointSliceExport.Spec)
			legacyImport.UID = ""
			legacyImport.Spec.Endpoints[0].Addresses = []string{altIPAddr}
			Expect(hubClient.Create(ctx, legacyImport)).Should(Succeed())
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())

			Eventually(func(g Gomega) {
				got := &fleetnetv1alpha1.EndpointSliceImport{}
				g.Expect(hubAPIReader.Get(ctx, endpointSliceImportBKey, got)).To(Succeed())
				g.Expect(got.UID).To(Equal(legacyImport.UID))
				g.Expect(matchEndpointSliceImportSource(got, endpointSliceExport)).To(Equal(sourceExact))
				g.Expect(cmp.Diff(endpointSliceExport.Spec, got.Spec)).To(BeEmpty())
			}, eventuallyTimeout, eventuallyInterval).Should(Succeed())
		})
	})

	Context("colliding endpointsliceexport from another member cluster", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var collidingEndpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var svcImport *fleetnetv1alpha1.ServiceImport
		collidingEndpointSliceExportKey := types.NamespacedName{Namespace: hubNSForMemberAtk, Name: endpointSliceExportName}

		// importsDistributedFrom returns true if the EndpointSliceImports in member clusters B and C are both
		// distributed from the given EndpointSliceExport.
		importsDistributedFrom := func(endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) bool {
			for _, key := range []types.NamespacedName{endpointSliceImportBKey, endpointSliceImportCKey} {
				endpointSliceImport := &fleetnetv1alpha1.EndpointSliceImport{}
				if err := hubAPIReader.Get(ctx, key, endpointSliceImport); err != nil {
					return false
				}
				if matchEndpointSliceImportSource(endpointSliceImport, endpointSliceExport) != sourceExact ||
					!cmp.Equal(endpointSliceImport.Spec, endpointSliceExport.Spec) {
					return false
				}
			}
			return true
		}

		BeforeEach(func() {
			svcImport = unfulfilledAndRequestedServiceImport()
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())

			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Finalizers = []string{}
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())
			Eventually(func() bool {
				return importsDistributedFrom(endpointSliceExport)
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			collidingEndpointSliceExport = ipv4EndpointSliceExport()
			collidingEndpointSliceExport.Namespace = hubNSForMemberAtk
			collidingEndpointSliceExport.Finalizers = []string{}
			collidingEndpointSliceExport.Spec.Endpoints = []fleetnetv1alpha1.Endpoint{{Addresses: []string{"6.6.6.6"}}}
			Expect(hubClient.Create(ctx, collidingEndpointSliceExport)).Should(Succeed())
		})

		AfterEach(func() {
			// The spec deletes the colliding export itself; also delete it here in case the spec failed earlier.
			Expect(client.IgnoreNotFound(hubClient.Delete(ctx, &fleetnetv1alpha1.EndpointSliceExport{
				ObjectMeta: metav1.ObjectMeta{Namespace: collidingEndpointSliceExportKey.Namespace, Name: collidingEndpointSliceExportKey.Name},
			}))).Should(Succeed())
			Eventually(func() error {
				return hubAPIReader.Get(ctx, collidingEndpointSliceExportKey, &fleetnetv1alpha1.EndpointSliceExport{})
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))

			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil || len(endpointSliceImportList.Items) != 0 {
					return false
				}
				return errors.IsNotFound(hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport))
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should neither overwrite nor withdraw endpointsliceimports distributed from another export", func() {
			// The colliding EndpointSliceExport is processed (cleanup finalizer added) ...
			Eventually(func() bool {
				if err := hubAPIReader.Get(ctx, collidingEndpointSliceExportKey, collidingEndpointSliceExport); err != nil {
					return false
				}
				return cmp.Equal(collidingEndpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer})
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())
			// ... but does not take over the existing EndpointSliceImports.
			Consistently(func() bool {
				return importsDistributedFrom(endpointSliceExport)
			}, consistentlyDuration, consistentlyInterval).Should(BeTrue())

			// Deleting the colliding EndpointSliceExport does not withdraw the existing EndpointSliceImports.
			Expect(hubClient.Delete(ctx, collidingEndpointSliceExport)).Should(Succeed())
			Eventually(func() error {
				return hubAPIReader.Get(ctx, collidingEndpointSliceExportKey, collidingEndpointSliceExport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
			Consistently(func() bool {
				return importsDistributedFrom(endpointSliceExport)
			}, consistentlyDuration, consistentlyInterval).Should(BeTrue())
		})
	})

	Context("updated endpointsliceexport", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var svcImport *fleetnetv1alpha1.ServiceImport

		newIPAddr := "3.4.5.6"
		newResourceVersion := "1"
		newGeneration := 2

		BeforeEach(func() {
			svcImport = unfulfilledAndRequestedServiceImport()
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())

			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Finalizers = []string{}
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			// Wait until all EndpointSliceExport related resources are cleaned up; this helps make the test less flaky.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}

				if err := hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport); !errors.IsNotFound(err) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			// Confirm that ServiceImport is deleted; this helps make the test less flaky.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should update distributed endpointslices", func() {
			// Check if the EndpointSlice has been distributed.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 2 {
					return false
				}

				var endpointSliceImportB *fleetnetv1alpha1.EndpointSliceImport
				var endpointSliceImportC *fleetnetv1alpha1.EndpointSliceImport

				for idx := range endpointSliceImportList.Items {
					endpointSliceImport := endpointSliceImportList.Items[idx]
					switch endpointSliceImport.Namespace {
					case hubNSForMemberB:
						endpointSliceImportB = &endpointSliceImport
					case hubNSForMemberC:
						endpointSliceImportC = &endpointSliceImport
					}
				}

				if endpointSliceImportB == nil || !cmp.Equal(endpointSliceImportB.Spec, endpointSliceExport.Spec) {
					return false
				}
				if endpointSliceImportC == nil || !cmp.Equal(endpointSliceImportC.Spec, endpointSliceExport.Spec) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			Eventually(func() bool {
				endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				if !cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer}) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			// Update the exported EndpointSlice.
			Expect(hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport)).Should(Succeed())
			endpointSliceExport.Spec.Endpoints[0].Addresses = []string{newIPAddr}
			endpointSliceExport.Spec.EndpointSliceReference.ResourceVersion = newResourceVersion
			endpointSliceExport.Spec.EndpointSliceReference.Generation = int64(newGeneration)
			Expect(hubClient.Update(ctx, endpointSliceExport)).Should(Succeed())

			// Check if the update has been applied to EndpointSlice copies distributed to member clusters.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 2 {
					return false
				}

				var endpointSliceImportB *fleetnetv1alpha1.EndpointSliceImport
				var endpointSliceImportC *fleetnetv1alpha1.EndpointSliceImport

				for idx := range endpointSliceImportList.Items {
					endpointSliceImport := endpointSliceImportList.Items[idx]
					switch endpointSliceImport.Namespace {
					case hubNSForMemberB:
						endpointSliceImportB = &endpointSliceImport
					case hubNSForMemberC:
						endpointSliceImportC = &endpointSliceImport
					}
				}

				if endpointSliceImportB == nil || !cmp.Equal(endpointSliceImportB.Spec, endpointSliceExport.Spec) {
					return false
				}
				if endpointSliceImportC == nil || !cmp.Equal(endpointSliceImportC.Spec, endpointSliceExport.Spec) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())
		})
	})

	Context("service in use by info changed", func() {
		var endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
		var svcImport *fleetnetv1alpha1.ServiceImport

		BeforeEach(func() {
			svcImport = unfulfilledAndRequestedServiceImport()
			Expect(hubClient.Create(ctx, svcImport)).Should(Succeed())
			fulfillSvcImport(svcImport)
			Expect(hubClient.Status().Update(ctx, svcImport)).Should(Succeed())

			endpointSliceExport = ipv4EndpointSliceExport()
			endpointSliceExport.Finalizers = []string{}
			Expect(hubClient.Create(ctx, endpointSliceExport)).Should(Succeed())
		})

		AfterEach(func() {
			Expect(hubClient.Delete(ctx, endpointSliceExport)).Should(Succeed())
			// Wait until all EndpointSliceExport related resources are cleaned up; this helps make the test less flaky.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 0 {
					return false
				}

				if err := hubAPIReader.Get(ctx, endpointSliceExportKey, endpointSliceExport); !errors.IsNotFound(err) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			Expect(hubClient.Delete(ctx, svcImport)).Should(Succeed())
			// Confirm that ServiceImport is deleted; this helps make the test less flaky.
			Eventually(func() error {
				return hubAPIReader.Get(ctx, svcImportKey, svcImport)
			}, eventuallyTimeout, eventuallyInterval).Should(MatchError(errors.IsNotFound, "NotFound"))
		})

		It("should re-distribute endpointslice copies (unimports + new imports)", func() {
			// Check if the EndpointSlice has been distributed.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 2 {
					return false
				}

				var endpointSliceImportB *fleetnetv1alpha1.EndpointSliceImport
				var endpointSliceImportC *fleetnetv1alpha1.EndpointSliceImport

				for idx := range endpointSliceImportList.Items {
					endpointSliceImport := endpointSliceImportList.Items[idx]
					switch endpointSliceImport.Namespace {
					case hubNSForMemberB:
						endpointSliceImportB = &endpointSliceImport
					case hubNSForMemberC:
						endpointSliceImportC = &endpointSliceImport
					}
				}

				if endpointSliceImportB == nil || !cmp.Equal(endpointSliceImportB.Spec, endpointSliceExport.Spec) {
					return false
				}
				if endpointSliceImportC == nil || !cmp.Equal(endpointSliceImportC.Spec, endpointSliceExport.Spec) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			// Check if the cleanup finalizer has been added.
			Eventually(func() bool {
				endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				if !cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer}) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			// Update ServiceInUseBy data.
			updatedSvcInUseBy := fleetnetv1alpha1.ServiceInUseBy{
				MemberClusters: map[fleetnetv1alpha1.ClusterNamespace]fleetnetv1alpha1.ClusterID{
					hubNSForMemberA: clusterIDForMemberA,
					hubNSForMemberC: clusterIDForMemberC,
				},
			}
			updatedSvcInUseByData, err := json.Marshal(updatedSvcInUseBy)
			Expect(updatedSvcInUseByData).ToNot(BeNil())
			Expect(err).To(BeNil())

			Expect(hubClient.Get(ctx, svcImportKey, svcImport)).Should(Succeed())
			svcImport.Annotations[objectmeta.ServiceImportAnnotationServiceInUseBy] = string(updatedSvcInUseByData)
			Expect(hubClient.Update(ctx, svcImport)).Should(Succeed())

			// Check if the EndpointSlice has been re-distributed.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 2 {
					return false
				}

				var endpointSliceImportA *fleetnetv1alpha1.EndpointSliceImport
				var endpointSliceImportC *fleetnetv1alpha1.EndpointSliceImport

				for idx := range endpointSliceImportList.Items {
					endpointSliceImport := endpointSliceImportList.Items[idx]
					switch endpointSliceImport.Namespace {
					case hubNSForMemberA:
						endpointSliceImportA = &endpointSliceImport
					case hubNSForMemberC:
						endpointSliceImportC = &endpointSliceImport
					}
				}

				if endpointSliceImportA == nil || !cmp.Equal(endpointSliceImportA.Spec, endpointSliceExport.Spec) {
					return false
				}
				if endpointSliceImportC == nil || !cmp.Equal(endpointSliceImportC.Spec, endpointSliceExport.Spec) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())
		})

		It("should re-distribute endpointslice copies (unimports)", func() {
			// Check if the EndpointSlice has been distributed.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 2 {
					return false
				}

				var endpointSliceImportB *fleetnetv1alpha1.EndpointSliceImport
				var endpointSliceImportC *fleetnetv1alpha1.EndpointSliceImport

				for idx := range endpointSliceImportList.Items {
					endpointSliceImport := endpointSliceImportList.Items[idx]
					switch endpointSliceImport.Namespace {
					case hubNSForMemberB:
						endpointSliceImportB = &endpointSliceImport
					case hubNSForMemberC:
						endpointSliceImportC = &endpointSliceImport
					}
				}

				if endpointSliceImportB == nil || !cmp.Equal(endpointSliceImportB.Spec, endpointSliceExport.Spec) {
					return false
				}
				if endpointSliceImportC == nil || !cmp.Equal(endpointSliceImportC.Spec, endpointSliceExport.Spec) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			// Check if the cleanup finalizer has been added.
			Eventually(func() bool {
				endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				if !cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer}) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			// Update ServiceInUseBy data.
			updatedSvcInUseBy := fleetnetv1alpha1.ServiceInUseBy{
				MemberClusters: map[fleetnetv1alpha1.ClusterNamespace]fleetnetv1alpha1.ClusterID{},
			}
			updatedSvcInUseByData, err := json.Marshal(updatedSvcInUseBy)
			Expect(updatedSvcInUseByData).ToNot(BeNil())
			Expect(err).To(BeNil())

			Expect(hubClient.Get(ctx, svcImportKey, svcImport)).Should(Succeed())
			svcImport.Annotations[objectmeta.ServiceImportAnnotationServiceInUseBy] = string(updatedSvcInUseByData)
			Expect(hubClient.Update(ctx, svcImport)).Should(Succeed())

			// Check if the EndpointSlice has been re-distributed.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				return len(endpointSliceImportList.Items) == 0
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())
		})

		It("should re-distribute endpointslice copies (new imports)", func() {
			// Check if the EndpointSlice has been distributed.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 2 {
					return false
				}

				var endpointSliceImportB *fleetnetv1alpha1.EndpointSliceImport
				var endpointSliceImportC *fleetnetv1alpha1.EndpointSliceImport

				for idx := range endpointSliceImportList.Items {
					endpointSliceImport := endpointSliceImportList.Items[idx]
					switch endpointSliceImport.Namespace {
					case hubNSForMemberB:
						endpointSliceImportB = &endpointSliceImport
					case hubNSForMemberC:
						endpointSliceImportC = &endpointSliceImport
					}
				}

				if endpointSliceImportB == nil || !cmp.Equal(endpointSliceImportB.Spec, endpointSliceExport.Spec) {
					return false
				}
				if endpointSliceImportC == nil || !cmp.Equal(endpointSliceImportC.Spec, endpointSliceExport.Spec) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			// Check if the cleanup finalizer has been added.
			Eventually(func() bool {
				endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
				if err := hubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
					return false
				}

				if !cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer}) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())

			// Update ServiceInUseBy data.
			updatedSvcInUseBy := fleetnetv1alpha1.ServiceInUseBy{
				MemberClusters: map[fleetnetv1alpha1.ClusterNamespace]fleetnetv1alpha1.ClusterID{
					hubNSForMemberA: clusterIDForMemberA,
					hubNSForMemberB: clusterIDForMemberB,
					hubNSForMemberC: clusterIDForMemberC,
				},
			}
			updatedSvcInUseByData, err := json.Marshal(updatedSvcInUseBy)
			Expect(updatedSvcInUseByData).ToNot(BeNil())
			Expect(err).To(BeNil())

			Expect(hubClient.Get(ctx, svcImportKey, svcImport)).Should(Succeed())
			svcImport.Annotations[objectmeta.ServiceImportAnnotationServiceInUseBy] = string(updatedSvcInUseByData)
			Expect(hubClient.Update(ctx, svcImport)).Should(Succeed())

			// Check if the EndpointSlice has been re-distributed.
			Eventually(func() bool {
				endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
				if err := hubClient.List(ctx, endpointSliceImportList); err != nil {
					return false
				}

				if len(endpointSliceImportList.Items) != 3 {
					return false
				}

				var endpointSliceImportA *fleetnetv1alpha1.EndpointSliceImport
				var endpointSliceImportB *fleetnetv1alpha1.EndpointSliceImport
				var endpointSliceImportC *fleetnetv1alpha1.EndpointSliceImport

				for idx := range endpointSliceImportList.Items {
					endpointSliceImport := endpointSliceImportList.Items[idx]
					switch endpointSliceImport.Namespace {
					case hubNSForMemberA:
						endpointSliceImportA = &endpointSliceImport
					case hubNSForMemberB:
						endpointSliceImportB = &endpointSliceImport
					case hubNSForMemberC:
						endpointSliceImportC = &endpointSliceImport
					}
				}

				if endpointSliceImportA == nil || !cmp.Equal(endpointSliceImportA.Spec, endpointSliceExport.Spec) {
					return false
				}
				if endpointSliceImportB == nil || !cmp.Equal(endpointSliceImportB.Spec, endpointSliceExport.Spec) {
					return false
				}
				if endpointSliceImportC == nil || !cmp.Equal(endpointSliceImportC.Spec, endpointSliceExport.Spec) {
					return false
				}
				return true
			}, eventuallyTimeout, eventuallyInterval).Should(BeTrue())
		})
	})
})
