/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gateway

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/annotations"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewayresolver"
)

const tlsPolicyTargetNotFound = "TargetNotFound"

// reconcileTLSPolicies updates only this Gateway's status on operator-authored policies.
func (r *Reconciler) reconcileTLSPolicies(ctx context.Context, gateway *gatewayv1.Gateway) (reconcileErr error) {
	defer func() {
		logGatewayOperationFailure(ctx, "reconcile_tls_policies", reconcileErr)
	}()
	if r.APIReader == nil {
		return fmt.Errorf("hub TLS policy reconciliation requires an uncached API reader")
	}
	// Cached inventory is sufficient for status; provisioning reauthorizes uncached.
	routes, err := gatewayresolver.DependentRoutes(ctx, r.Client, gateway)
	if err != nil {
		return err
	}
	gatewayKey := client.ObjectKeyFromObject(gateway)
	var previous gatewayv1.BackendTLSPolicyList
	// Detached routes and retargeted policies still need their old ancestor removed.
	if err := r.Client.List(ctx, &previous, client.MatchingFields{
		gatewayresolver.TLSPolicyAncestorField: gatewayKey.String(),
	}); err != nil {
		return err
	}
	policies := make(map[client.ObjectKey]*gatewayv1.BackendTLSPolicy)
	for i := range previous.Items {
		policy := &previous.Items[i]
		policies[client.ObjectKeyFromObject(policy)] = policy
	}
	desired := make(map[client.ObjectKey]*metav1.Condition)
	seenTargets := make(map[client.ObjectKey]bool)
	classes := make(map[string]*gatewayv1.GatewayClass)
	namespaces := make(map[string]*corev1.Namespace)
	for i := range routes {
		route := &routes[i]
		if route.DeletionTimestamp != nil || len(route.Spec.Hostnames) != 0 || gatewayresolver.ValidateHTTPRoute(route) != nil {
			continue
		}
		attached, err := r.tlsPolicyAttached(ctx, gateway, route, classes, namespaces)
		if err != nil {
			return err
		}
		if !attached {
			continue
		}
		for _, rule := range route.Spec.Rules {
			ref := rule.BackendRefs[0]
			if gatewayresolver.AuthorizeBackendReference(route.Namespace, ref) != nil {
				continue
			}
			target := client.ObjectKey{Namespace: route.Namespace, Name: string(ref.Name)}
			if seenTargets[target] {
				continue
			}
			seenTargets[target] = true
			var inventory gatewayv1.BackendTLSPolicyList
			if err := r.Client.List(ctx, &inventory, client.MatchingFields{
				gatewayresolver.TLSPolicyTargetField: target.String(),
			}); err != nil {
				return err
			}
			if len(inventory.Items) == 0 {
				continue
			}
			condition, err := r.tlsPolicyCondition(ctx, target, inventory.Items)
			if err != nil {
				return err
			}
			for j := range inventory.Items {
				policy := &inventory.Items[j]
				key := client.ObjectKeyFromObject(policy)
				policies[key] = policy
				wanted := condition
				wanted.ObservedGeneration = policy.Generation
				desired[key] = &wanted
			}
		}
	}
	keys := make([]client.ObjectKey, 0, len(policies))
	for key := range policies {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
	for _, key := range keys {
		if err := r.reconcileTLSPolicyAncestor(ctx, gatewayKey, policies[key], desired[key]); err != nil {
			return err
		}
	}
	return nil
}

// reconcileTLSPolicyAncestor removes only this Gateway's entry when wanted is nil.
func (r *Reconciler) reconcileTLSPolicyAncestor(ctx context.Context, gatewayKey client.ObjectKey,
	policy *gatewayv1.BackendTLSPolicy, wanted *metav1.Condition) error {
	if policy.DeletionTimestamp != nil {
		return nil
	}
	before := policy.DeepCopy()
	var ancestors []gatewayv1.PolicyAncestorStatus
	var oldConditions []metav1.Condition
	// Preserve entry order so shared Gateways do not cause reorder-only status patches.
	position := -1
	for _, ancestor := range policy.Status.Ancestors {
		key, recognized := gatewayresolver.GatewayParentKey(policy.Namespace, ancestor.AncestorRef)
		if ancestor.ControllerName != gatewayv1.GatewayController(objectmeta.GatewayAPIControllerName) ||
			!recognized || key != gatewayKey {
			ancestors = append(ancestors, ancestor)
		} else {
			oldConditions = ancestor.Conditions
			if position == -1 {
				position = len(ancestors)
			}
		}
	}
	if wanted != nil {
		if len(ancestors) >= 16 {
			return fmt.Errorf("hub TLS policy %s exceeds Gateway API ancestor capacity", client.ObjectKeyFromObject(policy))
		}
		status := gatewayv1.PolicyAncestorStatus{
			AncestorRef: gatewayv1.ParentReference{Group: ptr.To(gatewayv1.Group(gatewayv1.GroupName)), Kind: ptr.To(gatewayv1.Kind("Gateway")),
				Namespace: ptr.To(gatewayv1.Namespace(gatewayKey.Namespace)), Name: gatewayv1.ObjectName(gatewayKey.Name)},
			ControllerName: gatewayv1.GatewayController(objectmeta.GatewayAPIControllerName),
			Conditions:     oldConditions,
		}
		meta.SetStatusCondition(&status.Conditions, *wanted)
		if position == -1 {
			position = len(ancestors)
		}
		ancestors = slices.Insert(ancestors, position, status)
	}
	policy.Status.Ancestors = ancestors
	if !reflect.DeepEqual(before.Status, policy.Status) {
		return r.Client.Status().Patch(ctx, policy, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	}
	return nil
}

func (r *Reconciler) tlsPolicyCondition(ctx context.Context, key client.ObjectKey, inventory []gatewayv1.BackendTLSPolicy) (metav1.Condition, error) {
	_, resolutionErr := gatewayresolver.SelectTLSPolicy(inventory, key.Namespace, key.Name)
	var resolution *gatewayresolver.ResolutionError
	if resolutionErr != nil && !errors.As(resolutionErr, &resolution) {
		return metav1.Condition{}, resolutionErr
	}
	var target fleetnetv1alpha1.ServiceImport
	if err := r.APIReader.Get(ctx, key, &target); err != nil {
		if !apierrors.IsNotFound(err) {
			return metav1.Condition{}, fmt.Errorf("read hub TLS policy target: %w", err)
		}
		if resolutionErr == nil {
			resolution = &gatewayresolver.ResolutionError{Reason: tlsPolicyTargetNotFound, Message: "target ServiceImport does not exist"}
		}
	}
	condition := metav1.Condition{Type: "Accepted", Status: metav1.ConditionTrue, Reason: "Accepted",
		Message: "Hub TLS configuration accepted; certificate trust and traffic are verified independently"}
	if resolution != nil {
		condition.Status, condition.Reason, condition.Message = metav1.ConditionFalse, "Invalid", resolution.Error()
		switch resolution.Reason {
		case tlsPolicyTargetNotFound:
			condition.Reason = tlsPolicyTargetNotFound
		case "ConflictingTLSPolicies":
			condition.Reason = "Conflicted"
		}
	}
	return condition, nil
}

func (r *Reconciler) tlsPolicyAttached(ctx context.Context, gateway *gatewayv1.Gateway, route *gatewayv1.HTTPRoute,
	classes map[string]*gatewayv1.GatewayClass, namespaces map[string]*corev1.Namespace) (bool, error) {
	for _, parent := range route.Spec.ParentRefs {
		key, recognized := gatewayresolver.GatewayParentKey(route.Namespace, parent)
		if !recognized || key != client.ObjectKeyFromObject(gateway) {
			continue
		}
		if gateway.DeletionTimestamp != nil || !isHTTPSGateway(gateway) ||
			gatewayresolver.ValidateListener(gateway.Spec.Listeners[0], gateway.Spec, true) != nil ||
			len(gateway.Spec.Addresses) != 0 || gateway.Spec.Infrastructure != nil {
			continue
		}
		config, err := annotations.ParseGatewayConfig(gateway.Annotations)
		if err != nil || config.WAFPolicyID != "" {
			continue
		}
		classKey := string(gateway.Spec.GatewayClassName)
		class, seen := classes[classKey]
		if !seen {
			class = &gatewayv1.GatewayClass{}
			if err := r.APIReader.Get(ctx, client.ObjectKey{Name: classKey}, class); err != nil {
				if apierrors.IsNotFound(err) {
					classes[classKey] = nil
					continue
				}
				return false, err
			}
			classes[classKey] = class
		}
		if class == nil || class.Spec.ControllerName != gatewayv1.GatewayController(objectmeta.GatewayAPIControllerName) || !gatewayClassAccepted(class) {
			continue
		}
		namespace, seen := namespaces[route.Namespace]
		if !seen {
			namespace = &corev1.Namespace{}
			if err := r.APIReader.Get(ctx, client.ObjectKey{Name: route.Namespace}, namespace); err != nil {
				return false, err
			}
			namespaces[route.Namespace] = namespace
		}
		attachments, err := gatewayresolver.ResolveAttachments(gateway, route, parent, namespace.Labels, true)
		if err == nil && len(attachments) != 0 {
			return true, nil
		}
	}
	return false, nil
}
