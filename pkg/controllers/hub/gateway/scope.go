/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gateway

import (
	"encoding/json"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"go.goms.io/fleet-networking/pkg/annotations"
	"go.goms.io/fleet-networking/pkg/providers/azure/frontdoor"
)

const scopeCondition = "networking.fleet.azure.com/AFDScopeLocked"
const scopeVersion = "BoundV1"

// Gateway has no provider-specific status fields. The versioned condition is
// written via /status, which ordinary Gateway editors cannot modify.
type scopeBinding struct {
	SubscriptionID string
	Owner          frontdoor.GatewayOwner
}

func scopeOwner(g *gatewayv1.Gateway, hubUID, group string) frontdoor.GatewayOwner {
	return frontdoor.GatewayOwner{HubUID: hubUID, Namespace: g.Namespace, Name: g.Name, UID: string(g.UID), ResourceGroup: group}
}

func makeScopeCondition(g *gatewayv1.Gateway, subscriptionID, hubUID, group string) (metav1.Condition, error) {
	binding := scopeBinding{SubscriptionID: subscriptionID, Owner: scopeOwner(g, hubUID, group)}
	if err := annotations.ValidateResourceGroup(group); err != nil {
		return metav1.Condition{}, err
	}
	if _, err := frontdoor.BuildRootRequests(frontdoor.ResourceScope{SubscriptionID: subscriptionID, ResourceGroup: group}, binding.Owner); err != nil {
		return metav1.Condition{}, err
	}
	data, err := json.Marshal(binding)
	if err != nil {
		return metav1.Condition{}, err
	}
	return metav1.Condition{Type: scopeCondition, Status: metav1.ConditionTrue, Reason: scopeVersion,
		ObservedGeneration: g.Generation, Message: string(data)}, nil
}

func recordedScope(g *gatewayv1.Gateway) (scopeBinding, error) {
	c := meta.FindStatusCondition(g.Status.Conditions, scopeCondition)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != scopeVersion {
		return scopeBinding{}, fmt.Errorf("Gateway has no verified AFD scope binding")
	}
	var b scopeBinding
	if err := json.Unmarshal([]byte(c.Message), &b); err != nil {
		return scopeBinding{}, fmt.Errorf("invalid AFD scope binding: %w", err)
	}
	if err := annotations.ValidateResourceGroup(b.Owner.ResourceGroup); err != nil {
		return scopeBinding{}, fmt.Errorf("invalid recorded AFD resource group: %w", err)
	}
	if b.SubscriptionID == "" || b.Owner.HubUID == "" || g.UID == "" || b.Owner != scopeOwner(g, b.Owner.HubUID, b.Owner.ResourceGroup) {
		return scopeBinding{}, fmt.Errorf("AFD scope binding does not identify this Gateway")
	}
	return b, nil
}

func boundDesiredGroup(g *gatewayv1.Gateway) (string, error) {
	group := g.Annotations[annotations.AFDResourceGroupAnnotation]
	b, err := recordedScope(g)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(b.Owner.ResourceGroup, group) {
		return "", fmt.Errorf("AFD resource group is locked to %q; restore annotation %q or recreate the Gateway to select another group", b.Owner.ResourceGroup, annotations.AFDResourceGroupAnnotation)
	}
	return b.Owner.ResourceGroup, nil
}

func (r *Reconciler) lockedOwner(g *gatewayv1.Gateway, hubUID string) (frontdoor.GatewayOwner, error) {
	b, err := recordedScope(g)
	if err != nil {
		return frontdoor.GatewayOwner{}, err
	}
	if !strings.EqualFold(b.SubscriptionID, r.SubscriptionID) || b.Owner.HubUID != hubUID {
		return frontdoor.GatewayOwner{}, fmt.Errorf("configured subscription or trusted hub identity differs from the Gateway's AFD scope binding")
	}
	return b.Owner, nil
}
