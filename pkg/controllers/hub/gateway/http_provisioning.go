/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gateway

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"go.goms.io/fleet-networking/pkg/annotations"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewaymodel"
	"go.goms.io/fleet-networking/pkg/providers/azure/frontdoor"
)

// applyHTTPPreviewStatus updates Gateway/listener readiness and addresses from
// provisioning results matching the current identity, generation and model.
// It revalidates uncached intent before publishing readiness; the caller persists status.
func (r *Reconciler) applyHTTPPreviewStatus(ctx context.Context, gateway *gatewayv1.Gateway,
	model *gatewaymodel.GlobalGateway, staging *gatewayStaging) (bool, error) {
	if staging == nil || staging.http == nil || gateway.UID != staging.uid || gateway.Generation != staging.generation {
		return false, nil
	}
	if model == nil || !reflect.DeepEqual(*model, staging.model) {
		// Unprotected HTTP discards stale results. TLS/WAF intent changes also
		// request guarded suspension because protection may have been revoked.
		wasProtected := isHTTPSModel(staging.model) || staging.model.WAFPolicyID != ""
		_, hasWAFAnnotation := gateway.Annotations[annotations.AFDWAFPolicyIDAnnotation]
		requestsWAF := hasWAFAnnotation || (model != nil && model.WAFPolicyID != "")
		wasProgrammed := staging.err == nil &&
			staging.http.State == frontdoor.HTTPPreviewProgrammed
		if wasProgrammed && (wasProtected || requestsWAF) {
			return false, errProvisioningIntentChanged
		}
		return false, nil
	}
	result := staging.http
	protocol := "HTTP"
	if isHTTPSModel(*model) {
		protocol = gatewaymodel.ProtocolHTTPS
	}
	message := fmt.Sprintf("AFD private %s graph: %s", protocol, result.State)
	if staging.err != nil {
		setHTTPPreviewStatus(gateway, false, "AFD private "+protocol+" provisioning failed: "+staging.err.Error())
		return false, staging.err
	}
	switch result.State {
	case frontdoor.HTTPPreviewStaging, frontdoor.HTTPPreviewPending, frontdoor.HTTPPreviewRouteEnabling,
		frontdoor.HTTPPreviewEndpointEnabling, frontdoor.HTTPPreviewSuspending:
		if approvals := len(result.Staging.Route.Backends.Origins.PendingApprovals); approvals != 0 {
			message += fmt.Sprintf("; AFD Private Link approval is asynchronous; authorized PLS owner must approve %d shared targets", approvals)
		}
		if result.Diagnostic != "" {
			message += "; " + result.Diagnostic
		}
		setHTTPPreviewStatus(gateway, false, message)
		return true, nil
	case frontdoor.HTTPPreviewProgrammed:
		host := result.EndpointHostName
		if len(validation.IsDNS1123Subdomain(host)) != 0 || !strings.HasSuffix(host, ".azurefd.net") {
			err := fmt.Errorf("converged AFD graph has no usable Azure hostname")
			setHTTPPreviewStatus(gateway, false, err.Error())
			return false, err
		}
		// Recheck uncached authorization/source identities after external work and
		// on every status retry. This is not a transactional Kubernetes/ARM snapshot.
		current, err := r.currentProvisioningIntent(ctx, gateway, *model, staging.owner.HubUID)
		if err == nil {
			_, err = r.boundOwner(current, staging.owner.HubUID)
		}
		if err == nil && !controllerutil.ContainsFinalizer(current, objectmeta.GatewayAFDCleanupFinalizer) {
			err = fmt.Errorf("Gateway cleanup ownership was lost during HTTP provisioning")
		}
		if err != nil {
			setHTTPPreviewStatus(gateway, false, "AFD ready evidence is no longer current: "+err.Error())
			return false, err
		}
		setHTTPPreviewStatus(gateway, true, httpReadyMessage(*model, protocol))
		gateway.Status.Addresses = []gatewayv1.GatewayStatusAddress{{Type: ptr.To(gatewayv1.HostnameAddressType), Value: host}}
		return true, nil
	default:
		err := fmt.Errorf("AFD provider returned unknown HTTP provisioning state %q", result.State)
		setHTTPPreviewStatus(gateway, false, err.Error())
		return false, err
	}
}

func (r *Reconciler) suspendPostProvisioningProtection(ctx context.Context, gateway *gatewayv1.Gateway,
	staging *gatewayStaging, cause error) (bool, error) {
	if cause == nil || staging == nil || staging.err != nil || staging.http == nil ||
		staging.http.State != frontdoor.HTTPPreviewProgrammed {
		return false, cause
	}
	// Provider success does not turn a later Kubernetes read failure into revocation.
	suspended, err := r.suspendChangedProtection(ctx, gateway, staging.model, cause)
	return gatewayIsolationObserved(suspended), err
}

func httpReadyMessage(model gatewaymodel.GlobalGateway, protocol string) string {
	// A byte budget also satisfies the Gateway API's 32,768-character limit.
	const messageLimit = 32768
	dependency := "Private Link approval"
	if protocol == gatewaymodel.ProtocolHTTPS {
		dependency = "certificate trust"
	}
	message := fmt.Sprintf("Observed complete enabled AFD Premium private %s configuration; %s, edge propagation and live application health are independent", protocol, dependency)
	seen := make(map[string]bool)
	var degraded []gatewaymodel.Backend
	excluded := 0
	for _, route := range model.Routes {
		for _, rule := range route.Rules {
			for _, backend := range rule.Backends {
				key := backend.Namespace + "/" + backend.Name
				if seen[key] {
					continue
				}
				seen[key] = true
				if len(backend.ExcludedOrigins) == 0 {
					continue
				}
				degraded = append(degraded, backend)
				excluded += len(backend.ExcludedOrigins)
			}
		}
	}
	if len(degraded) == 0 {
		return message
	}
	message += fmt.Sprintf("; reduced capacity: %d degraded backends, %d excluded member bindings", len(degraded), excluded)
	if protocol == gatewaymodel.ProtocolHTTPS {
		// HTTP diagnostics describe eligibility, not HTTPS's member-isolation guarantee.
		message += " verified absent from owned origin inventory"
	}
	omittedFormat := "; %d additional degraded backends omitted"
	omittedBudget := len(fmt.Sprintf(omittedFormat, len(degraded)))
	for i, backend := range degraded {
		details := backend.ExcludedOrigins[:min(5, len(backend.ExcludedOrigins))]
		detail := fmt.Sprintf("; degraded %s/%s: %d eligible origins, %d excluded members (showing %d): %v",
			backend.Namespace, backend.Name, len(backend.Origins), len(backend.ExcludedOrigins), len(details), details)
		if len(message)+len(detail)+omittedBudget > messageLimit {
			return message + fmt.Sprintf(omittedFormat, len(degraded)-i)
		}
		message += detail
	}
	return message
}

func setHTTPPreviewStatus(gateway *gatewayv1.Gateway, ready bool, message string) {
	status, reason := metav1.ConditionFalse, string(gatewayv1.GatewayReasonPending)
	if ready {
		status, reason = metav1.ConditionTrue, string(gatewayv1.GatewayReasonProgrammed)
	}
	gateway.Status.Addresses = nil
	condition := metav1.Condition{Type: string(gatewayv1.GatewayConditionProgrammed), Status: status, Reason: reason,
		Message: message, ObservedGeneration: gateway.Generation}
	meta.SetStatusCondition(&gateway.Status.Conditions, condition)
	for i := range gateway.Status.Listeners {
		meta.SetStatusCondition(&gateway.Status.Listeners[i].Conditions, condition)
	}
}

func preserveProgrammedTransitions(gateway, before *gatewayv1.Gateway) {
	preserve := func(current, previous []metav1.Condition) {
		condition := meta.FindStatusCondition(current, string(gatewayv1.GatewayConditionProgrammed))
		old := meta.FindStatusCondition(previous, string(gatewayv1.GatewayConditionProgrammed))
		if condition != nil && old != nil && condition.Status == old.Status {
			condition.LastTransitionTime = old.LastTransitionTime
		}
	}
	preserve(gateway.Status.Conditions, before.Status.Conditions)
	for i := range gateway.Status.Listeners {
		for _, previous := range before.Status.Listeners {
			if gateway.Status.Listeners[i].Name == previous.Name {
				preserve(gateway.Status.Listeners[i].Conditions, previous.Conditions)
			}
		}
	}
}

func (r *Reconciler) suspendEndpoint(ctx context.Context, owner frontdoor.GatewayOwner) (frontdoor.EndpointSuspensionResult, error) {
	if r.HTTPProvisioner != nil {
		return r.HTTPProvisioner.WithdrawHTTPPreview(ctx, owner)
	}
	if r.GraphStager != nil {
		return r.GraphStager.SuspendEndpoint(ctx, owner)
	}
	return frontdoor.EndpointSuspensionResult{}, fmt.Errorf("AFD endpoint suspension provider is not configured")
}

func (r *Reconciler) suspendUnprogrammableGateway(ctx context.Context, gateway *gatewayv1.Gateway) (*gatewayStaging, error) {
	if !controllerutil.ContainsFinalizer(gateway, objectmeta.GatewayAFDCleanupFinalizer) {
		return nil, nil
	}
	staging := &gatewayStaging{uid: gateway.UID, generation: gateway.Generation, invalid: true,
		suspension: &frontdoor.EndpointSuspensionResult{}}
	owner, err := r.unprogrammableOwner(ctx, gateway)
	if err != nil {
		// An earlier invalid model is not current authorization to withdraw when
		// its revalidation fails or the intent has recovered.
		staging.err = err
		return staging, err
	}
	start := time.Now()
	*staging.suspension, staging.err = r.suspendEndpoint(ctx, owner)
	r.recordGraphOperation(gateway, graphSuspendInvalid, time.Since(start), staging.err)
	return staging, staging.err
}

func (r *Reconciler) unprogrammableOwner(ctx context.Context, gateway *gatewayv1.Gateway) (frontdoor.GatewayOwner, error) {
	if r.APIReader == nil || r.ProfileCleanup == nil || gateway.UID == "" {
		return frontdoor.GatewayOwner{}, fmt.Errorf("uncached reader, cleanup provider and existing identity are required before endpoint suspension")
	}
	hubUID, err := r.provisioningHubUID(ctx)
	if err != nil {
		return frontdoor.GatewayOwner{}, err
	}
	current, class, err := r.currentGatewayIdentity(ctx, gateway, hubUID)
	if err != nil {
		return frontdoor.GatewayOwner{}, err
	}
	if !controllerutil.ContainsFinalizer(current, objectmeta.GatewayAFDCleanupFinalizer) {
		return frontdoor.GatewayOwner{}, errProvisioningIntentChanged
	}
	actual, err := resolveGateway(ctx, r.APIReader, current.DeepCopy(), class)
	if err != nil {
		return frontdoor.GatewayOwner{}, err
	}
	if actual != nil {
		return frontdoor.GatewayOwner{}, errProvisioningIntentChanged
	}
	if err := ctx.Err(); err != nil {
		return frontdoor.GatewayOwner{}, err
	}
	return r.boundOwner(current, hubUID)
}
