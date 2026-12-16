/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package utils

import (
	"context"
	"fmt"
	"slices"
	"time"

	"k8s.io/apiextensions-apiserver/pkg/apihelpers"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"go.goms.io/fleet-networking/pkg/common/objectmeta"
)

const (
	afdGatewayClassName = "azure-fleet-afd"
	gatewayClassCRDName = "gatewayclasses." + gatewayv1.GroupName
)

// InstallAFDGatewayClass creates the default AFD class without modifying an existing class.
func InstallAFDGatewayClass(ctx context.Context, c client.Client) error {
	err := wait.PollUntilContextTimeout(ctx, 2*time.Second, time.Minute, true, func(ctx context.Context) (bool, error) {
		var crd apiextensionsv1.CustomResourceDefinition
		if err := c.Get(ctx, client.ObjectKey{Name: gatewayClassCRDName}, &crd); err != nil {
			return false, fmt.Errorf("read required Gateway API CRD: %w", err)
		}
		if !crd.DeletionTimestamp.IsZero() {
			return false, fmt.Errorf("required Gateway API CRD is being deleted")
		}
		if !slices.ContainsFunc(crd.Spec.Versions, func(version apiextensionsv1.CustomResourceDefinitionVersion) bool {
			return version.Served && version.Name == gatewayv1.GroupVersion.Version
		}) {
			return false, fmt.Errorf("required Gateway API CRD does not serve v1")
		}
		if !apihelpers.IsCRDConditionTrue(&crd, apiextensionsv1.Established) ||
			!apihelpers.IsCRDConditionTrue(&crd, apiextensionsv1.NamesAccepted) {
			return false, nil
		}

		err := ensureAFDGatewayClass(ctx, c)
		// Discovery may lag establishment, and overlapping pods during a rollout may race to create the class.
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) || apierrors.IsAlreadyExists(err) {
			return false, nil
		}
		return err == nil, err
	})
	if err != nil {
		return fmt.Errorf("install GatewayClass %q (requires CRD %q established with names accepted, serving v1): %w",
			afdGatewayClassName, gatewayClassCRDName, err)
	}
	return nil
}

func ensureAFDGatewayClass(ctx context.Context, c client.Client) error {
	var existing gatewayv1.GatewayClass
	err := c.Get(ctx, client.ObjectKey{Name: afdGatewayClassName}, &existing)
	if apierrors.IsNotFound(err) {
		return c.Create(ctx, &gatewayv1.GatewayClass{
			ObjectMeta: metav1.ObjectMeta{Name: afdGatewayClassName},
			Spec:       gatewayv1.GatewayClassSpec{ControllerName: objectmeta.GatewayAPIControllerName},
		})
	}
	if err != nil {
		return err
	}
	if existing.Spec.ControllerName != objectmeta.GatewayAPIControllerName {
		return fmt.Errorf("existing class has controllerName %q, want %q", existing.Spec.ControllerName, objectmeta.GatewayAPIControllerName)
	}
	if existing.Spec.ParametersRef != nil {
		return fmt.Errorf("existing class has an unsupported parametersRef")
	}
	if !existing.DeletionTimestamp.IsZero() {
		return fmt.Errorf("existing class is being deleted")
	}
	return nil
}
