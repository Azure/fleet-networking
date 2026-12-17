/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package utils

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestInstallAFDGatewayClassRejectsUnsafeState(t *testing.T) {
	tests := []struct {
		name   string
		change func(*apiextensionsv1.CustomResourceDefinition, *gatewayv1.GatewayClass)
		want   string
	}{
		{
			name: "deleting CRD",
			change: func(crd *apiextensionsv1.CustomResourceDefinition, _ *gatewayv1.GatewayClass) {
				crd.Finalizers = []string{"example.com/hold"}
				now := metav1.Now()
				crd.DeletionTimestamp = &now
			},
			want: "required Gateway API CRD is being deleted",
		},
		{
			name: "class with parameters",
			change: func(_ *apiextensionsv1.CustomResourceDefinition, class *gatewayv1.GatewayClass) {
				class.Spec.ParametersRef = &gatewayv1.ParametersReference{Group: "example.com", Kind: "Config", Name: "config"}
			},
			want: "existing class has an unsupported parametersRef",
		},
		{
			name: "deleting class",
			change: func(_ *apiextensionsv1.CustomResourceDefinition, class *gatewayv1.GatewayClass) {
				class.Finalizers = []string{"example.com/hold"}
				now := metav1.Now()
				class.DeletionTimestamp = &now
			},
			want: "existing class is being deleted",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			crd := readyGatewayClassCRD()
			class := &gatewayv1.GatewayClass{
				ObjectMeta: metav1.ObjectMeta{Name: afdGatewayClassName},
				Spec:       gatewayv1.GatewayClassSpec{ControllerName: "networking.fleet.azure.com/afd"},
			}
			tt.change(crd, class)
			c := gatewayClassClientBuilder(t).WithObjects(crd, class).Build()
			if err := InstallAFDGatewayClass(t.Context(), c); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("InstallAFDGatewayClass() = %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestInstallAFDGatewayClassReturnsClassReadError(t *testing.T) {
	readErr := apierrors.NewForbidden(gatewayv1.SchemeGroupVersion.WithResource("gatewayclasses").GroupResource(), afdGatewayClassName, errors.New("access denied"))
	c := gatewayClassClientBuilder(t).WithObjects(readyGatewayClassCRD()).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*gatewayv1.GatewayClass); ok {
				return readErr
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}).Build()
	if err := InstallAFDGatewayClass(t.Context(), c); !errors.Is(err, readErr) {
		t.Fatalf("InstallAFDGatewayClass() = %v, want wrapped error %v", err, readErr)
	}
}

func TestInstallAFDGatewayClassValidatesConcurrentCreator(t *testing.T) {
	c := gatewayClassClientBuilder(t).WithObjects(readyGatewayClassCRD()).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			winner := &gatewayv1.GatewayClass{
				ObjectMeta: metav1.ObjectMeta{Name: afdGatewayClassName},
				Spec:       gatewayv1.GatewayClassSpec{ControllerName: "example.com/other"},
			}
			if err := c.Create(ctx, winner, opts...); err != nil {
				return err
			}
			return apierrors.NewAlreadyExists(gatewayv1.SchemeGroupVersion.WithResource("gatewayclasses").GroupResource(), obj.GetName())
		},
	}).Build()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := InstallAFDGatewayClass(ctx, c); err == nil || !strings.Contains(err.Error(), `existing class has controllerName "example.com/other"`) {
		t.Fatalf("InstallAFDGatewayClass() = %v, want ownership error after concurrent create", err)
	}
}

func gatewayClassClientBuilder(t *testing.T) *fake.ClientBuilder {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := gatewayv1.Install(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme)
}

func readyGatewayClassCRD() *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: gatewayClassCRDName},
		Spec:       apiextensionsv1.CustomResourceDefinitionSpec{Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{Name: "v1", Served: true}}},
		Status: apiextensionsv1.CustomResourceDefinitionStatus{Conditions: []apiextensionsv1.CustomResourceDefinitionCondition{
			{Type: apiextensionsv1.Established, Status: apiextensionsv1.ConditionTrue},
			{Type: apiextensionsv1.NamesAccepted, Status: apiextensionsv1.ConditionTrue},
		}},
	}
}
