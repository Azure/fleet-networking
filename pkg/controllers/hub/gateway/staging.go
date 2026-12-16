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
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/klog/v2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"go.goms.io/fleet-networking/pkg/annotations"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewaymodel"
	"go.goms.io/fleet-networking/pkg/providers/azure/frontdoor"
)

type gatewayStaging struct {
	uid        types.UID
	generation int64
	model      gatewaymodel.GlobalGateway
	result     frontdoor.DisabledGraphStagingResult
	http       *frontdoor.HTTPPreviewProvisioningResult
	owner      frontdoor.GatewayOwner
	invalid    bool
	suspension *frontdoor.EndpointSuspensionResult
	denial     *referenceDenial
	err        error
}

func (r *Reconciler) stageGraph(ctx context.Context, gateway *gatewayv1.Gateway) (*gatewayStaging, error) {
	if r.GraphStager == nil && r.HTTPProvisioner == nil {
		return nil, nil
	}
	if r.HTTPProvisioner != nil {
		var class gatewayv1.GatewayClass
		if err := r.Client.Get(ctx, client.ObjectKey{Name: string(gateway.Spec.GatewayClassName)}, &class); err != nil {
			return nil, client.IgnoreNotFound(err)
		}
		if class.Spec.ControllerName != gatewayv1.GatewayController(objectmeta.GatewayAPIControllerName) {
			return nil, nil
		}
		if !gatewayClassAccepted(&class) {
			return r.suspendUnprogrammableGateway(ctx, gateway)
		}
	}
	// Namespace denial must not wait for backend resolution or a complete model.
	if staging, err := r.suspendDeniedReferences(ctx, gateway); staging != nil || err != nil {
		if staging != nil {
			return staging, err
		}
		// A failed authorization scan is not a confirmed denial.
		return nil, err
	}
	var class gatewayv1.GatewayClass
	if err := r.Client.Get(ctx, client.ObjectKey{Name: string(gateway.Spec.GatewayClassName)}, &class); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if class.Spec.ControllerName != gatewayv1.GatewayController(objectmeta.GatewayAPIControllerName) {
		return nil, nil
	}
	model, err := r.resolve(ctx, gateway.DeepCopy(), &class)
	if err != nil {
		return nil, err
	}
	if model == nil {
		if r.HTTPProvisioner != nil {
			return r.suspendUnprogrammableGateway(ctx, gateway)
		}
		return nil, nil
	}
	klog.FromContext(ctx).V(2).Info("Resolved Gateway desired graph", "routes", len(model.Routes))
	if len(model.Routes) == 0 {
		return r.suspendEmptyGateway(ctx, gateway, *model)
	}
	staging := &gatewayStaging{uid: gateway.UID, generation: gateway.Generation, model: *model}
	if r.HTTPProvisioner != nil {
		staging.http = &frontdoor.HTTPPreviewProvisioningResult{}
	}
	owner, err := r.prepareProvisioning(ctx, gateway, *model)
	if err != nil {
		// Preparation revalidates intent after resolution, before the provider runs.
		suspended, suspendErr := r.suspendChangedProtection(ctx, gateway, *model, err)
		if suspended != nil {
			return suspended, suspendErr
		}
		staging.err = suspendErr
		return staging, suspendErr
	}
	start := time.Now()
	if r.HTTPProvisioner != nil {
		staging.owner = owner
		*staging.http, staging.err = r.HTTPProvisioner.ReconcileHTTPPreview(ctx, owner, *model)
		r.recordGraphOperation(gateway, graphReconcileHTTP, time.Since(start), staging.err)
		return staging, staging.err
	}
	staging.result, staging.err = r.GraphStager.StageDisabledGraph(ctx, owner, *model)
	r.recordGraphOperation(gateway, graphStageDisabled, time.Since(start), staging.err)
	return staging, staging.err
}

// Failed observations authorize retries, not withdrawal. Revalidate a confirmed
// intent change and cleanup ownership before suspending a TLS/WAF endpoint.
func (r *Reconciler) suspendChangedProtection(ctx context.Context, expected *gatewayv1.Gateway,
	model gatewaymodel.GlobalGateway, cause error) (*gatewayStaging, error) {
	if r.HTTPProvisioner == nil || !errors.Is(cause, errProvisioningIntentChanged) {
		return nil, cause
	}

	hubUID, err := r.provisioningHubUID(ctx)
	if err != nil {
		return nil, errors.Join(cause, err)
	}
	current, class, err := r.currentGatewayIdentity(ctx, expected, hubUID)
	if err != nil {
		return nil, errors.Join(cause, err)
	}
	if !controllerutil.ContainsFinalizer(current, objectmeta.GatewayAFDCleanupFinalizer) {
		return nil, cause
	}
	_, hadWAFAnnotation := expected.Annotations[annotations.AFDWAFPolicyIDAnnotation]
	_, hasWAFAnnotation := current.Annotations[annotations.AFDWAFPolicyIDAnnotation]
	requiresWAF := hadWAFAnnotation || hasWAFAnnotation || model.WAFPolicyID != ""
	// Invalid/mixed intent can leave HTTPS serving; check every listener.
	requiresTLS := slices.ContainsFunc(current.Spec.Listeners, func(listener gatewayv1.Listener) bool {
		return listener.Protocol == gatewayv1.HTTPSProtocolType
	})
	if !requiresTLS && !requiresWAF {
		return nil, cause
	}
	actual, err := resolveGateway(ctx, r.APIReader, current.DeepCopy(), class)
	if err != nil {
		return nil, errors.Join(cause, err)
	}
	if actual != nil && reflect.DeepEqual(*actual, model) {
		// Intent can recover between the first observation and withdrawal checks.
		return nil, cause
	}
	owner, err := r.boundOwner(current, hubUID)
	if err != nil {
		return nil, errors.Join(cause, err)
	}
	start := time.Now()
	suspension, suspendErr := r.suspendEndpoint(ctx, owner)
	r.recordGraphOperation(current, graphSuspendChangedProtection, time.Since(start), suspendErr)
	logGatewayProtectionSuspension(ctx, graphSuspendChangedProtection, suspension, cause, suspendErr)
	staging := &gatewayStaging{uid: current.UID, generation: current.Generation, invalid: true, suspension: &suspension, err: suspendErr}
	return staging, errors.Join(cause, suspendErr)
}

func applyGraphStaging(gateway *gatewayv1.Gateway, model *gatewaymodel.GlobalGateway, staging *gatewayStaging) {
	if staging == nil || gateway.UID != staging.uid || gateway.Generation != staging.generation {
		return
	}
	if staging.invalid {
		if model == nil {
			message := fmt.Sprintf("AFD endpoint suspension: %s; current intent cannot be programmed", staging.suspension.State)
			if staging.err != nil {
				message = "AFD endpoint suspension failed: " + staging.err.Error()
			}
			setHTTPPreviewStatus(gateway, false, message)
		}
		return
	}
	if model == nil || !reflect.DeepEqual(*model, staging.model) || staging.http != nil {
		return
	}
	pending := meta.FindStatusCondition(gateway.Status.Conditions, string(gatewayv1.GatewayConditionProgrammed))
	if pending == nil {
		return
	}
	if staging.suspension != nil {
		if staging.err != nil {
			pending.Message = "AFD endpoint suspension failed: " + staging.err.Error()
		} else {
			pending.Message = fmt.Sprintf("AFD endpoint suspension: %s; no effective routes; ingress is not programmed", staging.suspension.State)
		}
		setHTTPPreviewStatus(gateway, false, pending.Message)
		return
	}
	if staging.err != nil {
		pending.Message = "AFD disabled graph staging failed: " + staging.err.Error()
		return
	}
	result := staging.result
	pending.Message = fmt.Sprintf("AFD disabled graph staging: roots=%s, route=%s, backends=%s, inventoryVerified=%t, staleOriginsPending=%d; disabled-only staging does not enable traffic; no address is published",
		result.Roots.State, result.Route.State, result.Route.Backends.State, result.InventoryVerified, result.StaleOriginsPending)
	if result.Diagnostic != "" {
		pending.Message += "; " + result.Diagnostic
	}
	if approvals := len(result.Route.Backends.Origins.PendingApprovals); approvals != 0 {
		pending.Message += fmt.Sprintf("; AFD Private Link approval is asynchronous; authorized PLS owner must approve %d shared targets", approvals)
	}
}
