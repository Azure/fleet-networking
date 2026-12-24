/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/
package internalserviceexport

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	fleetnetv1beta1 "go.goms.io/fleet-networking/api/v1beta1"
	"go.goms.io/fleet-networking/pkg/common/hubconfig"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
)

const (
	testName            = "my-ns-my-svc"
	testServiceName     = "my-svc"
	testNamespace       = "my-ns"
	testMemberNamespace = "fleet-member-member-1"
	testClusterID       = "member-1"

	conditionReasonNoConflictFound = "NoConflictFound"
	conditionReasonConflictFound   = "ConflictFound"
)

var (
	internalserviceexportRetryInterval = 200 * time.Millisecond
	appProtocol                        = "app-protocol"
)

func internalServiceExportScheme(t *testing.T) *runtime.Scheme {
	scheme := runtime.NewScheme()
	if err := fleetnetv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add scheme: %v", err)
	}
	return scheme
}

func internalServiceExportForTest() *fleetnetv1alpha1.InternalServiceExport {
	return &fleetnetv1alpha1.InternalServiceExport{
		ObjectMeta: metav1.ObjectMeta{
			Name:      testName,
			Namespace: testMemberNamespace,
		},
		Spec: fleetnetv1alpha1.InternalServiceExportSpec{
			Ports: []fleetnetv1alpha1.ServicePort{
				{
					Name:        "portA",
					Protocol:    "TCP",
					Port:        8080,
					AppProtocol: &appProtocol,
					TargetPort:  intstr.IntOrString{IntVal: 8080},
				},
				{
					Name:       "portB",
					Protocol:   "TCP",
					Port:       9090,
					TargetPort: intstr.IntOrString{IntVal: 9090},
				},
			},
			ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
				ClusterID:       testClusterID,
				Kind:            "Service",
				Namespace:       testNamespace,
				Name:            testServiceName,
				ResourceVersion: "0",
				Generation:      0,
				UID:             "0",
			},
		},
	}
}

func internalServiceExportTestIndexerFunc(o client.Object) []string {
	export, ok := o.(*fleetnetv1alpha1.InternalServiceExport)
	if !ok {
		return nil
	}
	key := export.Spec.ServiceReference.NamespacedName
	if key == "" {
		key = fmt.Sprintf("%s/%s", export.Spec.ServiceReference.Namespace, export.Spec.ServiceReference.Name)
	}
	return []string{key}
}

func internalServiceExportReconciler(client client.Client) *Reconciler {
	return &Reconciler{
		Client:        client,
		RetryInternal: internalserviceexportRetryInterval,
	}
}

func unconflictedServiceExportConflictCondition(svcNamespace string, svcName string, observedGeneration int64) metav1.Condition {
	return metav1.Condition{
		Type:               string(fleetnetv1beta1.ServiceExportConflict),
		Status:             metav1.ConditionFalse,
		ObservedGeneration: observedGeneration,
		LastTransitionTime: metav1.Now(),
		Reason:             conditionReasonNoConflictFound,
		Message:            fmt.Sprintf("service %s/%s is exported without conflict", svcNamespace, svcName),
	}
}

func conflictedServiceExportConflictCondition(svcNamespace string, svcName string, observedGeneration int64) metav1.Condition {
	return metav1.Condition{
		Type:               string(fleetnetv1beta1.ServiceExportConflict),
		Status:             metav1.ConditionTrue,
		ObservedGeneration: observedGeneration,
		LastTransitionTime: metav1.Now(),
		Reason:             conditionReasonConflictFound,
		Message:            fmt.Sprintf("service %s/%s is in conflict with other exported services", svcNamespace, svcName),
	}
}

func TestReconciler_NotFound(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewClientBuilder().
		WithScheme(internalServiceExportScheme(t)).
		Build()

	r := internalServiceExportReconciler(fakeClient)
	name := types.NamespacedName{
		Namespace: testMemberNamespace,
		Name:      testName,
	}

	got, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: name})
	if err != nil {
		t.Fatalf("failed to reconcile: %v", err)
	}
	want := ctrl.Result{}
	if !cmp.Equal(got, want) {
		t.Errorf("Reconcile() = %+v, want %+v", got, want)
	}
}

func TestHandleDelete(t *testing.T) {
	importServicePorts := []fleetnetv1alpha1.ServicePort{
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
	tests := []struct {
		name              string
		serviceImport     *fleetnetv1alpha1.ServiceImport
		wantServiceImport *fleetnetv1alpha1.ServiceImport
	}{
		{
			name: "serviceImport has been deleted",
		},
		{
			name: "the deleting internalServiceExport is the last exported service",
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: testClusterID,
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
			},
		},
		{
			name: "there is another serviceExport with the same spec as the deleting one",
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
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
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
		},
		{
			name: "deleting serviceExport conflicts with the ServiceImport",
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: []fleetnetv1alpha1.ServicePort{
						{
							Name:        "portA",
							Protocol:    corev1.ProtocolTCP,
							Port:        7777,
							AppProtocol: &appProtocol,
						},
					},
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: []fleetnetv1alpha1.ServicePort{
						{
							Name:        "portA",
							Protocol:    corev1.ProtocolTCP,
							Port:        7777,
							AppProtocol: &appProtocol,
						},
					},
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			internalSvcExportObj := internalServiceExportForTest()
			internalSvcExportObj.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
			now := metav1.Now()
			internalSvcExportObj.DeletionTimestamp = &now
			objects := []client.Object{internalSvcExportObj}
			if tc.serviceImport != nil {
				objects = append(objects, tc.serviceImport)
				for _, cluster := range tc.serviceImport.Status.Clusters {
					if cluster.Cluster == testClusterID {
						continue
					}
					otherExport := internalServiceExportForTest()
					otherExport.Namespace = fmt.Sprintf(hubconfig.HubNamespaceNameFormat, cluster.Cluster)
					otherExport.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
					otherExport.Spec.Ports = tc.serviceImport.Status.Ports
					otherExport.Spec.ServiceReference.ClusterID = cluster.Cluster
					otherExport.Status.Conditions = []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, otherExport.Generation),
					}
					objects = append(objects, otherExport)
				}
			}
			fakeClient := fake.NewClientBuilder().
				WithScheme(internalServiceExportScheme(t)).
				WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportTestIndexerFunc).
				WithObjects(objects...).
				WithStatusSubresource(objects...).
				Build()

			r := internalServiceExportReconciler(fakeClient)
			got, err := r.handleDelete(ctx, internalSvcExportObj)
			if err != nil {
				t.Fatalf("failed to handle delete: %v", err)
			}
			want := ctrl.Result{}
			if !cmp.Equal(got, want) {
				t.Errorf("handleDelete() = %+v, want %+v", got, want)
			}

			internalSvcExport := fleetnetv1alpha1.InternalServiceExport{}
			if err := fakeClient.Get(ctx, types.NamespacedName{Namespace: testMemberNamespace, Name: testName}, &internalSvcExport); !errors.IsNotFound(err) {
				t.Errorf("InternalServiceExport Get() = %+v, got error %v, want not found error", internalSvcExport, err)
			}

			gotServiceImport := fleetnetv1alpha1.ServiceImport{}
			if err = fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testServiceName}, &gotServiceImport); err != nil {
				if tc.wantServiceImport != nil || !errors.IsNotFound(err) {
					t.Fatalf("ServiceImport Get() got error %v, want no error", err)
				}
			}
			options := []cmp.Option{
				cmpopts.IgnoreFields(metav1.ObjectMeta{}, "ResourceVersion"),
				cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime"),
			}
			if tc.wantServiceImport != nil {
				if diff := cmp.Diff(tc.wantServiceImport, &gotServiceImport, options...); diff != "" {
					t.Errorf("ServiceImport() mismatch (-want, +got):\n%s", diff)
				}
			}
		})
	}
}

func TestHandleDeleteRebuildsLegacyClusterMembership(t *testing.T) {
	ctx := context.Background()
	export := internalServiceExportForTest()
	export.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
	now := metav1.Now()
	export.DeletionTimestamp = &now
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: testNamespace},
		Status: fleetnetv1alpha1.ServiceImportStatus{
			Ports:    export.Spec.Ports,
			Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: "legacy-member-id"}},
			Type:     fleetnetv1alpha1.ClusterSetIP,
		},
	}
	fakeClient := fake.NewClientBuilder().
		WithScheme(internalServiceExportScheme(t)).
		WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportTestIndexerFunc).
		WithObjects(export, serviceImport).
		WithStatusSubresource(export, serviceImport).
		Build()

	r := internalServiceExportReconciler(fakeClient)
	if _, err := r.handleDelete(ctx, export); err != nil {
		t.Fatalf("handleDelete() error = %v", err)
	}

	got := &fleetnetv1alpha1.ServiceImport{}
	if err := fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testServiceName}, got); err != nil {
		t.Fatalf("get ServiceImport: %v", err)
	}
	if !cmp.Equal(got.Status, fleetnetv1alpha1.ServiceImportStatus{}) {
		t.Fatalf("ServiceImport status = %+v, want empty after removing the last legacy member", got.Status)
	}
}

func TestHandleDeleteKeepsAcceptedPeerWithPendingGeneration(t *testing.T) {
	ctx := context.Background()
	export := internalServiceExportForTest()
	export.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
	now := metav1.Now()
	export.DeletionTimestamp = &now
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: testNamespace},
		Status: fleetnetv1alpha1.ServiceImportStatus{
			Ports:    export.Spec.Ports,
			Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: testClusterID}, {Cluster: "member-2"}},
			Type:     fleetnetv1alpha1.ClusterSetIP,
		},
	}
	pendingPeer := func(namespace string) *fleetnetv1alpha1.InternalServiceExport {
		peer := internalServiceExportForTest()
		peer.Namespace = namespace
		peer.Generation = 2
		peer.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
		peer.Status.Conditions = []metav1.Condition{
			unconflictedServiceExportConflictCondition(testNamespace, testServiceName, 1),
		}
		return peer
	}
	fakeClient := fake.NewClientBuilder().
		WithScheme(internalServiceExportScheme(t)).
		WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportTestIndexerFunc).
		WithObjects(export, serviceImport, pendingPeer("fleet-member-member-2"), pendingPeer("fleet-member-member-3")).
		WithStatusSubresource(export, serviceImport).
		Build()

	if _, err := internalServiceExportReconciler(fakeClient).handleDelete(ctx, export); err != nil {
		t.Fatalf("handleDelete() error = %v", err)
	}

	got := &fleetnetv1alpha1.ServiceImport{}
	if err := fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testServiceName}, got); err != nil {
		t.Fatalf("get ServiceImport: %v", err)
	}
	want := fleetnetv1alpha1.ServiceImportStatus{
		Ports:    export.Spec.Ports,
		Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: "member-2"}},
		Type:     fleetnetv1alpha1.ClusterSetIP,
	}
	if diff := cmp.Diff(want, got.Status); diff != "" {
		t.Fatalf("ServiceImport status mismatch (-want, +got):\n%s", diff)
	}
}

func TestHandleDeleteConfirmsStaleAcceptedPeerWithLiveRead(t *testing.T) {
	ctx := context.Background()
	export := internalServiceExportForTest()
	export.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
	now := metav1.Now()
	export.DeletionTimestamp = &now
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: testNamespace},
		Status: fleetnetv1alpha1.ServiceImportStatus{
			Ports:    export.Spec.Ports,
			Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: testClusterID}, {Cluster: "member-2"}},
			Type:     fleetnetv1alpha1.ClusterSetIP,
		},
	}
	peer := func(withCondition bool) *fleetnetv1alpha1.InternalServiceExport {
		peer := internalServiceExportForTest()
		peer.Namespace = "fleet-member-member-2"
		peer.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
		if withCondition {
			peer.Status.Conditions = []metav1.Condition{
				unconflictedServiceExportConflictCondition(testNamespace, testServiceName, peer.Generation),
			}
		}
		return peer
	}
	newClient := func(objs ...client.Object) client.Client {
		return fake.NewClientBuilder().
			WithScheme(internalServiceExportScheme(t)).
			WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportTestIndexerFunc).
			WithObjects(objs...).
			WithStatusSubresource(export, serviceImport).
			Build()
	}
	// The cache still holds the peer without its condition, while the API server has it as eligible.
	cachedClient := newClient(export, serviceImport, peer(false))
	r := internalServiceExportReconciler(cachedClient)
	r.APIReader = newClient(peer(true))

	if _, err := r.handleDelete(ctx, export); err != nil {
		t.Fatalf("handleDelete() error = %v", err)
	}

	got := &fleetnetv1alpha1.ServiceImport{}
	if err := cachedClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testServiceName}, got); err != nil {
		t.Fatalf("get ServiceImport: %v", err)
	}
	want := []fleetnetv1alpha1.ClusterStatus{{Cluster: "member-2"}}
	if diff := cmp.Diff(want, got.Status.Clusters); diff != "" {
		t.Fatalf("ServiceImport clusters mismatch (-want, +got):\n%s", diff)
	}
}

func TestHandleDelete_EmptyServiceImportSpec(t *testing.T) {
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{
			Name:      testServiceName,
			Namespace: testNamespace,
		},
		Status: fleetnetv1alpha1.ServiceImportStatus{},
	}

	ctx := context.Background()

	internalSvcExportObj := internalServiceExportForTest()
	internalSvcExportObj.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
	now := metav1.Now()
	internalSvcExportObj.DeletionTimestamp = &now
	objects := []client.Object{internalSvcExportObj, serviceImport}
	fakeClient := fake.NewClientBuilder().
		WithScheme(internalServiceExportScheme(t)).
		WithObjects(objects...).
		Build()

	r := internalServiceExportReconciler(fakeClient)
	got, err := r.handleDelete(ctx, internalSvcExportObj)
	if err != nil {
		t.Fatalf("failed to handle delete: %v", err)
	}
	want := ctrl.Result{RequeueAfter: internalserviceexportRetryInterval}
	if !cmp.Equal(got, want) {
		t.Errorf("handleDelete() = %+v, want %+v", got, want)
	}
	options := []cmp.Option{
		cmpopts.IgnoreFields(metav1.ObjectMeta{}, "ResourceVersion"),
		cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime"),
	}
	internalSvcExport := fleetnetv1alpha1.InternalServiceExport{}
	if err := fakeClient.Get(ctx, types.NamespacedName{Namespace: testMemberNamespace, Name: testName}, &internalSvcExport); err != nil {
		t.Errorf("InternalServiceExport Get() got error %v, want no error", err)
	}
	gotServiceImport := fleetnetv1alpha1.ServiceImport{}
	if err = fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testServiceName}, &gotServiceImport); err != nil {
		t.Errorf("ServiceImport Get() got error %v, want no error", err)
	}
	wantStatus := fleetnetv1alpha1.ServiceImportStatus{}
	if diff := cmp.Diff(wantStatus, gotServiceImport.Status, options...); diff != "" {
		t.Errorf("ServiceImportStatus mismatch (-want, +got):\n%s", diff)
	}
}

func TestHandleUpdateUsesMemberNamespaceClusterID(t *testing.T) {
	ctx := context.Background()
	export := internalServiceExportForTest()
	export.Spec.ServiceReference.ClusterID = "forged-cluster"
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: testNamespace},
		Status:     fleetnetv1alpha1.ServiceImportStatus{Ports: export.Spec.Ports},
	}
	fakeClient := fake.NewClientBuilder().
		WithScheme(internalServiceExportScheme(t)).
		WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportTestIndexerFunc).
		WithObjects(export, serviceImport).
		WithStatusSubresource(export, serviceImport).
		Build()

	r := internalServiceExportReconciler(fakeClient)
	if _, err := r.handleUpdate(ctx, export); err != nil {
		t.Fatalf("handleUpdate() error = %v", err)
	}

	got := &fleetnetv1alpha1.ServiceImport{}
	if err := fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testServiceName}, got); err != nil {
		t.Fatalf("get ServiceImport: %v", err)
	}
	if len(got.Status.Clusters) != 1 || got.Status.Clusters[0].Cluster != testClusterID {
		t.Fatalf("ServiceImport clusters = %v, want namespace-derived cluster %q", got.Status.Clusters, testClusterID)
	}
}

func TestHandleUpdateRebuildsMembershipFromEligibleExportsInStableOrder(t *testing.T) {
	ctx := context.Background()
	export := internalServiceExportForTest()
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: testNamespace},
		Status: fleetnetv1alpha1.ServiceImportStatus{
			Ports: export.Spec.Ports,
			Clusters: []fleetnetv1alpha1.ClusterStatus{
				{Cluster: "member-2"},
				{Cluster: testClusterID},
				{Cluster: "legacy-member-three"},
			},
		},
	}
	memberTwoExport := internalServiceExportForTest()
	memberTwoExport.Namespace = "fleet-member-member-2"
	memberTwoExport.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
	memberTwoExport.Spec.ServiceReference.NamespacedName = testNamespace + "/" + testServiceName
	memberTwoExport.Status.Conditions = []metav1.Condition{
		unconflictedServiceExportConflictCondition(testNamespace, testServiceName, memberTwoExport.Generation),
	}
	memberThreeExport := internalServiceExportForTest()
	memberThreeExport.Namespace = "fleet-member-member-3"
	memberThreeExport.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
	memberThreeExport.Spec.ServiceReference.ClusterID = "legacy-member-three"
	memberThreeExport.Spec.ServiceReference.NamespacedName = testNamespace + "/" + testServiceName
	memberThreeExport.Status.Conditions = []metav1.Condition{
		unconflictedServiceExportConflictCondition(testNamespace, testServiceName, memberThreeExport.Generation),
	}
	fakeClient := fake.NewClientBuilder().
		WithScheme(internalServiceExportScheme(t)).
		WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportTestIndexerFunc).
		WithObjects(export, serviceImport, memberTwoExport, memberThreeExport).
		WithStatusSubresource(export, serviceImport).
		Build()

	if _, err := internalServiceExportReconciler(fakeClient).handleUpdate(ctx, export); err != nil {
		t.Fatalf("handleUpdate() error = %v", err)
	}

	got := &fleetnetv1alpha1.ServiceImport{}
	if err := fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testServiceName}, got); err != nil {
		t.Fatalf("get ServiceImport: %v", err)
	}
	want := []fleetnetv1alpha1.ClusterStatus{
		{Cluster: "member-2"},
		{Cluster: testClusterID},
		{Cluster: "member-3"},
	}
	if diff := cmp.Diff(want, got.Status.Clusters); diff != "" {
		t.Fatalf("ServiceImport clusters mismatch (-want, +got):\n%s", diff)
	}
}

func TestHandleUpdate(t *testing.T) {
	internalServiceExportGeneration := int64(456)
	importServicePorts := []fleetnetv1alpha1.ServicePort{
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
	tests := []struct {
		name                  string
		internalSvcExport     *fleetnetv1alpha1.InternalServiceExport
		serviceImport         *fleetnetv1alpha1.ServiceImport
		want                  ctrl.Result
		wantInternalSvcExport *fleetnetv1alpha1.InternalServiceExport
		wantServiceImport     *fleetnetv1alpha1.ServiceImport
	}{
		{
			name: "no serviceImport exists",
			internalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: []fleetnetv1alpha1.ServicePort{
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
					},
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
			},
			want: ctrl.Result{RequeueAfter: internalserviceexportRetryInterval},
			wantInternalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: []fleetnetv1alpha1.ServicePort{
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
					},
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
			},
		},
		{
			name: "serviceExport just created and has the same spec as serviceImport",
			internalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: importServicePorts,
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
			want: ctrl.Result{},
			wantInternalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: importServicePorts,
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportGeneration),
					},
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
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
				},
			},
		},
		{
			name: "serviceExport just created and has the different spec as serviceImport",
			internalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: []fleetnetv1alpha1.ServicePort{
						{
							Name:        "portA",
							Protocol:    corev1.ProtocolTCP,
							Port:        8080,
							AppProtocol: &appProtocol,
							TargetPort:  intstr.IntOrString{IntVal: 8080},
						},
					},
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
			want: ctrl.Result{},
			wantInternalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: []fleetnetv1alpha1.ServicePort{
						{
							Name:        "portA",
							Protocol:    corev1.ProtocolTCP,
							Port:        8080,
							AppProtocol: &appProtocol,
							TargetPort:  intstr.IntOrString{IntVal: 8080},
						},
					},
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						conflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportGeneration),
					},
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
		},
		{
			name: "update serviceExport and old serviceExport has the same spec as serviceImport",
			internalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: []fleetnetv1alpha1.ServicePort{
						{
							Name:        "portA",
							Protocol:    corev1.ProtocolTCP,
							Port:        8080,
							AppProtocol: &appProtocol,
							TargetPort:  intstr.IntOrString{IntVal: 8080},
						},
					},
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportGeneration),
					},
				},
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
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
				},
			},
			want: ctrl.Result{},
			wantInternalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: []fleetnetv1alpha1.ServicePort{
						{
							Name:        "portA",
							Protocol:    corev1.ProtocolTCP,
							Port:        8080,
							AppProtocol: &appProtocol,
							TargetPort:  intstr.IntOrString{IntVal: 8080},
						},
					},
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						conflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportGeneration),
					},
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
		},
		{
			name: "update serviceExport and old serviceExport has the different spec as serviceImport",
			internalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: importServicePorts,
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						conflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportGeneration),
					},
				},
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: "member-2",
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
			want: ctrl.Result{},
			wantInternalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: importServicePorts,
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportGeneration),
					},
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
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
				},
			},
		},
		{
			name: "there is only one serviceExport and port spec has been changed",
			internalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: []fleetnetv1alpha1.ServicePort{
						{
							Name:        "portA",
							Protocol:    corev1.ProtocolTCP,
							Port:        8080,
							AppProtocol: &appProtocol,
							TargetPort:  intstr.IntOrString{IntVal: 8080},
						},
					},
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportGeneration),
					},
				},
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{
							Cluster: testClusterID,
						},
					},
					Type: fleetnetv1alpha1.ClusterSetIP,
				},
			},
			want: ctrl.Result{RequeueAfter: internalserviceexportRetryInterval},
			wantInternalSvcExport: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{
					Name:       testName,
					Namespace:  testMemberNamespace,
					Generation: internalServiceExportGeneration,
				},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Ports: []fleetnetv1alpha1.ServicePort{
						{
							Name:        "portA",
							Protocol:    corev1.ProtocolTCP,
							Port:        8080,
							AppProtocol: &appProtocol,
							TargetPort:  intstr.IntOrString{IntVal: 8080},
						},
					},
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       testClusterID,
						Kind:            "Service",
						Namespace:       testNamespace,
						Name:            testServiceName,
						ResourceVersion: "0",
						Generation:      0,
						UID:             "0",
					},
				},
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, internalServiceExportGeneration),
					},
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			objects := []client.Object{tc.internalSvcExport}
			if tc.serviceImport != nil {
				objects = append(objects, tc.serviceImport)
				for _, cluster := range tc.serviceImport.Status.Clusters {
					if cluster.Cluster == testClusterID {
						continue
					}
					otherExport := internalServiceExportForTest()
					otherExport.Namespace = fmt.Sprintf(hubconfig.HubNamespaceNameFormat, cluster.Cluster)
					otherExport.Finalizers = []string{objectmeta.InternalServiceExportFinalizer}
					otherExport.Spec.Ports = tc.serviceImport.Status.Ports
					otherExport.Spec.ServiceReference.ClusterID = cluster.Cluster
					otherExport.Status.Conditions = []metav1.Condition{
						unconflictedServiceExportConflictCondition(testNamespace, testServiceName, otherExport.Generation),
					}
					objects = append(objects, otherExport)
				}
			}
			fakeClient := fake.NewClientBuilder().
				WithScheme(internalServiceExportScheme(t)).
				WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportTestIndexerFunc).
				WithObjects(objects...).
				WithStatusSubresource(objects...).
				Build()

			r := internalServiceExportReconciler(fakeClient)
			got, err := r.handleUpdate(ctx, tc.internalSvcExport)
			if err != nil {
				t.Fatalf("failed to handle delete: %v", err)
			}
			want := tc.want
			if !cmp.Equal(got, want) {
				t.Errorf("handleUpdate() = %+v, want %+v", got, want)
			}
			options := []cmp.Option{
				cmpopts.IgnoreFields(metav1.ObjectMeta{}, "ResourceVersion"),
				cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime"),
			}
			internalSvcExport := fleetnetv1alpha1.InternalServiceExport{}
			if err := fakeClient.Get(ctx, types.NamespacedName{Namespace: testMemberNamespace, Name: testName}, &internalSvcExport); err != nil {
				t.Errorf("InternalServiceExport Get() got error %v, want no error", err)
			}
			if diff := cmp.Diff(tc.wantInternalSvcExport, &internalSvcExport, options...); diff != "" {
				t.Errorf("InternalServiceExport() mismatch (-want, +got):\n%s", diff)
			}

			gotServiceImport := fleetnetv1alpha1.ServiceImport{}
			if err = fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testServiceName}, &gotServiceImport); err != nil {
				if tc.wantServiceImport != nil || !errors.IsNotFound(err) {
					t.Fatalf("ServiceImport Get() got error %v, want no error", err)
				}
			}
			if tc.wantServiceImport != nil {
				if diff := cmp.Diff(tc.wantServiceImport, &gotServiceImport, options...); diff != "" {
					t.Errorf("ServiceImport() mismatch (-want, +got):\n%s", diff)
				}
			}
		})
	}
}
