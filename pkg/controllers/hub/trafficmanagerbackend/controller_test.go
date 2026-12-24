/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package trafficmanagerbackend

import (
	"context"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/trafficmanager/armtrafficmanager"
	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	fleetnetv1beta1 "go.goms.io/fleet-networking/api/v1beta1"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
)

func eligibleTrafficManagerExportForTest(name string) *fleetnetv1alpha1.InternalServiceExport {
	return &fleetnetv1alpha1.InternalServiceExport{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  "fleet-member-member-1",
			Generation: 1,
			Finalizers: []string{objectmeta.InternalServiceExportFinalizer},
		},
		Spec: fleetnetv1alpha1.InternalServiceExportSpec{
			Ports: []fleetnetv1alpha1.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}},
			ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
				Namespace:      "work",
				Name:           "service",
				NamespacedName: "work/service",
			},
			Type:                 corev1.ServiceTypeLoadBalancer,
			PublicIPResourceID:   ptr.To("/subscriptions/test/resourceGroups/test/providers/Microsoft.Network/publicIPAddresses/test"),
			IsDNSLabelConfigured: true,
			Weight:               ptr.To(int64(10)),
		},
		Status: fleetnetv1alpha1.InternalServiceExportStatus{
			Conditions: []metav1.Condition{{
				Type:               string(fleetnetv1beta1.ServiceExportConflict),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: 1,
			}},
		},
	}
}

func TestValidateAndProcessServiceImportForBackendReportsAmbiguousExports(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := fleetnetv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add alpha API scheme: %v", err)
	}
	if err := fleetnetv1beta1.AddToScheme(scheme); err != nil {
		t.Fatalf("add beta API scheme: %v", err)
	}
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{Namespace: "work", Name: "service"},
		Status: fleetnetv1alpha1.ServiceImportStatus{
			Ports:    []fleetnetv1alpha1.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}},
			Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: "member-1"}},
		},
	}
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportIndexerFunc).
		WithObjects(serviceImport, eligibleTrafficManagerExportForTest("export-a"), eligibleTrafficManagerExportForTest("export-b")).
		Build()
	backend := &fleetnetv1beta1.TrafficManagerBackend{
		ObjectMeta: metav1.ObjectMeta{Namespace: "work", Name: "backend", UID: types.UID("backend-uid")},
		Spec: fleetnetv1beta1.TrafficManagerBackendSpec{
			Backend: fleetnetv1beta1.TrafficManagerBackendRef{Name: "service"},
			Weight:  ptr.To(int64(100)),
		},
	}

	desired, invalid, err := (&Reconciler{Client: fakeClient}).validateAndProcessServiceImportForBackend(context.Background(), backend, serviceImport)
	if err != nil {
		t.Fatalf("validateAndProcessServiceImportForBackend() error = %v", err)
	}
	if len(desired) != 0 {
		t.Fatalf("desired endpoints = %v, want none for an ambiguous cluster", desired)
	}
	if err := invalid["member-1"]; err == nil || !strings.Contains(err.Error(), "multiple eligible internalServiceExports") {
		t.Fatalf("invalid service error = %v, want an ambiguity error", err)
	}
}

func TestValidateAndProcessServiceImportForBackendFiltersIneligibleExports(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := fleetnetv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add alpha API scheme: %v", err)
	}
	if err := fleetnetv1beta1.AddToScheme(scheme); err != nil {
		t.Fatalf("add beta API scheme: %v", err)
	}
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{Namespace: "work", Name: "service"},
		Status: fleetnetv1alpha1.ServiceImportStatus{
			Ports:    []fleetnetv1alpha1.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}},
			Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: "member-1"}},
		},
	}
	valid := eligibleTrafficManagerExportForTest("valid")
	unprocessed := eligibleTrafficManagerExportForTest("unprocessed")
	unprocessed.Status.Conditions = nil
	mismatchedPorts := eligibleTrafficManagerExportForTest("mismatched-ports")
	mismatchedPorts.Spec.Ports[0].Port = 8080
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportIndexerFunc).
		WithObjects(serviceImport, valid, unprocessed, mismatchedPorts).
		Build()
	backend := &fleetnetv1beta1.TrafficManagerBackend{
		ObjectMeta: metav1.ObjectMeta{Namespace: "work", Name: "backend", UID: types.UID("backend-uid")},
		Spec: fleetnetv1beta1.TrafficManagerBackendSpec{
			Backend: fleetnetv1beta1.TrafficManagerBackendRef{Name: "service"},
			Weight:  ptr.To(int64(100)),
		},
	}

	desired, invalid, err := (&Reconciler{Client: fakeClient}).validateAndProcessServiceImportForBackend(context.Background(), backend, serviceImport)
	if err != nil {
		t.Fatalf("validateAndProcessServiceImportForBackend() error = %v", err)
	}
	if len(desired) != 1 || len(invalid) != 0 {
		t.Fatalf("desired endpoints = %v, invalid services = %v, want one endpoint and no invalid services", desired, invalid)
	}
}

func TestInternalServiceExportIndexerFunc(t *testing.T) {
	tests := []struct {
		name      string
		namespace string
		want      []string
	}{
		{
			name:      "member reserved namespace",
			namespace: "fleet-member-member-1",
			want:      []string{"work/app"},
		},
		{
			name:      "namespace outside member reserved namespaces",
			namespace: "work",
			want:      []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			export := &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{Namespace: tt.namespace, Name: "work-app"},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{NamespacedName: "work/app"},
				},
			}
			if got := internalServiceExportIndexerFunc(export); !cmp.Equal(got, tt.want) {
				t.Errorf("internalServiceExportIndexerFunc() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestClusterIDForInternalServiceExport(t *testing.T) {
	tests := []struct {
		name    string
		export  *fleetnetv1alpha1.InternalServiceExport
		want    string
		wantErr bool
	}{
		{
			name: "matching member namespace",
			export: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{Namespace: "fleet-member-member-1"},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{ClusterID: "member-1"},
				},
			},
			want: "member-1",
		},
		{
			name: "namespace identity overrides forged cluster ID",
			export: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{Namespace: "fleet-member-member-1"},
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{ClusterID: "member-2"},
				},
			},
			want: "member-1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := clusterIDForInternalServiceExport(tt.export)
			if (err != nil) != tt.wantErr {
				t.Fatalf("clusterIDForInternalServiceExport() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("clusterIDForInternalServiceExport() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHandleInternalServiceExportEventUsesNamespaceClusterID(t *testing.T) {
	ctx := context.Background()
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{Name: "service", Namespace: "work"},
		Status: fleetnetv1alpha1.ServiceImportStatus{
			Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: "member-1"}},
		},
	}
	backend := &fleetnetv1beta1.TrafficManagerBackend{
		ObjectMeta: metav1.ObjectMeta{Name: "backend", Namespace: "work"},
		Spec: fleetnetv1beta1.TrafficManagerBackendSpec{
			Backend: fleetnetv1beta1.TrafficManagerBackendRef{Name: "service"},
		},
	}
	scheme := runtime.NewScheme()
	if err := fleetnetv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add alpha API scheme: %v", err)
	}
	if err := fleetnetv1beta1.AddToScheme(scheme); err != nil {
		t.Fatalf("add beta API scheme: %v", err)
	}
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(serviceImport, backend).
		WithIndex(&fleetnetv1beta1.TrafficManagerBackend{}, trafficManagerBackendBackendFieldKey, func(object client.Object) []string {
			return []string{object.(*fleetnetv1beta1.TrafficManagerBackend).Spec.Backend.Name}
		}).
		Build()
	queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
	defer queue.ShutDown()

	export := &fleetnetv1alpha1.InternalServiceExport{
		ObjectMeta: metav1.ObjectMeta{Namespace: "fleet-member-member-1"},
		Spec: fleetnetv1alpha1.InternalServiceExportSpec{
			ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
				ClusterID: "forged-member",
				Namespace: "work",
				Name:      "service",
			},
		},
	}
	r := &Reconciler{Client: fakeClient}
	r.handleInternalServiceExportEvent(ctx, export, queue)
	if queue.Len() != 1 {
		t.Fatalf("queued reconciliations = %d, want 1 for namespace-derived cluster ID", queue.Len())
	}
}

func TestIsValidTrafficManagerEndpoint(t *testing.T) {
	tests := []struct {
		name    string
		export  *fleetnetv1alpha1.InternalServiceExport
		wantErr bool
	}{
		{
			name: "valid endpoint",
			export: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("abc"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			wantErr: false,
		},
		{
			name: "wrong service type",
			export: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeClusterIP,
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			wantErr: true,
		},
		{
			name: "load balancer type with internal ip",
			export: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: true,
				},
			},
			wantErr: true,
		},
		{
			name: "load balancer type with public ip but dns label not configured",
			export: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                 corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:   ptr.To("abc"),
					IsDNSLabelConfigured: false,
				},
			},
			wantErr: true,
		},
		{
			name: "load balancer type with public ip but public ip is not ready",
			export: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                 corev1.ServiceTypeLoadBalancer,
					IsDNSLabelConfigured: false,
				},
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := isValidTrafficManagerEndpoint(tt.export)
			if got := err != nil; got != tt.wantErr {
				t.Errorf("isValidTrafficManagerEndpoint() = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestEqualAzureTrafficManagerEndpoint(t *testing.T) {
	tests := []struct {
		name    string
		current armtrafficmanager.Endpoint
		want    bool
	}{
		{
			name: "endpoints are equal though current has other properties",
			current: armtrafficmanager.Endpoint{
				Type: ptr.To(string(armtrafficmanager.EndpointTypeAzureEndpoints)),
				Properties: &armtrafficmanager.EndpointProperties{
					TargetResourceID: ptr.To("RESourceID"),
					EndpointStatus:   ptr.To(armtrafficmanager.EndpointStatusEnabled),
					Weight:           ptr.To(int64(100)),
					Priority:         ptr.To(int64(1)),
					EndpointLocation: ptr.To("location"),
				},
			},
			want: true,
		},
		{
			name:    "type is nil",
			current: armtrafficmanager.Endpoint{},
		},
		{
			name: "type is different",
			current: armtrafficmanager.Endpoint{
				Type: ptr.To(string(armtrafficmanager.EndpointTypeNestedEndpoints)),
			},
		},
		{
			name: "type case insensitive",
			current: armtrafficmanager.Endpoint{
				Type: ptr.To(string("azureEndpoints")),
				Properties: &armtrafficmanager.EndpointProperties{
					TargetResourceID: ptr.To("RESourceID"),
					EndpointStatus:   ptr.To(armtrafficmanager.EndpointStatusEnabled),
					Weight:           ptr.To(int64(100)),
					Priority:         ptr.To(int64(1)),
					EndpointLocation: ptr.To("location"),
				},
			},
			want: true,
		},
		{
			name: "Properties is nil",
			current: armtrafficmanager.Endpoint{
				Type: ptr.To(string(armtrafficmanager.EndpointTypeAzureEndpoints)),
			},
		},
		{
			name: "Properties.TargetResourceID is nil",
			current: armtrafficmanager.Endpoint{
				Type:       ptr.To(string(armtrafficmanager.EndpointTypeAzureEndpoints)),
				Properties: &armtrafficmanager.EndpointProperties{},
			},
		},
		{
			name: "Properties.Weight is nil",
			current: armtrafficmanager.Endpoint{
				Type: ptr.To(string(armtrafficmanager.EndpointTypeAzureEndpoints)),
				Properties: &armtrafficmanager.EndpointProperties{
					TargetResourceID: ptr.To("resourceID"),
				},
			},
		},
		{
			name: "Properties.EndpointStatus is nil",
			current: armtrafficmanager.Endpoint{
				Type: ptr.To(string(armtrafficmanager.EndpointTypeAzureEndpoints)),
				Properties: &armtrafficmanager.EndpointProperties{
					TargetResourceID: ptr.To("resourceID"),
					Weight:           ptr.To(int64(100)),
				},
			},
		},
		{
			name: "Properties.TargetResourceID is different",
			current: armtrafficmanager.Endpoint{
				Type: ptr.To(string(armtrafficmanager.EndpointTypeAzureEndpoints)),
				Properties: &armtrafficmanager.EndpointProperties{
					TargetResourceID: ptr.To("invalid-resourceID"),
					EndpointStatus:   ptr.To(armtrafficmanager.EndpointStatusEnabled),
					Weight:           ptr.To(int64(100)),
				},
			},
		},
		{
			name: "Properties.Weight is different",
			current: armtrafficmanager.Endpoint{
				Type: ptr.To(string(armtrafficmanager.EndpointTypeAzureEndpoints)),
				Properties: &armtrafficmanager.EndpointProperties{
					TargetResourceID: ptr.To("invalid-resourceID"),
					EndpointStatus:   ptr.To(armtrafficmanager.EndpointStatusEnabled),
					Weight:           ptr.To(int64(10)),
				},
			},
		},
		{
			name: "Properties.EndpointStatus is different",
			current: armtrafficmanager.Endpoint{
				Type: ptr.To(string(armtrafficmanager.EndpointTypeAzureEndpoints)),
				Properties: &armtrafficmanager.EndpointProperties{
					TargetResourceID: ptr.To("resourceID"),
					EndpointStatus:   ptr.To(armtrafficmanager.EndpointStatusDisabled),
					Weight:           ptr.To(int64(100)),
				},
			},
		},
	}
	desired := armtrafficmanager.Endpoint{
		Type: ptr.To(string(armtrafficmanager.EndpointTypeAzureEndpoints)),
		Properties: &armtrafficmanager.EndpointProperties{
			TargetResourceID: ptr.To("resourceID"),
			EndpointStatus:   ptr.To(armtrafficmanager.EndpointStatusEnabled),
			Weight:           ptr.To(int64(100)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := equalAzureTrafficManagerEndpoint(tt.current, desired); got != tt.want {
				t.Errorf("equalAzureTrafficManagerEndpoint() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestShouldHandleServiceImportUpateEvent(t *testing.T) {
	tests := []struct {
		name string
		old  *fleetnetv1alpha1.ServiceImport
		new  *fleetnetv1alpha1.ServiceImport
		want bool
	}{
		{
			name: "clusters are the same",
			old: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "cluster1"},
						{Cluster: "cluster2"},
					},
				},
			},
			new: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "cluster1"},
						{Cluster: "cluster2"},
					},
				},
			},
			want: false,
		},
		{
			name: "clusters are different",
			old: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "cluster1"},
					},
				},
			},
			new: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "cluster1"},
						{Cluster: "cluster2"},
					},
				},
			},
			want: true,
		},
		{
			name: "empty clusters in both",
			old: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: []fleetnetv1alpha1.ClusterStatus{},
				},
			},
			new: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: []fleetnetv1alpha1.ClusterStatus{},
				},
			},
			want: false,
		},
		{
			name: "nil clusters in old, empty in new",
			old: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: nil,
				},
			},
			new: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: []fleetnetv1alpha1.ClusterStatus{},
				},
			},
			want: false,
		},
		{
			name: "same clusters but different order",
			old: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "cluster1"},
						{Cluster: "cluster2"},
					},
				},
			},
			new: &fleetnetv1alpha1.ServiceImport{
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "cluster2"},
						{Cluster: "cluster1"},
					},
				},
			},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldHandleServiceImportUpateEvent(tt.old, tt.new); got != tt.want {
				t.Errorf("shouldHandleServiceImportUpateEvent() = %v, want %v", got, tt.want)
			}
		})
	}
}
func TestShouldHandleTrafficManagerProfileUpdateEvent(t *testing.T) {
	tests := []struct {
		name string
		old  *fleetnetv1beta1.TrafficManagerProfile
		new  *fleetnetv1beta1.TrafficManagerProfile
		want bool
	}{
		{
			name: "both profiles have no conditions",
			old: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{},
				},
			},
			new: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{},
				},
			},
			want: false,
		},
		{
			name: "old profile has no programmed condition, new profile has programmed condition",
			old: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{},
				},
			},
			new: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionTrue,
							Reason: "Programmed",
						},
					},
				},
			},
			want: true,
		},
		{
			name: "old profile has programmed condition, new profile has no programmed condition",
			old: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionTrue,
							Reason: "Programmed",
						},
					},
				},
			},
			new: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{},
				},
			},
			want: true,
		},
		{
			name: "same programmed condition status and reason",
			old: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionTrue,
							Reason: "Programmed",
						},
					},
				},
			},
			new: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionTrue,
							Reason: "Programmed",
						},
					},
				},
			},
			want: false,
		},
		{
			name: "different programmed condition status",
			old: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionFalse,
							Reason: "Invalid",
						},
					},
				},
			},
			new: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionTrue,
							Reason: "Programmed",
						},
					},
				},
			},
			want: true,
		},
		{
			name: "same status but different reason - should not requeue",
			old: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionTrue,
							Reason: "Programmed",
						},
					},
				},
			},
			new: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionTrue,
							Reason: "Updated",
						},
					},
				},
			},
			want: false,
		},
		{
			name: "different condition types - should not requeue",
			old: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   "SomeOtherCondition",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
					},
				},
			},
			new: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   "AnotherCondition",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
					},
				},
			},
			want: false,
		},
		{
			name: "condition status changes from unknown to true",
			old: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionUnknown,
							Reason: "Pending",
						},
					},
				},
			},
			new: &fleetnetv1beta1.TrafficManagerProfile{
				Status: fleetnetv1beta1.TrafficManagerProfileStatus{
					Conditions: []metav1.Condition{
						{
							Type:   string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
							Status: metav1.ConditionTrue,
							Reason: "Programmed",
						},
					},
				},
			},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldHandleTrafficManagerProfileUpdateEvent(tt.old, tt.new); got != tt.want {
				t.Errorf("shouldHandleTrafficManagerProfileUpdateEvent() = %v, want %v", got, tt.want)
			}
		})
	}
}
func TestShouldHandleInternalServiceExportUpdateEvent(t *testing.T) {
	tests := []struct {
		name string
		old  *fleetnetv1alpha1.InternalServiceExport
		new  *fleetnetv1alpha1.InternalServiceExport
		want bool
	}{
		{
			name: "specs are the same",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
					Weight:                 ptr.To(int64(100)),
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       "cluster-1",
						Kind:            "Service",
						Namespace:       "default",
						Name:            "service-1",
						NamespacedName:  "default/service-1",
						ResourceVersion: "123",
						Generation:      1,
						UID:             "uid-1",
					},
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
					Weight:                 ptr.To(int64(100)),
					ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
						ClusterID:       "cluster-1",
						Kind:            "Service",
						Namespace:       "default",
						Name:            "service-1",
						NamespacedName:  "default/service-1",
						ResourceVersion: "123",
						Generation:      1,
						UID:             "uid-1",
					},
				},
			},
			want: false,
		},
		{
			name: "processed conflict condition generation changed",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{{
						Type:               string(fleetnetv1beta1.ServiceExportConflict),
						Status:             metav1.ConditionFalse,
						ObservedGeneration: 1,
						Reason:             "NoConflictFound",
					}},
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Status: fleetnetv1alpha1.InternalServiceExportStatus{
					Conditions: []metav1.Condition{{
						Type:               string(fleetnetv1beta1.ServiceExportConflict),
						Status:             metav1.ConditionFalse,
						ObservedGeneration: 2,
						Reason:             "NoConflictFound",
					}},
				},
			},
			want: true,
		},
		{
			name: "service type changed",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeClusterIP,
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			want: true,
		},
		{
			name: "public IP resource ID changed",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-2"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			want: true,
		},
		{
			name: "DNS label configuration changed",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   false,
					IsInternalLoadBalancer: false,
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			want: true,
		},
		{
			name: "internal load balancer flag changed",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: true,
				},
			},
			want: true,
		},
		{
			name: "weight changed",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
					Weight:                 ptr.To(int64(100)),
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
					Weight:                 ptr.To(int64(200)),
				},
			},
			want: true,
		},
		{
			name: "weight changed from nil to value",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
					Weight:                 nil,
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
					Weight:                 ptr.To(int64(100)),
				},
			},
			want: true,
		},
		{
			name: "public IP resource ID changed from nil to value",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     nil,
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			want: true,
		},
		{
			name: "public IP resource ID changed from value to nil",
			old: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     ptr.To("resource-id-1"),
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{
					Type:                   corev1.ServiceTypeLoadBalancer,
					PublicIPResourceID:     nil,
					IsDNSLabelConfigured:   true,
					IsInternalLoadBalancer: false,
				},
			},
			want: true,
		},
		{
			name: "export started deleting",
			old:  &fleetnetv1alpha1.InternalServiceExport{},
			new: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{DeletionTimestamp: ptr.To(metav1.Now())},
			},
			want: true,
		},
		{
			name: "export finalizer added",
			old:  &fleetnetv1alpha1.InternalServiceExport{},
			new: &fleetnetv1alpha1.InternalServiceExport{
				ObjectMeta: metav1.ObjectMeta{Finalizers: []string{objectmeta.InternalServiceExportFinalizer}},
			},
			want: true,
		},
		{
			name: "export ports changed",
			old:  &fleetnetv1alpha1.InternalServiceExport{},
			new: &fleetnetv1alpha1.InternalServiceExport{
				Spec: fleetnetv1alpha1.InternalServiceExportSpec{Ports: []fleetnetv1alpha1.ServicePort{{Port: 80}}},
			},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldHandleInternalServiceExportUpdateEvent(tt.old, tt.new); got != tt.want {
				t.Errorf("shouldHandleInternalServiceExportUpdateEvent() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidateAndProcessServiceImportForBackendIneligibleCluster(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := fleetnetv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add alpha API scheme: %v", err)
	}
	if err := fleetnetv1beta1.AddToScheme(scheme); err != nil {
		t.Fatalf("add beta API scheme: %v", err)
	}
	for _, tc := range []struct {
		name        string
		withPending bool
	}{
		{name: "confirmed ineligible cluster does not block healthy peers"},
		{name: "pending candidate waits instead of marking the cluster invalid", withPending: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			serviceImport := &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{Namespace: "work", Name: "service"},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports:    []fleetnetv1alpha1.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}},
					Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: "member-1"}, {Cluster: "member-2"}},
				},
			}
			backend := &fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{Namespace: "work", Name: "backend", UID: types.UID("backend-uid")},
				Spec: fleetnetv1beta1.TrafficManagerBackendSpec{
					Backend: fleetnetv1beta1.TrafficManagerBackendRef{Name: "service"},
					Weight:  ptr.To(int64(100)),
				},
			}
			conflicted := eligibleTrafficManagerExportForTest("conflicted")
			conflicted.Namespace = "fleet-member-member-2"
			conflicted.Status.Conditions[0].Status = metav1.ConditionTrue
			objs := []client.Object{serviceImport, backend, eligibleTrafficManagerExportForTest("healthy"), conflicted}
			if tc.withPending {
				// A weight update leaves the working export's condition one generation behind.
				pending := eligibleTrafficManagerExportForTest("pending")
				pending.Namespace = "fleet-member-member-2"
				pending.Generation = 2
				objs = append(objs, pending)
			}
			fakeClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(backend).
				WithIndex(&fleetnetv1alpha1.InternalServiceExport{}, exportedServiceFieldNamespacedName, internalServiceExportIndexerFunc).
				WithObjects(objs...).
				Build()

			desired, invalid, err := (&Reconciler{Client: fakeClient}).validateAndProcessServiceImportForBackend(context.Background(), backend, serviceImport)
			if err != nil {
				t.Fatalf("validateAndProcessServiceImportForBackend() error = %v", err)
			}
			if tc.withPending {
				if desired != nil || invalid != nil {
					t.Fatalf("desired endpoints = %v, invalid services = %v, want to wait for the pending candidate", desired, invalid)
				}
				return
			}
			if len(desired) != 1 {
				t.Fatalf("desired endpoints = %v, want the healthy cluster's endpoint", desired)
			}
			if err := invalid["member-2"]; err == nil || !strings.Contains(err.Error(), "in conflict") {
				t.Fatalf("invalid service error = %v, want a conflict error for member-2", err)
			}
		})
	}
}
