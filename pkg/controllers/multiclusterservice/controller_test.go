/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package multiclusterservice

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
)

const (
	testName                  = "my-mcs"
	testServiceName           = "my-svc"
	testNamespace             = "my-ns"
	systemNamespace           = "fleet-system"
	fleetNetworkingAPIVersion = "networking.fleet.azure.com/v1alpha1"
)

var (
	multiClusterServiceType = metav1.TypeMeta{
		Kind:       "MultiClusterService",
		APIVersion: fleetNetworkingAPIVersion,
	}
	serviceType = metav1.TypeMeta{
		Kind:       "Service",
		APIVersion: "v1",
	}
	derivedServiceName = fmt.Sprintf("%v-%v", testNamespace, testName)
)

func multiClusterServiceScheme(t *testing.T) *runtime.Scheme {
	scheme := runtime.NewScheme()
	if err := fleetnetv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add scheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add scheme: %v", err)
	}
	return scheme
}

func multiClusterServiceForTest() *fleetnetv1alpha1.MultiClusterService {
	return &fleetnetv1alpha1.MultiClusterService{
		ObjectMeta: metav1.ObjectMeta{
			Name:      testName,
			Namespace: testNamespace,
		},
		Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
			ServiceImport: fleetnetv1alpha1.ServiceImportRef{
				Name: testServiceName,
			},
		},
		TypeMeta: multiClusterServiceType,
	}
}

func multiClusterServiceReconciler(client client.Client) *Reconciler {
	return &Reconciler{
		Client:               client,
		Scheme:               client.Scheme(),
		FleetSystemNamespace: systemNamespace,
		Recorder:             events.NewFakeRecorder(10),
	}
}

func multiClusterServiceRequest() ctrl.Request {
	return ctrl.Request{
		NamespacedName: types.NamespacedName{
			Namespace: testNamespace,
			Name:      testName,
		},
	}
}

func TestReconciler_NotFound(t *testing.T) {
	ctx := context.Background()
	fakeClient := fake.NewClientBuilder().
		WithScheme(multiClusterServiceScheme(t)).
		Build()

	r := multiClusterServiceReconciler(fakeClient)
	got, err := r.Reconcile(ctx, multiClusterServiceRequest())
	if err != nil {
		t.Fatalf("failed to reconcile: %v", err)
	}
	want := ctrl.Result{}
	if !cmp.Equal(got, want) {
		t.Errorf("Reconcile() = %+v, want %+v", got, want)
	}
}

func TestHandleDelete(t *testing.T) {
	ownerLabels := map[string]string{
		objectmeta.ServiceLabelMCSName:      testName,
		objectmeta.ServiceLabelMCSNamespace: testNamespace,
	}
	tests := []struct {
		name          string
		labels        map[string]string
		service       *corev1.Service
		serviceImport *fleetnetv1alpha1.ServiceImport
		keepService   bool
	}{
		{
			name: "having derived service and service import",
			labels: map[string]string{
				objectmeta.MultiClusterServiceLabelDerivedService: testServiceName,
				multiClusterServiceLabelServiceImport:             testServiceName,
			},
			service: &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: systemNamespace,
					Labels:    ownerLabels,
				},
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
			},
		},
		{
			name: "having derived service",
			labels: map[string]string{
				objectmeta.MultiClusterServiceLabelDerivedService: testServiceName,
			},
			service: &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: systemNamespace,
					Labels:    ownerLabels,
				},
			},
		},
		{
			name: "leave an unlabeled service intact",
			labels: map[string]string{
				objectmeta.MultiClusterServiceLabelDerivedService: testServiceName,
			},
			service: &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: systemNamespace,
				},
			},
			keepService: true,
		},
		{
			name: "having service import",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport: testServiceName,
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
			},
		},
		{
			name: "resources have been deleted",
			labels: map[string]string{
				objectmeta.MultiClusterServiceLabelDerivedService: testServiceName,
				multiClusterServiceLabelServiceImport:             testServiceName,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			mcsObj := multiClusterServiceForTest()
			mcsObj.Finalizers = []string{multiClusterServiceFinalizer}
			mcsObj.ObjectMeta.Labels = tc.labels
			now := metav1.Now()
			mcsObj.DeletionTimestamp = &now
			objects := []client.Object{mcsObj}
			if tc.service != nil {
				objects = append(objects, tc.service)
			}
			if tc.serviceImport != nil {
				objects = append(objects, tc.serviceImport)
			}
			fakeClient := fake.NewClientBuilder().
				WithScheme(multiClusterServiceScheme(t)).
				WithObjects(objects...).
				Build()

			r := multiClusterServiceReconciler(fakeClient)
			got, err := r.handleDelete(ctx, mcsObj)
			if err != nil {
				t.Fatalf("failed to handle delete: %v", err)
			}
			want := ctrl.Result{}
			if !cmp.Equal(got, want) {
				t.Errorf("handleDelete() = %+v, want %+v", got, want)
			}
			mcs := fleetnetv1alpha1.MultiClusterService{}
			if err := fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testName}, &mcs); !errors.IsNotFound(err) {
				t.Errorf("MultiClusterService Get() %+v, got error %v, want not found error", mcs, err)
			}
			service := corev1.Service{}
			err = fakeClient.Get(ctx, types.NamespacedName{Namespace: systemNamespace, Name: testServiceName}, &service)
			if tc.keepService && err != nil {
				t.Errorf("expected unrelated Service to remain, got %v", err)
			}
			if !tc.keepService && !errors.IsNotFound(err) {
				t.Errorf("Service Get() = %+v, got error %v, want not found error", service, err)
			}
			serviceImport := fleetnetv1alpha1.ServiceImport{}
			if err := fakeClient.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: testServiceName}, &serviceImport); !errors.IsNotFound(err) {
				t.Errorf("ServiceImport Get() = %+v, got error %v, want not found error", serviceImport, err)
			}
		})
	}
}

func TestHandleUpdate(t *testing.T) {
	controller := true
	blockOwnerDeletion := true
	appProtocol := "app-protocol"
	ownerRef := metav1.OwnerReference{
		APIVersion:         multiClusterServiceType.APIVersion,
		Kind:               multiClusterServiceType.Kind,
		Name:               testName,
		Controller:         &controller,
		BlockOwnerDeletion: &blockOwnerDeletion,
	}

	importServicePorts := []fleetnetv1alpha1.ServicePort{
		{
			Name:        "portA",
			Protocol:    "TCP",
			Port:        8080,
			AppProtocol: &appProtocol,
			//TargetPort: intstr.IntOrString{StrVal: "8080"},
		},
		{
			Name:     "portB",
			Protocol: "TCP",
			Port:     9090,
			//TargetPort: intstr.IntOrString{StrVal: "8080"},
		},
	}

	servicePorts := []corev1.ServicePort{
		{
			Name:     "portA",
			Protocol: "TCP",
			Port:     8080,
			//TargetPort: intstr.IntOrString{StrVal: "8080"},
			NodePort:    0,
			AppProtocol: &appProtocol,
		},
		{
			Name:     "portB",
			Protocol: "TCP",
			Port:     9090,
			//TargetPort: intstr.IntOrString{StrVal: "8080"},
			NodePort: 0,
		},
	}
	loadBalancerStatus := corev1.LoadBalancerStatus{
		Ingress: []corev1.LoadBalancerIngress{
			{
				IP: "10.0.0.1",
				Ports: []corev1.PortStatus{
					{
						Port:     8080,
						Protocol: corev1.ProtocolTCP,
					},
				},
			},
		},
	}
	unknownCondition := metav1.Condition{
		Type:               string(fleetnetv1alpha1.MultiClusterServiceValid),
		Status:             metav1.ConditionUnknown,
		Reason:             conditionReasonUnknownServiceImport,
		LastTransitionTime: metav1.Now(),
	}
	validCondition := metav1.Condition{
		Type:               string(fleetnetv1alpha1.MultiClusterServiceValid),
		Status:             metav1.ConditionTrue,
		LastTransitionTime: metav1.Now(),
		Reason:             conditionReasonFoundServiceImport,
	}
	serviceLabel := map[string]string{
		objectmeta.ServiceLabelMCSName:      testName,
		objectmeta.ServiceLabelMCSNamespace: testNamespace,
	}

	// generatedDerivedServiceName is the hash-suffixed name assigned when the mcs has no derived service label yet.
	generatedDerivedService, err := (&Reconciler{FleetSystemNamespace: systemNamespace}).uniqueDerivedServiceName(multiClusterServiceForTest())
	if err != nil {
		t.Fatalf("failed to generate derived service name: %v", err)
	}
	generatedDerivedServiceName := generatedDerivedService.Name

	tests := []struct {
		name                   string
		labels                 map[string]string
		annotations            map[string]string
		status                 *fleetnetv1alpha1.MultiClusterServiceStatus
		serviceImport          *fleetnetv1alpha1.ServiceImport
		hasOldServiceImport    bool
		service                *corev1.Service
		want                   ctrl.Result
		wantServiceImport      *fleetnetv1alpha1.ServiceImport
		wantDerivedService     *corev1.Service
		wantDerivedServiceName string
		wantMCS                *fleetnetv1alpha1.MultiClusterService
	}{
		{
			name: "no service import and its label", // mcs is just created
			want: ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport: testServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						unknownCondition,
					},
				},
			},
		},
		{
			name: "no updates on mcs (invalid service import) without derived service label",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport: testServiceName,
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
			},
			want: ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport: testServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						unknownCondition,
					},
				},
			},
		},
		{
			name: "update service import spec on mcs",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport: "old-service",
			},
			status: &fleetnetv1alpha1.MultiClusterServiceStatus{
				LoadBalancer: loadBalancerStatus,
				Conditions: []metav1.Condition{
					validCondition,
				},
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "old-service",
					Namespace: testNamespace,
				},
			},
			hasOldServiceImport: true,
			want:                ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport: testServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						unknownCondition,
					},
				},
			},
		},
		{
			name: "update service import on the mcs and no old service import resource",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport: "old-service",
			},
			want: ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport: testServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						unknownCondition,
					},
				},
			},
		},
		{
			name: "no update on service import on the mcs and no service import resource ",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport: testServiceName,
			},
			want: ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport: testServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						unknownCondition,
					},
				},
			},
		},
		{
			name: "no updates on mcs (invalid service import) without derived service resource",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport:             testServiceName,
				objectmeta.MultiClusterServiceLabelDerivedService: derivedServiceName,
			},
			status: &fleetnetv1alpha1.MultiClusterServiceStatus{
				LoadBalancer: corev1.LoadBalancerStatus{},
				Conditions: []metav1.Condition{
					unknownCondition,
				},
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
			},
			want: ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport: testServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						unknownCondition,
					},
				},
			},
		},
		{
			name: "no updates on mcs (invalid service import) with derived service resource",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport:             testServiceName,
				objectmeta.MultiClusterServiceLabelDerivedService: derivedServiceName,
			},
			status: &fleetnetv1alpha1.MultiClusterServiceStatus{
				LoadBalancer: loadBalancerStatus,
				Conditions: []metav1.Condition{
					validCondition,
				},
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
			},
			service: &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      derivedServiceName,
					Namespace: systemNamespace,
					Labels:    serviceLabel,
				},
				Status: corev1.ServiceStatus{
					LoadBalancer: loadBalancerStatus,
				},
			},
			want: ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport: testServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						unknownCondition,
					},
				},
			},
		},
		{
			name: "no updates on the mcs (valid service import) without derived service label",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport: testServiceName,
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "member1"},
					},
				},
			},
			want: ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "member1"},
					},
				},
			},
			wantDerivedServiceName: generatedDerivedServiceName,
			wantDerivedService: &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      generatedDerivedServiceName,
					Namespace: systemNamespace,
					Labels:    serviceLabel,
				},
				Spec: corev1.ServiceSpec{
					Ports: servicePorts,
					Type:  corev1.ServiceTypeLoadBalancer,
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport:             testServiceName,
						objectmeta.MultiClusterServiceLabelDerivedService: generatedDerivedServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						validCondition,
					},
				},
			},
		},
		{
			name: "no updates on the mcs (valid service import) without derived service resource",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport:             testServiceName,
				objectmeta.MultiClusterServiceLabelDerivedService: derivedServiceName,
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "member1"},
					},
				},
			},
			want: ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "member1"},
					},
				},
			},
			wantDerivedService: &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      derivedServiceName,
					Namespace: systemNamespace,
					Labels:    serviceLabel,
				},
				Spec: corev1.ServiceSpec{
					Ports: servicePorts,
					Type:  corev1.ServiceTypeLoadBalancer,
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport:             testServiceName,
						objectmeta.MultiClusterServiceLabelDerivedService: derivedServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						validCondition,
					},
				},
			},
		},
		{
			name: "service import spec mismatching with derived service",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport:             testServiceName,
				objectmeta.MultiClusterServiceLabelDerivedService: derivedServiceName,
			},
			status: &fleetnetv1alpha1.MultiClusterServiceStatus{
				LoadBalancer: corev1.LoadBalancerStatus{
					Ingress: []corev1.LoadBalancerIngress{
						{
							IP: "10.0.0.0",
							Ports: []corev1.PortStatus{
								{
									Port:     8080,
									Protocol: corev1.ProtocolTCP,
								},
							},
						},
					},
				},
				Conditions: []metav1.Condition{
					validCondition,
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
						{Cluster: "member1"},
					},
				},
			},
			service: &corev1.Service{
				TypeMeta: serviceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      derivedServiceName,
					Namespace: systemNamespace,
					Labels:    serviceLabel,
				},
				Spec: corev1.ServiceSpec{
					Ports: []corev1.ServicePort{
						{
							Name:     "portA",
							Protocol: "TCP",
							Port:     8080,
							//TargetPort: intstr.IntOrString{StrVal: "8080"},
							NodePort: 0,
						},
					},
					Type: corev1.ServiceTypeNodePort,
				},
				Status: corev1.ServiceStatus{
					LoadBalancer: loadBalancerStatus,
				},
			},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "member1"},
					},
				},
			},
			wantDerivedService: &corev1.Service{
				TypeMeta: serviceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      derivedServiceName,
					Namespace: systemNamespace,
					Labels:    serviceLabel,
				},
				Spec: corev1.ServiceSpec{
					Ports: servicePorts,
					Type:  corev1.ServiceTypeLoadBalancer,
				},
				Status: corev1.ServiceStatus{
					LoadBalancer: loadBalancerStatus,
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport:             testServiceName,
						objectmeta.MultiClusterServiceLabelDerivedService: derivedServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: loadBalancerStatus,
					Conditions: []metav1.Condition{
						validCondition,
					},
				},
			},
		},
		{
			name: "service import has been exported other mcs",
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion:         multiClusterServiceType.APIVersion,
							Kind:               multiClusterServiceType.Kind,
							Name:               "another-mcs",
							Controller:         &controller,
							BlockOwnerDeletion: &blockOwnerDeletion,
						},
					},
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "member1"},
					},
				},
			},
			want: ctrl.Result{RequeueAfter: mcsRetryInterval},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
					OwnerReferences: []metav1.OwnerReference{
						{
							APIVersion:         multiClusterServiceType.APIVersion,
							Kind:               multiClusterServiceType.Kind,
							Name:               "another-mcs",
							Controller:         &controller,
							BlockOwnerDeletion: &blockOwnerDeletion,
						},
					},
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "member1"},
					},
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport: testServiceName,
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						unknownCondition,
					},
				},
			},
		},
		{
			name: "no updates on the mcs with internal load balancer type (valid service import) without derived service resource",
			labels: map[string]string{
				multiClusterServiceLabelServiceImport:             testServiceName,
				objectmeta.MultiClusterServiceLabelDerivedService: derivedServiceName,
			},
			annotations: map[string]string{
				multiClusterServiceAnnotationInternalLoadBalancer: "true",
			},
			serviceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testServiceName,
					Namespace: testNamespace,
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "member1"},
					},
				},
			},
			want: ctrl.Result{},
			wantServiceImport: &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:            testServiceName,
					Namespace:       testNamespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef},
				},
				Status: fleetnetv1alpha1.ServiceImportStatus{
					Ports: importServicePorts,
					Clusters: []fleetnetv1alpha1.ClusterStatus{
						{Cluster: "member1"},
					},
				},
			},
			wantDerivedService: &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      derivedServiceName,
					Namespace: systemNamespace,
					Labels:    serviceLabel,
					Annotations: map[string]string{
						serviceAnnotationInternalLoadBalancer: "true",
					},
				},
				Spec: corev1.ServiceSpec{
					Ports: servicePorts,
					Type:  corev1.ServiceTypeLoadBalancer,
				},
			},
			wantMCS: &fleetnetv1alpha1.MultiClusterService{
				TypeMeta: multiClusterServiceType,
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						multiClusterServiceLabelServiceImport:             testServiceName,
						objectmeta.MultiClusterServiceLabelDerivedService: derivedServiceName,
					},
					Annotations: map[string]string{
						multiClusterServiceAnnotationInternalLoadBalancer: "true",
					},
				},
				Spec: fleetnetv1alpha1.MultiClusterServiceSpec{
					ServiceImport: fleetnetv1alpha1.ServiceImportRef{
						Name: testServiceName,
					},
				},
				Status: fleetnetv1alpha1.MultiClusterServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
					Conditions: []metav1.Condition{
						validCondition,
					},
				},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			mcsObj := multiClusterServiceForTest()
			mcsObj.ObjectMeta.Labels = tc.labels
			mcsObj.ObjectMeta.Annotations = tc.annotations
			if tc.status != nil {
				mcsObj.Status = *tc.status
			}
			objects := []client.Object{mcsObj}
			if tc.serviceImport != nil {
				objects = append(objects, tc.serviceImport)
			}
			if tc.service != nil {
				objects = append(objects, tc.service)
			}
			fakeClient := fake.NewClientBuilder().
				WithScheme(multiClusterServiceScheme(t)).
				WithObjects(objects...).
				WithStatusSubresource(objects...).
				Build()

			r := multiClusterServiceReconciler(fakeClient)
			got, err := r.handleUpdate(ctx, mcsObj)
			if err != nil {
				t.Fatalf("failed to handle update: %v", err)
			}
			if !cmp.Equal(got, tc.want) {
				t.Errorf("handleUpdate() = %+v, want %+v", got, tc.want)
			}
			serviceImport := fleetnetv1alpha1.ServiceImport{}
			name := types.NamespacedName{Namespace: testNamespace, Name: testServiceName}
			if err := fakeClient.Get(ctx, name, &serviceImport); err != nil {
				t.Fatalf("ServiceImport Get() got error %v, want no error", err)
			}
			options := []cmp.Option{
				// The fake client clears the TypeMeta of typed objects, matching the behavior of the real client.
				cmpopts.IgnoreTypes(metav1.TypeMeta{}),
				cmpopts.IgnoreFields(metav1.ObjectMeta{}, "ResourceVersion"),
				cmpopts.IgnoreFields(metav1.Condition{}, "Message", "LastTransitionTime"),
			}
			if diff := cmp.Diff(tc.wantServiceImport, &serviceImport, options...); diff != "" {
				t.Errorf("serviceImport Get() mismatch (-want, +got):\n%s", diff)
			}

			service := corev1.Service{}
			wantSvcName := tc.wantDerivedServiceName
			if wantSvcName == "" {
				wantSvcName = derivedServiceName
			}
			name = types.NamespacedName{Namespace: systemNamespace, Name: wantSvcName}
			if err := fakeClient.Get(ctx, name, &service); err != nil {
				if tc.wantDerivedService != nil || !errors.IsNotFound(err) {
					t.Fatalf("ServiceImport Get() got error %v, want no error", err)
				}
			}
			if tc.wantDerivedService != nil {
				if diff := cmp.Diff(tc.wantDerivedService, &service, options...); diff != "" {
					t.Errorf("Service() mismatch (-want, +got):\n%s", diff)
				}
			}

			mcs := fleetnetv1alpha1.MultiClusterService{}
			name = types.NamespacedName{Namespace: testNamespace, Name: testName}
			if err := fakeClient.Get(ctx, name, &mcs); err != nil {
				t.Fatalf("MultiClusterService Get() got error %v, want no error", err)
			}
			if diff := cmp.Diff(tc.wantMCS, &mcs, options...); diff != "" {
				t.Errorf("MultiClusterService() mismatch (-want, +got):\n%s", diff)
			}
			if !tc.hasOldServiceImport {
				return
			}
			oldServiceImport := fleetnetv1alpha1.ServiceImport{}
			name = types.NamespacedName{Namespace: tc.serviceImport.Namespace, Name: tc.serviceImport.Name}
			if err := fakeClient.Get(ctx, name, &oldServiceImport); !errors.IsNotFound(err) {
				t.Errorf("Old ServiceImport Get() = %+v, got error %v, want not found error", oldServiceImport, err)
			}
		})
	}
}

func TestHandleUpdateDoesNotAdoptUnownedService(t *testing.T) {
	ctx := context.Background()
	mcs := multiClusterServiceForTest()
	mcs.Labels = map[string]string{
		objectmeta.MultiClusterServiceLabelDerivedService: derivedServiceName,
	}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: derivedServiceName, Namespace: systemNamespace}}
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{Name: mcs.Spec.ServiceImport.Name, Namespace: mcs.Namespace},
		Status: fleetnetv1alpha1.ServiceImportStatus{
			Clusters: []fleetnetv1alpha1.ClusterStatus{{Cluster: "member1"}},
		},
	}
	fakeClient := fake.NewClientBuilder().WithScheme(multiClusterServiceScheme(t)).
		WithObjects(mcs, service, serviceImport).WithStatusSubresource(serviceImport).Build()
	r := multiClusterServiceReconciler(fakeClient)

	result, err := r.handleUpdate(ctx, mcs)
	if err != nil || result.RequeueAfter != mcsRetryInterval {
		t.Fatalf("handleUpdate() = (%+v, %v), want retry without error", result, err)
	}
	if _, found := mcs.Labels[objectmeta.MultiClusterServiceLabelDerivedService]; found {
		t.Fatal("handleUpdate() should clear the unowned derived Service name")
	}
	got := &corev1.Service{}
	if err := fakeClient.Get(ctx, client.ObjectKeyFromObject(service), got); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(service, got, cmpopts.IgnoreFields(metav1.ObjectMeta{}, "ResourceVersion")); diff != "" {
		t.Errorf("unowned Service changed (-want, +got):\n%s", diff)
	}
	// CreateOrUpdate may read a different Service than the initial ownership check did.
	if err := r.ensureDerivedService(mcs, serviceImport, got); err == nil {
		t.Fatal("ensureDerivedService() should reject an existing unowned Service")
	}
}

func TestConfigureInternalLoadBalancer(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		want        map[string]string
	}{
		{
			name: "annotations are nil",
		},
		{
			name: "internal load balancer annotation is not set",
			annotations: map[string]string{
				"azure-load-balancer-internal": "true",
			},
		},
		{
			name: "internal load balancer annotation is set",
			annotations: map[string]string{
				multiClusterServiceAnnotationInternalLoadBalancer: "true",
			},
			want: map[string]string{
				serviceAnnotationInternalLoadBalancer: "true",
			},
		},
		{
			name: "internal load balancer annotation is set as false",
			annotations: map[string]string{
				multiClusterServiceAnnotationInternalLoadBalancer: "false",
			},
		},
		{
			name: "internal load balancer annotation is set as invalid value",
			annotations: map[string]string{
				multiClusterServiceAnnotationInternalLoadBalancer: "falsse",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mcs := &fleetnetv1alpha1.MultiClusterService{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: tc.annotations,
				},
			}
			service := &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: tc.want,
				},
			}
			configureInternalLoadBalancer(mcs, service)
			if got := service.GetAnnotations(); !cmp.Equal(got, tc.want) {
				t.Errorf("configureInternalLoadBalancer() got service annotations %+v, want %+v", got, tc.want)
			}
		})
	}
}
