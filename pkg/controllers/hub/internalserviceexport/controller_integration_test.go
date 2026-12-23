/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package internalserviceexport

import (
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
)

var _ = Describe("Test InternalServiceExport Controller", func() {
	const (
		timeout  = time.Second * 10
		duration = time.Second * 2
		interval = time.Millisecond * 250
	)

	var (
		appProtocol        = "app-protocol"
		importServicePorts = []fleetnetv1alpha1.ServicePort{
			{
				Name:        "portA",
				Protocol:    corev1.ProtocolTCP,
				Port:        8080,
				AppProtocol: &appProtocol,
				TargetPort:  intstr.IntOrString{IntVal: 8080},
			},
			{
				Name:       "portB",
				Protocol:   corev1.ProtocolTCP,
				Port:       9090,
				TargetPort: intstr.IntOrString{IntVal: 9090},
			},
		}
		internalServiceExportSpec = fleetnetv1alpha1.InternalServiceExportSpec{
			Ports: importServicePorts,
			ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
				ClusterID:       testClusterID,
				Kind:            "Service",
				Namespace:       testNamespace,
				Name:            testServiceName,
				ResourceVersion: "0",
				Generation:      0,
				UID:             "0",
				NamespacedName:  testNamespace + "/" + testServiceName,
				ExportedSince:   metav1.NewTime(time.Now().Round(time.Second)),
			},
		}
		serviceImportKey = types.NamespacedName{
			Namespace: testNamespace,
			Name:      testServiceName,
		}
		options = []cmp.Option{
			cmpopts.IgnoreFields(metav1.ObjectMeta{}, "ResourceVersion"),
			cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime"),
			cmpopts.IgnoreFields(metav1.ObjectMeta{}, "ManagedFields"),
		}
	)

	Context("When creating internalServiceExport", func() {
		var serviceImport fleetnetv1alpha1.ServiceImport
		var internalServiceExportA *fleetnetv1alpha1.InternalServiceExport
		var internalServiceExportB *fleetnetv1alpha1.InternalServiceExport

		BeforeEach(func() {
			internalServiceExportA = &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testMemberClusterA,
				},
				Spec: internalServiceExportSpec,
			}
			internalServiceExportB = &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testNamespace + "-" + testServiceName,
					Namespace: testMemberClusterB,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: importServicePorts,
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       "member-2",
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
						NamespacedName:  testNamespace + "/" + testServiceName,
						ExportedSince:   metav1.NewTime(time.Now().Round(time.Second)),
					},
				},
			}
		})

		AfterEach(func() {
			By("Deleting serviceImport if exists")
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &serviceImport))).Should(Succeed())
		})

		It("ServiceImport should be created", func() {
			By("Creating internalServiceExportA")
			Expect(k8sClient.Create(ctx, internalServiceExportA)).Should(Succeed())

			By("Checking serviceImport")
			Eventually(func() error {
				return k8sClient.Get(ctx, serviceImportKey, &serviceImport)
			}, timeout, interval).Should(Succeed())

			By("Checking serviceImport status")
			Consistently(func() string {
				want := fleetnetv1alpha1.ServiceImportStatus{}
				return cmp.Diff(want, serviceImport.Status, options...)
			}, duration, interval).Should(BeEmpty())

			By("Checking internalServiceExport and Controller will requeue the request")
			Eventually(func() bool {
				key := types.NamespacedName{Namespace: testMemberClusterA, Name: testName}
				if err := k8sClient.Get(ctx, key, internalServiceExportA); err != nil {
					return false
				}
				want := fleetnetv1alpha1.InternalServiceExportStatus{}
				return controllerutil.ContainsFinalizer(internalServiceExportA, objectmeta.InternalServiceExportFinalizer) &&
					cmp.Diff(want, internalServiceExportA.Status, options...) == ""
			}, timeout, interval).Should(BeTrue())

			By("Updating serviceImport status (the resolved spec is the same as internalServiceImport)")
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: importServicePorts,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: testClusterID,
					},
				},
				Type: fleetnetv1alpha1.ClusterSetIP,
			}
			Expect(k8sClient.Status().Update(ctx, &serviceImport)).Should(Succeed())

			By("Checking internalServiceExportA status")
			Eventually(func() string {
				key := types.NamespacedName{Namespace: testMemberClusterA, Name: testName}
				if err := k8sClient.Get(ctx, key, internalServiceExportA); err != nil {
					return err.Error()
				}
				want := fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportA.Generation),
					},
				}
				return cmp.Diff(want, internalServiceExportA.Status, options...)
			}, timeout, interval).Should(BeEmpty())

			By("Creating internalServiceExportB")
			Expect(k8sClient.Create(ctx, internalServiceExportB)).Should(Succeed())

			By("Checking internalServiceExportB status")
			Eventually(func() string {
				key := types.NamespacedName{Namespace: testMemberClusterB, Name: testName}
				if err := k8sClient.Get(ctx, key, internalServiceExportB); err != nil {
					return err.Error()
				}
				want := fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportB.Generation),
					},
				}
				return cmp.Diff(want, internalServiceExportB.Status, options...)
			}, timeout, interval).Should(BeEmpty())

			By("Checking serviceImport status")
			Eventually(func() string {
				want := fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: testClusterID,
						},
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				}
				if err := k8sClient.Get(ctx, serviceImportKey, &serviceImport); err != nil {
					return err.Error()
				}
				return cmp.Diff(want, serviceImport.Status, options...)
			}, timeout, interval).Should(BeEmpty())

			By("Deleting internalServiceExportA")
			Expect(k8sClient.Delete(ctx, internalServiceExportA)).Should(Succeed())

			By("Checking internalServiceExportA")
			Eventually(func() bool {
				key := types.NamespacedName{Namespace: testMemberClusterA, Name: testName}
				return errors.IsNotFound(k8sClient.Get(ctx, key, internalServiceExportA))
			}, timeout, interval).Should(BeTrue())

			By("Checking serviceImport status")
			Eventually(func() string {
				want := fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				}
				if err := k8sClient.Get(ctx, serviceImportKey, &serviceImport); err != nil {
					return err.Error()
				}
				return cmp.Diff(want, serviceImport.Status, options...)
			}, timeout, interval).Should(BeEmpty())

			By("Deleting internalServiceExportB")
			Expect(k8sClient.Delete(ctx, internalServiceExportB)).Should(Succeed())

			By("Checking internalServiceExportB")
			Eventually(func() bool {
				key := types.NamespacedName{Namespace: testMemberClusterB, Name: testName}
				return errors.IsNotFound(k8sClient.Get(ctx, key, internalServiceExportA))
			}, timeout, interval).Should(BeTrue())

			By("Checking serviceImport status")
			Eventually(func() string {
				want := fleetnetv1alpha1.ServiceImportStatus{}
				if err := k8sClient.Get(ctx, serviceImportKey, &serviceImport); err != nil {
					return err.Error()
				}
				return cmp.Diff(want, serviceImport.Status, options...)
			}, timeout, interval).Should(BeEmpty())
		})
	})

	Context("Creating internalServiceExport outside member reserved namespaces", func() {
		var internalServiceExport *fleetnetv1alpha1.InternalServiceExport
		internalServiceExportKey := types.NamespacedName{Namespace: testNamespace, Name: testName}

		BeforeEach(func() {
			By("Waiting for leftover serviceImport (if any) to be deleted")
			Eventually(func() bool {
				return errors.IsNotFound(k8sClient.Get(ctx, serviceImportKey, &fleetnetv1alpha1.ServiceImport{}))
			}, timeout, interval).Should(BeTrue())

			By("Creating internalServiceExport in a non-reserved namespace")
			internalServiceExport = &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
				},
				Spec: internalServiceExportSpec,
			}
			Expect(k8sClient.Create(ctx, internalServiceExport)).Should(Succeed())
		})

		AfterEach(func() {
			By("Deleting internalServiceExport")
			Expect(k8sClient.Delete(ctx, internalServiceExport)).Should(Succeed())
			Eventually(func() bool {
				return errors.IsNotFound(k8sClient.Get(ctx, internalServiceExportKey, internalServiceExport))
			}, timeout, interval).Should(BeTrue())
		})

		It("should not reconcile the internalServiceExport", func() {
			Consistently(func() bool {
				if !errors.IsNotFound(k8sClient.Get(ctx, serviceImportKey, &fleetnetv1alpha1.ServiceImport{})) {
					return false
				}

				got := &fleetnetv1alpha1.InternalServiceExport{}
				if err := k8sClient.Get(ctx, internalServiceExportKey, got); err != nil {
					return false
				}
				return len(got.Finalizers) == 0 && cmp.Equal(got.Status, fleetnetv1alpha1.InternalServiceExportStatus{})
			}, duration, interval).Should(BeTrue())
		})
	})

	Context("Updating existing internalServiceExport", func() {
		var serviceImport fleetnetv1alpha1.ServiceImport
		var internalServiceExportA, internalServiceExportOther *fleetnetv1alpha1.InternalServiceExport

		BeforeEach(func() {
			internalServiceExportOther = nil
			By("Creating serviceImport")
			serviceImport = fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
			}
			Expect(k8sClient.Create(ctx, &serviceImport)).Should(Succeed())
		})

		AfterEach(func() {
			if internalServiceExportOther != nil {
				By("Deleting the other internalServiceExport")
				Expect(k8sClient.Delete(ctx, internalServiceExportOther)).Should(Succeed())
				Eventually(func() bool {
					key := types.NamespacedName{Namespace: testMemberClusterB, Name: internalServiceExportOther.Name}
					return errors.IsNotFound(k8sClient.Get(ctx, key, internalServiceExportOther))
				}, timeout, interval).Should(BeTrue())
			}
			By("Deleting serviceImport if exists")
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &serviceImport))).Should(Succeed())
		})

		It("ServiceImport has same ports spec as internalServiceExportA", func() {
			By("Updating serviceImport status")
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: importServicePorts,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: "member-2",
					},
				},
				Type: fleetnetv1alpha1.ClusterSetIP,
			}
			Expect(k8sClient.Status().Update(ctx, &serviceImport)).Should(Succeed())

			By("Creating the other internalServiceExport")
			internalServiceExportOther = &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       "other-service-export",
					Namespace:  testMemberClusterB,
					Finalizers: []string{objectmeta.InternalServiceExportFinalizer},
				},
				Spec: internalServiceExportSpec,
			}
			internalServiceExportOther.Spec.ServiceReference.ClusterID = "member-2"
			Expect(k8sClient.Create(ctx, internalServiceExportOther)).Should(Succeed())

			By("Creating internalServiceExport")
			internalServiceExportA = &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testMemberClusterA,
				},
				Spec: internalServiceExportSpec,
			}
			Expect(k8sClient.Create(ctx, internalServiceExportA)).Should(Succeed())

			By("Checking serviceImport status")
			Eventually(func() string {
				want := fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
						{
							Cluster: testClusterID,
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				}
				if err := k8sClient.Get(ctx, serviceImportKey, &serviceImport); err != nil {
					return err.Error()
				}
				return cmp.Diff(want, serviceImport.Status, options...)
			}, timeout, interval).Should(BeEmpty())

			By("Checking internalServiceExportA status")
			Eventually(func() string {
				key := types.NamespacedName{Namespace: testMemberClusterA, Name: testName}
				if err := k8sClient.Get(ctx, key, internalServiceExportA); err != nil {
					return err.Error()
				}
				want := fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportA.Generation),
					},
				}
				return cmp.Diff(want, internalServiceExportA.Status, options...)
			}, timeout, interval).Should(BeEmpty())

			By("Deleting internalServiceExportA")
			Expect(k8sClient.Delete(ctx, internalServiceExportA)).Should(Succeed())

			By("Checking internalServiceExportA")
			Eventually(func() bool {
				key := types.NamespacedName{Namespace: testMemberClusterA, Name: testName}
				return errors.IsNotFound(k8sClient.Get(ctx, key, internalServiceExportA))
			}, timeout, interval).Should(BeTrue())

			By("Checking serviceImport status")
			Eventually(func() string {
				want := fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				}
				if err := k8sClient.Get(ctx, serviceImportKey, &serviceImport); err != nil {
					return err.Error()
				}
				return cmp.Diff(want, serviceImport.Status, options...)
			}, timeout, interval).Should(BeEmpty())
		})

		It("ServiceImport has different ports spec as internalServiceExportA", func() {
			By("Updating serviceImport status")
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: []fleetnetv1alpha1.ServicePort{
					{
						Name:        "portA",
						Protocol:    corev1.ProtocolTCP,
						Port:        8080,
						AppProtocol: &appProtocol,
						TargetPort:  intstr.IntOrString{IntVal: 8080},
					},
				},
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: "member-2",
					},
				},
				Type: fleetnetv1alpha1.ClusterSetIP,
			}
			serviceImportStatus := serviceImport.Status.DeepCopy()
			Expect(k8sClient.Status().Update(ctx, &serviceImport)).Should(Succeed())

			By("Creating the other internalServiceExport")
			internalServiceExportOther = &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       "other-service-export",
					Namespace:  testMemberClusterB,
					Finalizers: []string{objectmeta.InternalServiceExportFinalizer},
				},
				Spec: internalServiceExportSpec,
			}
			internalServiceExportOther.Spec.ServiceReference.ClusterID = "member-2"
			internalServiceExportOther.Spec.Ports = serviceImport.Status.Ports
			Expect(k8sClient.Create(ctx, internalServiceExportOther)).Should(Succeed())

			By("Creating internalServiceExport")
			internalServiceExportA = &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testMemberClusterA,
				},
				Spec: internalServiceExportSpec,
			}
			Expect(k8sClient.Create(ctx, internalServiceExportA)).Should(Succeed())

			By("Checking internalServiceExportA status")
			Eventually(func() string {
				key := types.NamespacedName{Namespace: testMemberClusterA, Name: testName}
				if err := k8sClient.Get(ctx, key, internalServiceExportA); err != nil {
					return err.Error()
				}
				want := fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						conflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportA.Generation),
					},
				}
				return cmp.Diff(want, internalServiceExportA.Status, options...)
			}, timeout, interval).Should(BeEmpty())

			By("Checking serviceImport status")
			Consistently(func() string {
				if err := k8sClient.Get(ctx, serviceImportKey, &serviceImport); err != nil {
					return err.Error()
				}
				return cmp.Diff(serviceImportStatus, &serviceImport.Status, options...)
			}, duration, interval).Should(BeEmpty())

			By("Deleting internalServiceExportA")
			Expect(k8sClient.Delete(ctx, internalServiceExportA)).Should(Succeed())

			By("Checking internalServiceExportA")
			Eventually(func() bool {
				key := types.NamespacedName{Namespace: testMemberClusterA, Name: testName}
				return errors.IsNotFound(k8sClient.Get(ctx, key, internalServiceExportA))
			}, timeout, interval).Should(BeTrue())

			By("Checking serviceImport status")
			Consistently(func() string {
				if err := k8sClient.Get(ctx, serviceImportKey, &serviceImport); err != nil {
					return err.Error()
				}
				return cmp.Diff(serviceImportStatus, &serviceImport.Status, options...)
			}, timeout, interval).Should(BeEmpty())
		})
	})

	Context("Deleting internalServiceExport", func() {
		var serviceImport fleetnetv1alpha1.ServiceImport
		var internalServiceExportA *fleetnetv1alpha1.InternalServiceExport

		BeforeEach(func() {
			By("Creating internalServiceExport")
			internalServiceExportA = &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testMemberClusterA,
				},
				Spec: internalServiceExportSpec,
			}
			Expect(k8sClient.Create(ctx, internalServiceExportA)).Should(Succeed())

			By("Checking serviceImport status")
			Eventually(func() string {
				want := fleetnetv1alpha1.ServiceImportStatus{}
				if err := k8sClient.Get(ctx, serviceImportKey, &serviceImport); err != nil {
					return err.Error()
				}
				return cmp.Diff(want, serviceImport.Status, options...)
			}, timeout, interval).Should(BeEmpty())
		})

		AfterEach(func() {
			By("Deleting serviceImport if exists")
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &serviceImport))).Should(Succeed())
		})

		It("Deleting the internalServiceExport", func() {
			By("Deleting the internalServiceExport")
			Expect(k8sClient.Delete(ctx, internalServiceExportA)).Should(Succeed())

			By("Checking internalServiceExportA status and Controller will requeue the request")
			Consistently(func() string {
				want := fleetnetv1alpha1.InternalServiceExportStatus{}
				key := types.NamespacedName{Namespace: testMemberClusterA, Name: testName}
				if err := k8sClient.Get(ctx, key, internalServiceExportA); err != nil {
					return err.Error()
				}
				return cmp.Diff(want, internalServiceExportA.Status, options...)
			}, duration, interval).Should(BeEmpty())

			By("Updating serviceImport status")
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: importServicePorts,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: "other-cluster",
					},
				},
				Type: fleetnetv1alpha1.ClusterSetIP,
			}
			Expect(k8sClient.Status().Update(ctx, &serviceImport)).Should(Succeed())

			By("Checking internalServiceExportA")
			Eventually(func() bool {
				key := types.NamespacedName{Namespace: testMemberClusterA, Name: testName}
				if err := k8sClient.Get(ctx, key, internalServiceExportA); err != nil {
					return errors.IsNotFound(err)
				}
				return false
			}, timeout, interval).Should(BeTrue())
		})
	})
})
