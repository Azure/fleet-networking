/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package endpointsliceexport

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	fleetnetv1beta1 "go.goms.io/fleet-networking/api/v1beta1"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
)

const (
	hubNSForMemberA         = "fleet-member-bravelion"
	clusterIDForMemberA     = "bravelion"
	hubNSForMemberB         = "fleet-member-highflyingcat"
	clusterIDForMemberB     = "highflyingcat"
	hubNSForMemberC         = "fleet-member-singingbutterfly"
	clusterIDForMemberC     = "singingbutterfly"
	memberUserNS            = "work"
	svcName                 = "app"
	endpointSliceName       = "app-endpointslice"
	endpointSliceExportName = "work-app-endpointslice-1a2bc"
	ipAddr                  = "1.2.3.4"
	altIPAddr               = "2.3.4.5"
	hubNSForMemberAtk       = "fleet-member-atk"
	endpointSliceExportUID  = "export-uid-a"
)

var (
	endpointSliceExportKey = types.NamespacedName{Namespace: hubNSForMemberA, Name: endpointSliceExportName}

	httpPortName        = "http"
	httpPort            = int32(80)
	httpPortProtocol    = corev1.ProtocolTCP
	httpPortAppProtocol = "www"
	tcpPortName         = "tcp"
	tcpPort             = int32(81)
	tcpPortProtocol     = corev1.ProtocolTCP
	tcpPortAppProtocol  = "example.com/custom"

	ignoredObjectMetaFields = cmpopts.IgnoreFields(metav1.ObjectMeta{}, "ResourceVersion")
)

// ipv4EndpointSliceExport returns an IPv4 EndpointSliceExport.
func ipv4EndpointSliceExport() *fleetnetv1alpha1.EndpointSliceExport {
	return &fleetnetv1alpha1.EndpointSliceExport{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  hubNSForMemberA,
			Name:       endpointSliceExportName,
			UID:        endpointSliceExportUID,
			Finalizers: []string{endpointSliceExportCleanupFinalizer},
		},
		Spec: fleetnetv1alpha1.EndpointSliceExportSpec{
			AddressType: discoveryv1.AddressTypeIPv4,
			Endpoints: []fleetnetv1alpha1.Endpoint{
				{
					Addresses: []string{ipAddr},
				},
				{
					Addresses: []string{altIPAddr},
				},
			},
			Ports: []discoveryv1.EndpointPort{
				{
					Name:        &httpPortName,
					Protocol:    &httpPortProtocol,
					Port:        &httpPort,
					AppProtocol: &httpPortAppProtocol,
				},
				{
					Name:        &tcpPortName,
					Protocol:    &tcpPortProtocol,
					Port:        &tcpPort,
					AppProtocol: &tcpPortAppProtocol,
				},
			},
			EndpointSliceReference: fleetnetv1alpha1.ExportedObjectReference{
				ClusterID:       hubNSForMemberA,
				Kind:            "EndpointSlice",
				Namespace:       memberUserNS,
				Name:            endpointSliceName,
				ResourceVersion: "0",
				Generation:      1,
				UID:             "00000000-0000-0000-0000-000000000000",
				ExportedSince:   metav1.NewTime(time.Now().Round(time.Second)),
			},
			OwnerServiceReference: fleetnetv1alpha1.OwnerServiceReference{
				Namespace:      memberUserNS,
				Name:           svcName,
				NamespacedName: fmt.Sprintf("%s/%s", memberUserNS, svcName),
			},
		},
	}
}

// sourcedEndpointSliceImport returns an EndpointSliceImport in the given namespace with the given source record.
func sourcedEndpointSliceImport(ns, srcNS, srcName, srcUID string, spec fleetnetv1alpha1.EndpointSliceExportSpec) *fleetnetv1alpha1.EndpointSliceImport {
	return &fleetnetv1alpha1.EndpointSliceImport{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: ns,
			Name:      endpointSliceExportName,
			UID:       types.UID("import-uid-" + ns),
			Annotations: map[string]string{
				endpointSliceImportSourceNamespaceAnnotation: srcNS,
				endpointSliceImportSourceNameAnnotation:      srcName,
				endpointSliceImportSourceUIDAnnotation:       srcUID,
			},
		},
		Spec: *spec.DeepCopy(),
	}
}

// ownedEndpointSliceImport returns an EndpointSliceImport distributed from the given EndpointSliceExport.
func ownedEndpointSliceImport(ns string, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) *fleetnetv1alpha1.EndpointSliceImport {
	return sourcedEndpointSliceImport(ns, endpointSliceExport.Namespace, endpointSliceExport.Name, string(endpointSliceExport.UID), endpointSliceExport.Spec)
}

// legacyEndpointSliceImport returns an EndpointSliceImport without a source record.
func legacyEndpointSliceImport(ns string, spec fleetnetv1alpha1.EndpointSliceExportSpec) *fleetnetv1alpha1.EndpointSliceImport {
	endpointSliceImport := sourcedEndpointSliceImport(ns, "", "", "", spec)
	endpointSliceImport.Annotations = nil
	return endpointSliceImport
}

// TestMain bootstraps the test environment.
func TestMain(m *testing.M) {
	// Add custom APIs to the runtime scheme.
	if err := fleetnetv1alpha1.AddToScheme(scheme.Scheme); err != nil {
		log.Fatalf("failed to add custom APIs to the runtime scheme: %v", err)
	}

	os.Exit(m.Run())
}

// TestWithdrawAllEndpointSliceImports tests the Reconciler.withdrawAllEndpointSliceImports method.
func TestWithdrawAllEndpointSliceImports(t *testing.T) {
	endpointSliceExport := ipv4EndpointSliceExport()
	endpointSliceExportSpec := endpointSliceExport.Spec

	testCases := []struct {
		name                     string
		endpointSliceExport      *fleetnetv1alpha1.EndpointSliceExport
		endpointSliceImports     []*fleetnetv1alpha1.EndpointSliceImport
		wantRemainingImportNames []string
	}{
		{
			name:                "should withdraw all endpointslices distributed",
			endpointSliceExport: ipv4EndpointSliceExport(),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{
				ownedEndpointSliceImport(hubNSForMemberB, endpointSliceExport),
				ownedEndpointSliceImport(hubNSForMemberC, endpointSliceExport),
			},
		},
		{
			name:                "should withdraw all endpointslices distributed (no distributed endpointslices)",
			endpointSliceExport: ipv4EndpointSliceExport(),
		},
		{
			name:                "should withdraw endpointslices distributed from an earlier incarnation (stale UID)",
			endpointSliceExport: ipv4EndpointSliceExport(),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{
				sourcedEndpointSliceImport(hubNSForMemberB, hubNSForMemberA, endpointSliceExportName, "old-uid", endpointSliceExportSpec),
			},
		},
		{
			name:                "should not withdraw endpointslices distributed from another export with the same name",
			endpointSliceExport: ipv4EndpointSliceExport(),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{
				ownedEndpointSliceImport(hubNSForMemberB, endpointSliceExport),
				sourcedEndpointSliceImport(hubNSForMemberC, hubNSForMemberAtk, endpointSliceExportName, "atk-uid", endpointSliceExportSpec),
			},
			wantRemainingImportNames: []string{hubNSForMemberC},
		},
		{
			name:                "should not withdraw endpointslices without a source record",
			endpointSliceExport: ipv4EndpointSliceExport(),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{
				legacyEndpointSliceImport(hubNSForMemberB, endpointSliceExportSpec),
			},
			wantRemainingImportNames: []string{hubNSForMemberB},
		},
	}

	ctx := context.Background()

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fakeHubClientBuilder := fake.NewClientBuilder().
				WithScheme(scheme.Scheme).
				// Set up indexes on the fake client.
				WithIndex(&fleetnetv1alpha1.EndpointSliceExport{}, endpointSliceExportOwnerSvcNamespacedNameFieldKey, endpointSliceExportIndexerFunc).
				WithIndex(&fleetnetv1alpha1.EndpointSliceImport{}, endpointSliceImportNameFieldKey, endpointSliceImportIndexerFunc).
				WithObjects(tc.endpointSliceExport)
			for idx := range tc.endpointSliceImports {
				fakeHubClientBuilder = fakeHubClientBuilder.WithObjects(tc.endpointSliceImports[idx])
			}
			fakeHubClient := fakeHubClientBuilder.Build()
			reconciler := Reconciler{
				HubClient: fakeHubClient,
			}

			if err := reconciler.withdrawAllEndpointSliceImports(ctx, tc.endpointSliceExport); err != nil {
				t.Fatalf("withdrawAllEndpointSliceImports(%+v), got %v, want no error", tc.endpointSliceExport, err)
			}

			endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
			if err := fakeHubClient.List(ctx, endpointSliceImportList); err != nil {
				t.Fatalf("endpointSliceImport List(), got %v, want no error", err)
			}

			gotRemaining := []string{}
			for _, endpointSliceImport := range endpointSliceImportList.Items {
				gotRemaining = append(gotRemaining, endpointSliceImport.Namespace)
			}
			if diff := cmp.Diff(gotRemaining, tc.wantRemainingImportNames, cmpopts.EquateEmpty(), cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
				t.Fatalf("remaining endpointSliceImports mismatch (-got, +want)\n%s", diff)
			}

			endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
			if err := fakeHubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
				t.Fatalf("endpointSliceExport Get(%+v), got %v, want no error", endpointSliceExportKey, err)
			}

			if len(endpointSliceExport.Finalizers) != 0 {
				t.Fatalf("endpointSliceExport.Finalizers, got %v, want empty list", endpointSliceExport.Finalizers)
			}
		})
	}
}

// TestRemoveEndpointSliceExportCleanupFinalizer tests the Reconciler.removeEndpointSliceExportCleanupFinalizer method.
func TestRemoveEndpointSliceExportCleanupFinalizer(t *testing.T) {
	testCases := []struct {
		name                string
		endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
	}{
		{
			name:                "should remove cleanup finalizer",
			endpointSliceExport: ipv4EndpointSliceExport(),
		},
	}

	ctx := context.Background()

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fakeHubClient := fake.NewClientBuilder().
				WithScheme(scheme.Scheme).
				WithObjects(tc.endpointSliceExport).
				Build()
			reconciler := Reconciler{
				HubClient: fakeHubClient,
			}

			if err := reconciler.removeEndpointSliceExportCleanupFinalizer(ctx, tc.endpointSliceExport); err != nil {
				t.Fatalf("removeEndpointSliceExportCleanupFinalizer(%+v), got %v, want no error", tc.endpointSliceExport, err)
			}

			endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
			if err := fakeHubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
				t.Fatalf("endpointSliceExport Get(%+v), got %v, want no error", endpointSliceExportKey, err)
			}

			if len(endpointSliceExport.Finalizers) != 0 {
				t.Fatalf("endpointSliceExport finalizers, got %+v, want empty list", endpointSliceExport.Finalizers)
			}
		})
	}
}

// TestAddEndpointSliceExportCleanupFinalizer tests the Reconciler.addEndpointSliceExportCleanupFinalizer method.
func TestAddEndpointSliceExportCleanupFinalizer(t *testing.T) {
	endpointSliceExport := ipv4EndpointSliceExport()
	endpointSliceExport.Finalizers = []string{}

	testCases := []struct {
		name                string
		endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport
	}{}

	ctx := context.Background()

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fakeHubClient := fake.NewClientBuilder().
				WithScheme(scheme.Scheme).
				WithObjects(tc.endpointSliceExport).
				Build()
			reconciler := Reconciler{
				HubClient: fakeHubClient,
			}

			if err := reconciler.addEndpointSliceExportCleanupFinalizer(ctx, tc.endpointSliceExport); err != nil {
				t.Fatalf("addEndpointSliceExportCleanupFinalizer(%+v), got %v, want no error", tc.endpointSliceExport, err)
			}

			endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
			if err := fakeHubClient.Get(ctx, endpointSliceExportKey, endpointSliceExport); err != nil {
				t.Fatalf("endpointSliceExport Get(%+v), got %v, want no error", endpointSliceExportKey, err)
			}

			if !cmp.Equal(endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer}) {
				t.Fatalf("endpointSliceExport finalizers, got %+v, want %+v",
					endpointSliceExport.Finalizers, []string{endpointSliceExportCleanupFinalizer})
			}
		})
	}
}

// TestScanForEndpointSliceImports tests the Reconciler.scanForEndpointSliceImports method.
func TestScanForEndpointSliceImports(t *testing.T) {
	endpointSliceExport := ipv4EndpointSliceExport()
	spec := endpointSliceExport.Spec
	newImport := func(ns string) *fleetnetv1alpha1.EndpointSliceImport {
		return &fleetnetv1alpha1.EndpointSliceImport{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns,
				Name:      endpointSliceExportName,
			},
		}
	}
	inUseBy := func(namespaces ...string) *fleetnetv1alpha1.ServiceInUseBy {
		svcInUseBy := &fleetnetv1alpha1.ServiceInUseBy{
			MemberClusters: map[fleetnetv1alpha1.ClusterNamespace]fleetnetv1alpha1.ClusterID{},
		}
		for _, ns := range namespaces {
			svcInUseBy.MemberClusters[fleetnetv1alpha1.ClusterNamespace(ns)] = fleetnetv1alpha1.ClusterID(ns)
		}
		return svcInUseBy
	}
	staleImportB := sourcedEndpointSliceImport(hubNSForMemberB, hubNSForMemberA, endpointSliceExportName, "old-uid", spec)
	foreignImportB := sourcedEndpointSliceImport(hubNSForMemberB, hubNSForMemberC, endpointSliceExportName, "uid-c", spec)
	legacyImportB := legacyEndpointSliceImport(hubNSForMemberB, spec)

	testCases := []struct {
		name                 string
		svcInUseBy           *fleetnetv1alpha1.ServiceInUseBy
		endpointSliceImports []*fleetnetv1alpha1.EndpointSliceImport
		wantToWithdraw       []*fleetnetv1alpha1.EndpointSliceImport
		wantToCreateOrUpdate []*fleetnetv1alpha1.EndpointSliceImport
		wantConflicted       []*fleetnetv1alpha1.EndpointSliceImport
	}{
		{
			name:                 "should withdraw endpointsliceimports",
			svcInUseBy:           &fleetnetv1alpha1.ServiceInUseBy{},
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{ownedEndpointSliceImport(hubNSForMemberB, endpointSliceExport)},
			wantToWithdraw:       []*fleetnetv1alpha1.EndpointSliceImport{ownedEndpointSliceImport(hubNSForMemberB, endpointSliceExport)},
		},
		{
			name:                 "should update endpointsliceimports",
			svcInUseBy:           inUseBy(hubNSForMemberB),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{ownedEndpointSliceImport(hubNSForMemberB, endpointSliceExport)},
			wantToCreateOrUpdate: []*fleetnetv1alpha1.EndpointSliceImport{ownedEndpointSliceImport(hubNSForMemberB, endpointSliceExport)},
		},
		{
			name:                 "should create endpointsliceimports",
			svcInUseBy:           inUseBy(hubNSForMemberB),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{},
			wantToCreateOrUpdate: []*fleetnetv1alpha1.EndpointSliceImport{newImport(hubNSForMemberB)},
		},
		{
			name:       "should delete, create and update endpointsliceimports",
			svcInUseBy: inUseBy(hubNSForMemberB, hubNSForMemberC),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{
				ownedEndpointSliceImport(hubNSForMemberA, endpointSliceExport),
				ownedEndpointSliceImport(hubNSForMemberB, endpointSliceExport),
			},
			wantToCreateOrUpdate: []*fleetnetv1alpha1.EndpointSliceImport{
				ownedEndpointSliceImport(hubNSForMemberB, endpointSliceExport),
				newImport(hubNSForMemberC),
			},
			wantToWithdraw: []*fleetnetv1alpha1.EndpointSliceImport{ownedEndpointSliceImport(hubNSForMemberA, endpointSliceExport)},
		},
		{
			name:                 "should take over endpointsliceimports from an earlier incarnation (stale UID)",
			svcInUseBy:           inUseBy(hubNSForMemberB),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{staleImportB},
			wantToCreateOrUpdate: []*fleetnetv1alpha1.EndpointSliceImport{staleImportB},
		},
		{
			name:                 "should withdraw endpointsliceimports from an earlier incarnation (stale UID)",
			svcInUseBy:           &fleetnetv1alpha1.ServiceInUseBy{},
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{staleImportB},
			wantToWithdraw:       []*fleetnetv1alpha1.EndpointSliceImport{staleImportB},
		},
		{
			name:                 "should not touch endpointsliceimports from another export (requested)",
			svcInUseBy:           inUseBy(hubNSForMemberB),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{foreignImportB},
			wantConflicted:       []*fleetnetv1alpha1.EndpointSliceImport{foreignImportB},
		},
		{
			name:                 "should not touch endpointsliceimports from another export (not requested)",
			svcInUseBy:           &fleetnetv1alpha1.ServiceInUseBy{},
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{foreignImportB},
			wantConflicted:       []*fleetnetv1alpha1.EndpointSliceImport{foreignImportB},
		},
		{
			name:                 "should consider requested legacy endpointsliceimports for adoption",
			svcInUseBy:           inUseBy(hubNSForMemberB, hubNSForMemberC),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{legacyImportB},
			wantToCreateOrUpdate: []*fleetnetv1alpha1.EndpointSliceImport{legacyImportB, newImport(hubNSForMemberC)},
		},
		{
			name:                 "should not withdraw legacy endpointsliceimports when no longer requested",
			svcInUseBy:           inUseBy(hubNSForMemberC),
			endpointSliceImports: []*fleetnetv1alpha1.EndpointSliceImport{legacyImportB},
			wantToCreateOrUpdate: []*fleetnetv1alpha1.EndpointSliceImport{newImport(hubNSForMemberC)},
			wantConflicted:       []*fleetnetv1alpha1.EndpointSliceImport{legacyImportB},
		},
	}

	ctx := context.Background()

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fakeHubClientBuilder := fake.NewClientBuilder().
				WithScheme(scheme.Scheme).
				WithIndex(&fleetnetv1alpha1.EndpointSliceExport{}, endpointSliceExportOwnerSvcNamespacedNameFieldKey, endpointSliceExportIndexerFunc).
				WithIndex(&fleetnetv1alpha1.EndpointSliceImport{}, endpointSliceImportNameFieldKey, endpointSliceImportIndexerFunc).
				WithObjects(endpointSliceExport.DeepCopy())
			for idx := range tc.endpointSliceImports {
				fakeHubClientBuilder = fakeHubClientBuilder.WithObjects(tc.endpointSliceImports[idx].DeepCopy())
			}
			fakeHubClient := fakeHubClientBuilder.Build()
			reconciler := Reconciler{
				HubClient: fakeHubClient,
			}

			toWithdraw, toCreateOrUpdate, conflicted, err := reconciler.scanForEndpointSliceImports(ctx, endpointSliceExport, tc.svcInUseBy)
			if err != nil {
				t.Fatalf("scanForEndpointSliceImports(%+v, %v), got %v, want no error", endpointSliceExport, tc.svcInUseBy, err)
			}

			sortByNS := cmpopts.SortSlices(func(a, b *fleetnetv1alpha1.EndpointSliceImport) bool { return a.Namespace < b.Namespace })
			if diff := cmp.Diff(toWithdraw, tc.wantToWithdraw, ignoredObjectMetaFields, sortByNS); diff != "" {
				t.Fatalf("endpointSliceImportsToWithdraw mismatch (-got, +want)\n%s", diff)
			}

			if diff := cmp.Diff(toCreateOrUpdate, tc.wantToCreateOrUpdate, ignoredObjectMetaFields, sortByNS); diff != "" {
				t.Fatalf("endpointSliceImportsToCreateOrUpdate, mismatch (-got, +want)\n%s", diff)
			}

			if diff := cmp.Diff(conflicted, tc.wantConflicted, ignoredObjectMetaFields, sortByNS); diff != "" {
				t.Fatalf("conflictedEndpointSliceImports, mismatch (-got, +want)\n%s", diff)
			}
		})
	}
}

func ownershipTestExport(ns, uid, addr string) *fleetnetv1alpha1.EndpointSliceExport {
	endpointSliceExport := ipv4EndpointSliceExport()
	endpointSliceExport.Namespace = ns
	endpointSliceExport.UID = types.UID(uid)
	endpointSliceExport.Spec.Endpoints = []fleetnetv1alpha1.Endpoint{{Addresses: []string{addr}}}
	return endpointSliceExport
}

func ownershipTestServiceImport(t *testing.T) *fleetnetv1alpha1.ServiceImport {
	t.Helper()
	data, err := json.Marshal(fleetnetv1alpha1.ServiceInUseBy{
		MemberClusters: map[fleetnetv1alpha1.ClusterNamespace]fleetnetv1alpha1.ClusterID{
			hubNSForMemberB: clusterIDForMemberB,
		},
	})
	if err != nil {
		t.Fatalf("failed to marshal ServiceInUseBy: %v", err)
	}
	return &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   memberUserNS,
			Name:        svcName,
			Annotations: map[string]string{objectmeta.ServiceImportAnnotationServiceInUseBy: string(data)},
		},
		Status: fleetnetv1alpha1.ServiceImportStatus{
			Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: clusterIDForMemberC}},
			Ports: []fleetnetv1alpha1.ServicePort{{
				Name:     "http",
				Protocol: corev1.ProtocolTCP,
				Port:     httpPort,
			}},
		},
	}
}

func ownershipTestInternalServiceExport(endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) *fleetnetv1alpha1.InternalServiceExport {
	return &fleetnetv1alpha1.InternalServiceExport{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  endpointSliceExport.Namespace,
			Name:       "work-app",
			Finalizers: []string{objectmeta.InternalServiceExportFinalizer},
			Generation: 1,
		},
		Spec: fleetnetv1alpha1.InternalServiceExportSpec{
			Ports: []fleetnetv1alpha1.ServicePort{{
				Name:     "http",
				Protocol: corev1.ProtocolTCP,
				Port:     httpPort,
			}},
			ServiceReference: fleetnetv1alpha1.ExportedObjectReference{
				Namespace:      memberUserNS,
				Name:           svcName,
				NamespacedName: memberUserNS + "/" + svcName,
			},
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

func newOwnershipTestReconciler(t *testing.T, serviceImport *fleetnetv1alpha1.ServiceImport, excludedExportNamespaces map[string]bool, objs ...client.Object) (*Reconciler, client.Client) {
	t.Helper()
	allObjects := append([]client.Object{}, objs...)
	for _, obj := range objs {
		endpointSliceExport, ok := obj.(*fleetnetv1alpha1.EndpointSliceExport)
		if !ok || excludedExportNamespaces[endpointSliceExport.Namespace] ||
			endpointSliceExport.Spec.OwnerServiceReference.Namespace != memberUserNS ||
			endpointSliceExport.Spec.OwnerServiceReference.Name != svcName {
			continue
		}
		allObjects = append(allObjects, ownershipTestInternalServiceExport(endpointSliceExport))
	}
	allObjects = append(allObjects, serviceImport)
	fakeHubClient := fake.NewClientBuilder().
		WithScheme(scheme.Scheme).
		WithStatusSubresource(&fleetnetv1alpha1.ServiceImport{}).
		WithIndex(&fleetnetv1alpha1.EndpointSliceExport{}, "metadata.name", func(o client.Object) []string {
			return []string{o.GetName()}
		}).
		WithIndex(&fleetnetv1alpha1.EndpointSliceExport{}, endpointSliceExportOwnerSvcNamespacedNameFieldKey, endpointSliceExportIndexerFunc).
		WithIndex(&fleetnetv1alpha1.EndpointSliceImport{}, endpointSliceImportNameFieldKey, endpointSliceImportIndexerFunc).
		WithObjects(allObjects...).
		Build()
	return &Reconciler{HubClient: fakeHubClient, hubAPIReader: fakeHubClient}, fakeHubClient
}

func reconcileOwnershipTestExport(t *testing.T, r *Reconciler, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) ctrl.Result {
	t.Helper()
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: endpointSliceExport.Namespace, Name: endpointSliceExport.Name}})
	if err != nil {
		t.Fatalf("Reconcile(%s/%s), got %v, want no error", endpointSliceExport.Namespace, endpointSliceExport.Name, err)
	}
	return res
}

func getOwnershipTestImport(t *testing.T, c client.Client, key types.NamespacedName) *fleetnetv1alpha1.EndpointSliceImport {
	t.Helper()
	endpointSliceImport := &fleetnetv1alpha1.EndpointSliceImport{}
	if err := c.Get(context.Background(), key, endpointSliceImport); err != nil {
		t.Fatalf("EndpointSliceImport Get(%v), got %v, want no error", key, err)
	}
	return endpointSliceImport
}

func wantEndpointSliceImportSource(t *testing.T, endpointSliceImport *fleetnetv1alpha1.EndpointSliceImport, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) {
	t.Helper()
	if got := matchEndpointSliceImportSource(endpointSliceImport, endpointSliceExport); got != sourceExact {
		t.Fatalf("EndpointSliceImport source annotations %v, want source %s/%s (%s)",
			endpointSliceImport.Annotations, endpointSliceExport.Namespace, endpointSliceExport.Name, endpointSliceExport.UID)
	}
	if !cmp.Equal(endpointSliceImport.Spec, endpointSliceExport.Spec) {
		t.Fatalf("EndpointSliceImport spec mismatch (-got, +want)\n%s", cmp.Diff(endpointSliceImport.Spec, endpointSliceExport.Spec))
	}
}

// TestReconcileEndpointSliceImportOwnership tests that the Reconciler only updates and withdraws
// EndpointSliceImports distributed from the reconciled EndpointSliceExport.
func TestReconcileEndpointSliceImportOwnership(t *testing.T) {
	importBKey := types.NamespacedName{Namespace: hubNSForMemberB, Name: endpointSliceExportName}
	exportFrom := ownershipTestExport
	svcImport := func() *fleetnetv1alpha1.ServiceImport { return ownershipTestServiceImport(t) }
	reconcile := reconcileOwnershipTestExport
	getImportB := func(t *testing.T, c client.Client) *fleetnetv1alpha1.EndpointSliceImport {
		return getOwnershipTestImport(t, c, importBKey)
	}
	wantSource := wantEndpointSliceImportSource
	newReconciler := func(objs ...client.Object) (*Reconciler, client.Client) {
		return newOwnershipTestReconciler(t, ownershipTestServiceImport(t), nil, objs...)
	}
	newReconcilerFor := func(serviceImport *fleetnetv1alpha1.ServiceImport, excludedExportNamespaces map[string]bool, objs ...client.Object) (*Reconciler, client.Client) {
		return newOwnershipTestReconciler(t, serviceImport, excludedExportNamespaces, objs...)
	}

	t.Run("unaccepted export cannot claim an absent import before the accepted exporter", func(t *testing.T) {
		exportC := exportFrom(hubNSForMemberC, "uid-c", ipAddr)
		exportAtk := exportFrom(hubNSForMemberAtk, "uid-atk", "6.6.6.6")
		r, c := newReconciler(exportC, exportAtk)

		reconcile(t, r, exportAtk)
		if err := c.Get(ctx, importBKey, &fleetnetv1alpha1.EndpointSliceImport{}); !errors.IsNotFound(err) {
			t.Fatalf("EndpointSliceImport Get(B), got %v, want NotFound", err)
		}
		reconcile(t, r, exportC)
		wantSource(t, getImportB(t, c), exportC)
	})

	t.Run("unaccepted export cannot update an existing import", func(t *testing.T) {
		exportAtk := exportFrom(hubNSForMemberAtk, "uid-atk", "6.6.6.6")
		existing := ownedEndpointSliceImport(hubNSForMemberB, exportAtk)
		existing.Spec.Endpoints = []fleetnetv1alpha1.Endpoint{{Addresses: []string{ipAddr}}}
		r, c := newReconciler(exportAtk, existing)
		before := getImportB(t, c)

		reconcile(t, r, exportAtk)
		if diff := cmp.Diff(before, getImportB(t, c)); diff != "" {
			t.Fatalf("unaccepted export modified import (-before, +after):\n%s", diff)
		}
	})

	t.Run("confirmed ineligible export withdraws only its own imports", func(t *testing.T) {
		exportC := exportFrom(hubNSForMemberC, "uid-c", ipAddr)
		owned := ownedEndpointSliceImport(hubNSForMemberB, exportC)
		legacy := legacyEndpointSliceImport(hubNSForMemberA, exportC.Spec)
		ineligible := svcImport()
		ineligible.Status.Clusters = []fleetnetv1alpha1.ClusterStatus{{Cluster: clusterIDForMemberA}}
		r, c := newReconcilerFor(ineligible, map[string]bool{hubNSForMemberC: true}, exportC, owned, legacy)

		reconcile(t, r, exportC)
		if err := c.Get(ctx, importBKey, &fleetnetv1alpha1.EndpointSliceImport{}); !errors.IsNotFound(err) {
			t.Fatalf("EndpointSliceImport Get(B), got %v, want NotFound", err)
		}
		getOwnershipTestImport(t, c, types.NamespacedName{Namespace: hubNSForMemberA, Name: endpointSliceExportName})
	})

	t.Run("removing the last service export withdraws only owned imports", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			stillExports bool
			staleCache   bool
		}{
			{name: "service export removed", stillExports: false},
			{name: "service export still present", stillExports: true},
			{name: "service export missing only from the cache", stillExports: true, staleCache: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				exportC := exportFrom(hubNSForMemberC, "uid-c", ipAddr)
				owned := ownedEndpointSliceImport(hubNSForMemberB, exportC)
				legacy := legacyEndpointSliceImport(hubNSForMemberA, exportC.Spec)
				unexported := svcImport()
				unexported.Status = fleetnetv1alpha1.ServiceImportStatus{}
				r, c := newReconcilerFor(unexported, map[string]bool{hubNSForMemberC: !tc.stillExports}, exportC, owned, legacy)
				if tc.staleCache {
					r.HubClient = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
						List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
							if _, ok := list.(*fleetnetv1alpha1.InternalServiceExportList); ok {
								return nil
							}
							return cl.List(ctx, list, opts...)
						},
					})
				}

				reconcile(t, r, exportC)
				err := c.Get(ctx, importBKey, &fleetnetv1alpha1.EndpointSliceImport{})
				if tc.stillExports && err != nil {
					t.Fatalf("EndpointSliceImport Get(B), got %v, want no error", err)
				}
				if !tc.stillExports && !errors.IsNotFound(err) {
					t.Fatalf("EndpointSliceImport Get(B), got %v, want NotFound", err)
				}
				getOwnershipTestImport(t, c, types.NamespacedName{Namespace: hubNSForMemberA, Name: endpointSliceExportName})
			})
		}
	})

	t.Run("export can distribute after its cluster is accepted", func(t *testing.T) {
		exportAtk := exportFrom(hubNSForMemberAtk, "uid-atk", "6.6.6.6")
		r, c := newReconciler(exportAtk)
		reconcile(t, r, exportAtk)

		svc := &fleetnetv1alpha1.ServiceImport{}
		svcKey := types.NamespacedName{Namespace: memberUserNS, Name: svcName}
		if err := c.Get(ctx, svcKey, svc); err != nil {
			t.Fatalf("ServiceImport Get(), got %v, want no error", err)
		}
		svc.Status.Clusters = append(svc.Status.Clusters, fleetnetv1alpha1.ClusterStatus{Cluster: "atk"})
		if err := c.Status().Update(ctx, svc); err != nil {
			t.Fatalf("ServiceImport Status Update(), got %v, want no error", err)
		}
		reconcile(t, r, exportAtk)
		wantSource(t, getImportB(t, c), exportAtk)
	})

	t.Run("unaccepted export cannot adopt a legacy import", func(t *testing.T) {
		exportAtk := exportFrom(hubNSForMemberAtk, "uid-atk", "6.6.6.6")
		existing := legacyEndpointSliceImport(hubNSForMemberB, exportAtk.Spec)
		r, c := newReconciler(exportAtk, existing)
		before := getImportB(t, c)

		reconcile(t, r, exportAtk)
		if diff := cmp.Diff(before, getImportB(t, c)); diff != "" {
			t.Fatalf("unaccepted export adopted import (-before, +after):\n%s", diff)
		}
	})

	t.Run("stale ServiceImport membership cannot authorize an import; normal reconciliation adopts once the exporter is active", func(t *testing.T) {
		exportAtk := exportFrom(hubNSForMemberAtk, "uid-atk", "6.6.6.6")
		existing := legacyEndpointSliceImport(hubNSForMemberB, exportAtk.Spec)
		staleServiceImport := svcImport()
		staleServiceImport.Status.Clusters = []fleetnetv1alpha1.ClusterStatus{{Cluster: "atk"}}
		r, c := newReconcilerFor(staleServiceImport, map[string]bool{hubNSForMemberAtk: true}, exportAtk, existing)
		before := getImportB(t, c)

		reconcile(t, r, exportAtk)
		if diff := cmp.Diff(before, getImportB(t, c)); diff != "" {
			t.Fatalf("stale membership adopted legacy import (-before, +after):\n%s", diff)
		}

		if err := c.Create(ctx, ownershipTestInternalServiceExport(exportAtk)); err != nil {
			t.Fatalf("InternalServiceExport Create(), got %v, want no error", err)
		}
		reconcile(t, r, exportAtk)
		wantSource(t, getImportB(t, c), exportAtk)
	})

	t.Run("colliding export cannot overwrite or withdraw another export's import; owner can update and withdraw", func(t *testing.T) {
		exportC := exportFrom(hubNSForMemberC, "uid-c", ipAddr)
		exportAtk := exportFrom(hubNSForMemberAtk, "uid-atk", "6.6.6.6")
		r, c := newReconciler(exportC, exportAtk)

		reconcile(t, r, exportC)
		if err := c.Get(ctx, types.NamespacedName{Namespace: exportC.Namespace, Name: exportC.Name}, exportC); err != nil {
			t.Fatalf("EndpointSliceExport Get(), got %v, want no error", err)
		}
		wantSource(t, getImportB(t, c), exportC)

		// The colliding export must not overwrite C's import.
		if res := reconcile(t, r, exportAtk); res.RequeueAfter != endpointSliceImportConflictRetryInterval {
			t.Fatalf("Reconcile(atk) result %+v, want RequeueAfter %v", res, endpointSliceImportConflictRetryInterval)
		}
		wantSource(t, getImportB(t, c), exportC)

		// Deleting the colliding export must not withdraw C's import.
		if err := c.Delete(ctx, exportAtk); err != nil {
			t.Fatalf("EndpointSliceExport Delete(atk), got %v, want no error", err)
		}
		reconcile(t, r, exportAtk)
		wantSource(t, getImportB(t, c), exportC)
		if err := c.Get(ctx, types.NamespacedName{Namespace: exportAtk.Namespace, Name: exportAtk.Name}, &fleetnetv1alpha1.EndpointSliceExport{}); !errors.IsNotFound(err) {
			t.Fatalf("EndpointSliceExport Get(atk), got %v, want NotFound (finalizer removed)", err)
		}

		// The owner can still update its import.
		exportC.Spec.Endpoints = []fleetnetv1alpha1.Endpoint{{Addresses: []string{altIPAddr}}}
		if err := c.Update(ctx, exportC); err != nil {
			t.Fatalf("EndpointSliceExport Update(C), got %v, want no error", err)
		}
		reconcile(t, r, exportC)
		wantSource(t, getImportB(t, c), exportC)

		// The owner can still withdraw its import.
		if err := c.Delete(ctx, exportC); err != nil {
			t.Fatalf("EndpointSliceExport Delete(C), got %v, want no error", err)
		}
		reconcile(t, r, exportC)
		if err := c.Get(ctx, importBKey, &fleetnetv1alpha1.EndpointSliceImport{}); !errors.IsNotFound(err) {
			t.Fatalf("EndpointSliceImport Get(B), got %v, want NotFound", err)
		}
	})

	t.Run("recreated export (different UID) takes over its stale import", func(t *testing.T) {
		exportC := exportFrom(hubNSForMemberC, "uid-c-new", altIPAddr)
		staleImport := sourcedEndpointSliceImport(hubNSForMemberB, hubNSForMemberC, endpointSliceExportName, "uid-c-old",
			exportFrom(hubNSForMemberC, "uid-c-old", ipAddr).Spec)
		r, c := newReconciler(exportC, staleImport)

		reconcile(t, r, exportC)
		wantSource(t, getImportB(t, c), exportC)
	})

	t.Run("recreated export (different UID) withdraws its stale import on deletion", func(t *testing.T) {
		exportC := exportFrom(hubNSForMemberC, "uid-c-new", altIPAddr)
		staleImport := sourcedEndpointSliceImport(hubNSForMemberB, hubNSForMemberC, endpointSliceExportName, "uid-c-old", exportC.Spec)
		r, c := newReconciler(exportC, staleImport)

		if err := c.Delete(ctx, exportC); err != nil {
			t.Fatalf("EndpointSliceExport Delete(C), got %v, want no error", err)
		}
		reconcile(t, r, exportC)
		if err := c.Get(ctx, importBKey, &fleetnetv1alpha1.EndpointSliceImport{}); !errors.IsNotFound(err) {
			t.Fatalf("EndpointSliceImport Get(B), got %v, want NotFound", err)
		}
	})

	for _, tc := range []struct {
		name             string
		collision        bool
		partialOwnership bool
	}{
		{name: "multiple same-name exports cannot adopt a legacy import", collision: true},
		{name: "sole export cannot adopt a partially annotated import", partialOwnership: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exportC := exportFrom(hubNSForMemberC, "uid-c", altIPAddr)
			legacyImport := legacyEndpointSliceImport(hubNSForMemberB, ipv4EndpointSliceExport().Spec)
			if tc.partialOwnership {
				legacyImport.Annotations = map[string]string{endpointSliceImportSourceNamespaceAnnotation: exportC.Namespace}
			}
			objects := []client.Object{exportC, legacyImport}
			if tc.collision {
				otherExport := exportFrom(hubNSForMemberA, "uid-a", ipAddr)
				otherExport.Spec.OwnerServiceReference.Name = "other"
				otherExport.Spec.OwnerServiceReference.NamespacedName = memberUserNS + "/other"
				objects = append(objects, otherExport)
			}
			r, c := newReconciler(objects...)
			before := getImportB(t, c)
			if res := reconcile(t, r, exportC); res.RequeueAfter != endpointSliceImportConflictRetryInterval {
				t.Fatalf("Reconcile(C) result %+v, want RequeueAfter %v", res, endpointSliceImportConflictRetryInterval)
			}
			if diff := cmp.Diff(before, getImportB(t, c)); diff != "" {
				t.Fatalf("conflicting import was modified (-before, +after):\n%s", diff)
			}
			if err := c.Delete(ctx, exportC); err != nil {
				t.Fatalf("EndpointSliceExport Delete(C): %v", err)
			}
			reconcile(t, r, exportC)
			if diff := cmp.Diff(before, getImportB(t, c)); diff != "" {
				t.Fatalf("conflicting import was modified on withdrawal (-before, +after):\n%s", diff)
			}
		})
	}
}
