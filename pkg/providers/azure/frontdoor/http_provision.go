/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package frontdoor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cdn/armcdn/v2"
	"k8s.io/utils/ptr"

	"go.goms.io/fleet-networking/pkg/common/azureerrors"
	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewaymodel"
)

// HTTPPreviewProvisioningState describes observed graph progress, not HTTP proof.
type HTTPPreviewProvisioningState string

// Activation requires separate endpoint and route observations. Programmed
// verifies accepted, configured ARM resources, not edge propagation or health.
const (
	HTTPPreviewStaging          HTTPPreviewProvisioningState = "Staging"
	HTTPPreviewPending          HTTPPreviewProvisioningState = "Pending"
	HTTPPreviewRouteEnabling    HTTPPreviewProvisioningState = "RouteEnabling"
	HTTPPreviewEndpointEnabling HTTPPreviewProvisioningState = "EndpointEnabling"
	HTTPPreviewSuspending       HTTPPreviewProvisioningState = "Suspending"
	HTTPPreviewProgrammed       HTTPPreviewProvisioningState = "Programmed"
)

// HTTPPreviewProvisioningResult publishes a hostname only for a verified enabled
// graph. Programmed is ARM convergence, not measured application health.
type HTTPPreviewProvisioningResult struct {
	State            HTTPPreviewProvisioningState
	EndpointHostName string
	Staging          DisabledGraphStagingResult
	Suspension       EndpointSuspensionResult
	Diagnostic       string
}

// graphMismatchError identifies affirmative configuration/approval evidence.
// In HTTP mode, SDK, cancellation and ambiguous inventory errors do not
// authorize suspension. Failed ARM reads never authorize extra suspension.
type graphMismatchError struct{ message string }

func (e *graphMismatchError) Error() string { return e.message }

func graphMismatch(format string, args ...interface{}) error {
	return &graphMismatchError{message: fmt.Sprintf(format, args...)}
}

// armReadError distinguishes failed reads from unsafe observations and ambiguous
// writes while preserving SDK/context error identity through provisioning helpers.
type armReadError struct{ error }

func (e *armReadError) Unwrap() error { return e.error }

// ReconcileHTTPPreview maintains the gated private HTTP graph with at most one
// graph write and a 30-second graph budget, without LRO polling. TLS/WAF errors,
// except failed ARM reads, trigger separately bounded safety suspension.
// Callers must first persist cleanup ownership/finalizers and revalidate current
// authorization. The enabled manager injects this lifecycle; live platform and
// traffic proof remain separate.
// Sequential ARM reads do not exclude concurrent writers; the owned profile must
// be exclusively controller-managed.
func (p *RouteProvisioner) ReconcileHTTPPreview(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway) (result HTTPPreviewProvisioningResult, reconcileErr error) {
	if err := ctx.Err(); err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	if err := p.validateGraphClients(); err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	graph, err := BuildHTTPPreviewRequests(p.backends.roots.scope, owner, model)
	if err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	// Exhausting the graph budget must not consume the safety suspension's budget.
	suspensionCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	usesTLS := model.Listeners[0].Protocol == gatewaymodel.ProtocolHTTPS
	usesWAF := model.WAFPolicyID != ""
	requiresProtection := usesTLS || usesWAF
	defer p.suspendUnverifiedProtection(suspensionCtx, owner, requiresProtection, &result, &reconcileErr)
	profile, endpoint, found, err := p.backends.observeRoots(ctx, owner, graph.Roots)
	if err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	if !found {
		return p.reconcileUnreadyHTTPRoots(ctx, owner, model, profile)
	}
	endpointState := ptr.Deref(endpoint.Properties.EnabledState, "")
	converged, err := endpointReadyForHTTP(endpoint)
	if err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	if !converged {
		return HTTPPreviewProvisioningResult{State: HTTPPreviewPending, Diagnostic: endpointProgress(endpoint)}, nil
	}
	scope, roots := p.backends.roots.scope, graph.Roots
	route, err := p.routes.Get(ctx, scope.ResourceGroup, roots.ProfileName, roots.EndpointName, graph.RouteName, nil)
	if ctx.Err() != nil {
		return HTTPPreviewProvisioningResult{}, &armReadError{ctx.Err()}
	}
	if azureerrors.IsNotFound(err) {
		if endpointState == armcdn.EnabledStateEnabled {
			return p.suspendHTTPPreview(ctx, owner, "owned HTTP route is absent")
		}
		return p.stageHTTPPreview(ctx, owner, model)
	}
	if err != nil {
		return HTTPPreviewProvisioningResult{}, &armReadError{fmt.Errorf("observe HTTP activation route: %w", err)}
	}
	if err := verifyRouteIdentity(graph, route.Route); err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	routeState := ptr.Deref(route.Properties.EnabledState, "")
	if routeState != armcdn.EnabledStateEnabled && routeState != armcdn.EnabledStateDisabled {
		return HTTPPreviewProvisioningResult{}, fmt.Errorf("HTTP route has unknown enabled state %q", routeState)
	}
	if endpointState == armcdn.EnabledStateDisabled && routeState == armcdn.EnabledStateDisabled {
		return p.activateStagedHTTPEndpoint(ctx, owner, model, graph, endpoint)
	}
	_, err = p.observeHTTPInventoryWithTopology(ctx, owner, model, graph, endpointState, routeState, true)
	if err != nil {
		return p.reconcileHTTPInventoryChange(ctx, owner, model, graph, endpointState, requiresProtection, err)
	}
	pendingActivation, err := bootstrapEndpoint(endpoint)
	if err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	if endpointState == armcdn.EnabledStateDisabled || pendingActivation {
		if err := ctx.Err(); err != nil {
			return HTTPPreviewProvisioningResult{}, err
		}
		parameters, err := endpointActivationParameters(endpoint)
		if err != nil {
			return HTTPPreviewProvisioningResult{}, err
		}
		if _, err := p.backends.roots.endpoints.BeginUpdate(ctx, scope.ResourceGroup, roots.ProfileName, roots.EndpointName, parameters, nil); err != nil {
			return HTTPPreviewProvisioningResult{}, fmt.Errorf("enable verified private HTTP endpoint: %w", err)
		}
		return httpPreviewProgress(ctx, HTTPPreviewEndpointEnabling)
	}
	if routeState == armcdn.EnabledStateDisabled {
		return p.enableHTTPRoute(ctx, graph)
	}
	if err := ctx.Err(); err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	return HTTPPreviewProvisioningResult{State: HTTPPreviewProgrammed,
		EndpointHostName: *endpoint.Properties.HostName}, nil
}

func (p *RouteProvisioner) reconcileHTTPInventoryChange(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway, graph HTTPPreviewRequests, endpointState armcdn.EnabledState,
	requiresProtection bool, err error) (HTTPPreviewProvisioningResult, error) {
	var wafChange *wafPolicyChange
	if errors.As(err, &wafChange) {
		if endpointState == armcdn.EnabledStateEnabled {
			return p.suspendHTTPPreview(ctx, owner, wafChange.Error())
		}
		if err := p.reconcileWAFPolicy(ctx, owner, graph, wafChange); err != nil {
			return HTTPPreviewProvisioningResult{}, err
		}
		return HTTPPreviewProvisioningResult{State: HTTPPreviewPending, Diagnostic: wafChange.Error()}, nil
	}
	var change *originTopologyChange
	if errors.As(err, &change) {
		return p.reconcileOriginTopology(ctx, owner, model, graph, endpointState, change)
	}
	var mismatch *graphMismatchError
	if !errors.As(err, &mismatch) {
		return httpInventoryProgress(ctx, err, requiresProtection, endpointState)
	}
	if endpointState == armcdn.EnabledStateEnabled {
		return p.suspendHTTPPreview(ctx, owner, err.Error())
	}
	staged, stageErr := p.stageHTTPPreview(ctx, owner, model)
	if stageErr != nil {
		return HTTPPreviewProvisioningResult{}, fmt.Errorf("restage HTTP graph after %s: %w", err.Error(), stageErr)
	}
	staged.Diagnostic = err.Error()
	return staged, nil
}

func (p *RouteProvisioner) suspendUnverifiedProtection(ctx context.Context, owner GatewayOwner, requiresProtection bool,
	result *HTTPPreviewProvisioningResult, reconcileErr *error) {
	var readErr *armReadError
	// No unsafe state was proved by a failed read; leave AFD unchanged and retry.
	if !requiresProtection || *reconcileErr == nil || errors.As(*reconcileErr, &readErr) {
		return
	}
	suspension, err := p.SuspendEndpoint(ctx, owner)
	*result = HTTPPreviewProvisioningResult{State: HTTPPreviewSuspending, Suspension: suspension, Diagnostic: "TLS/WAF protection could not be verified"}
	*reconcileErr = errors.Join(*reconcileErr, err)
}

func httpInventoryProgress(ctx context.Context, err error, requiresProtection bool, endpointState armcdn.EnabledState) (HTTPPreviewProvisioningResult, error) {
	if errors.Is(err, errInventoryPending) {
		// Pending inventory cannot verify the complete graph for active TLS/WAF.
		if requiresProtection && endpointState == armcdn.EnabledStateEnabled {
			return HTTPPreviewProvisioningResult{}, err
		}
		return HTTPPreviewProvisioningResult{State: HTTPPreviewPending, Diagnostic: err.Error()}, ctx.Err()
	}
	return HTTPPreviewProvisioningResult{}, err
}

// VerifyEnabledHTTPPreview reads the complete owned enabled graph without
// provisioning, suspension or approval writes. Its hostname proves ARM
// configuration convergence only; callers must independently prove HTTP delivery.
func (p *RouteProvisioner) VerifyEnabledHTTPPreview(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := p.validateGraphClients(); err != nil {
		return "", err
	}
	graph, err := BuildHTTPPreviewRequests(p.backends.roots.scope, owner, model)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, endpoint, found, err := p.backends.observeRoots(ctx, owner, graph.Roots)
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("owned AFD roots are not yet available for enabled-graph verification")
	}
	ready, err := endpointConverged(endpoint.Properties, armcdn.EnabledStateEnabled)
	if err != nil {
		return "", err
	}
	if !ready {
		return "", fmt.Errorf("owned AFD endpoint is not enabled and converged")
	}
	pendingActivation, err := bootstrapEndpoint(endpoint)
	if err != nil {
		return "", err
	}
	if pendingActivation {
		return "", fmt.Errorf("owned AFD endpoint activation has not been recorded")
	}
	if _, err := p.observeHTTPInventory(ctx, owner, model, graph, armcdn.EnabledStateEnabled, armcdn.EnabledStateEnabled); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return *endpoint.Properties.HostName, nil
}

func (p *RouteProvisioner) reconcileUnreadyHTTPRoots(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway, profile armcdn.Profile) (HTTPPreviewProvisioningResult, error) {
	usesTLS := model.Listeners[0].Protocol == gatewaymodel.ProtocolHTTPS
	usesWAF := model.WAFPolicyID != ""
	requiresProtection := usesTLS || usesWAF
	if !requiresProtection || profile.ID == nil {
		return p.stageHTTPPreview(ctx, owner, model)
	}
	result, err := p.suspendHTTPPreview(ctx, owner, fmt.Sprintf(
		"owned AFD profile pending (provisioning=%s, resource=%s); TLS/WAF protection cannot be verified",
		ptr.Deref(profile.Properties.ProvisioningState, ""), ptr.Deref(profile.Properties.ResourceState, "")))
	if result.Suspension.State == EndpointAbsent || result.Suspension.State == EndpointSuspended {
		// Fresh provisioning and already isolated endpoints can wait asynchronously.
		result.State = HTTPPreviewPending
	}
	return result, err
}

func (p *RouteProvisioner) stageHTTPPreview(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway) (HTTPPreviewProvisioningResult, error) {
	staged, err := p.StageDisabledGraph(ctx, owner, model)
	if err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	diagnostic := fmt.Sprintf("roots=%s", staged.Roots.State)
	if staged.Roots.Diagnostic != "" {
		diagnostic += "; " + staged.Roots.Diagnostic
	}
	if staged.Route.State != "" {
		diagnostic += fmt.Sprintf("; route=%s", staged.Route.State)
	}
	if staged.Route.Backends.State != "" {
		diagnostic += fmt.Sprintf("; backends=%s", staged.Route.Backends.State)
	}
	if staged.Route.Backends.State == PrivateBackendsStaged {
		diagnostic += "; private backend configuration is incomplete; Private Link approval is verified independently"
	}
	if staged.Diagnostic != "" {
		diagnostic += "; " + staged.Diagnostic
	}
	return HTTPPreviewProvisioningResult{State: HTTPPreviewStaging, Staging: staged, Diagnostic: diagnostic}, nil
}

func (p *RouteProvisioner) activateStagedHTTPEndpoint(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway, graph HTTPPreviewRequests, endpoint armcdn.AFDEndpoint) (HTTPPreviewProvisioningResult, error) {
	staged, err := p.stageHTTPPreview(ctx, owner, model)
	if err != nil || !staged.Staging.InventoryVerified {
		return staged, err
	}
	if err := ctx.Err(); err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	scope, roots := p.backends.roots.scope, graph.Roots
	parameters, err := endpointActivationParameters(endpoint)
	if err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	if _, err := p.backends.roots.endpoints.BeginUpdate(ctx, scope.ResourceGroup, roots.ProfileName, roots.EndpointName, parameters, nil); err != nil {
		return HTTPPreviewProvisioningResult{}, fmt.Errorf("enable verified private HTTP endpoint: %w", err)
	}
	result, err := httpPreviewProgress(ctx, HTTPPreviewEndpointEnabling)
	result.Staging = staged.Staging
	return result, err
}

func (p *RouteProvisioner) enableHTTPRoute(ctx context.Context, graph HTTPPreviewRequests) (HTTPPreviewProvisioningResult, error) {
	if err := ctx.Err(); err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}

	scope, roots := p.backends.roots.scope, graph.Roots
	parameters := armcdn.RouteUpdateParameters{Properties: &armcdn.RouteUpdatePropertiesParameters{
		EnabledState: ptr.To(armcdn.EnabledStateEnabled),
	}}
	if _, err := p.routes.BeginUpdate(ctx, scope.ResourceGroup, roots.ProfileName, roots.EndpointName, graph.RouteName, parameters, nil); err != nil {
		return HTTPPreviewProvisioningResult{}, fmt.Errorf("enable verified private HTTP route: %w", err)
	}
	return httpPreviewProgress(ctx, HTTPPreviewRouteEnabling)
}

func (p *RouteProvisioner) reconcileOriginTopology(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway, graph HTTPPreviewRequests, state armcdn.EnabledState,
	change *originTopologyChange) (HTTPPreviewProvisioningResult, error) {
	if model.Listeners[0].Protocol == gatewaymodel.ProtocolHTTPS && len(change.stale) != 0 {
		if len(change.missing) == len(graph.Backends.OriginGroups[0].Origins) {
			// A route-associated group cannot lose its last origin. Stage a replacement
			// under observed Disabled ingress before returning to stale-origin pruning.
			if state != armcdn.EnabledStateDisabled {
				return p.suspendHTTPPreview(ctx, owner, "TLS full-origin replacement requires suspended ingress; "+change.Error())
			}
			return p.stageHTTPPreview(ctx, owner, model)
		}
		// Once a desired origin exists, stale-first cleanup cannot empty the group.
		blocked, err := p.pruneStaleOriginUnderState(ctx, owner, graph, change.stale, state)
		if err != nil {
			return HTTPPreviewProvisioningResult{}, err
		}
		if blocked && state == armcdn.EnabledStateEnabled {
			return HTTPPreviewProvisioningResult{}, fmt.Errorf("TLS member isolation blocked by a pending stale-origin operation: %w", errInventoryPending)
		}
		return HTTPPreviewProvisioningResult{State: HTTPPreviewPending, Diagnostic: "TLS member isolation pending observed origin absence; " + change.Error()}, ctx.Err()
	}
	if len(change.missing) != 0 {
		_, endpoint, found, err := p.backends.observeRoots(ctx, owner, graph.Roots)
		if err != nil {
			return HTTPPreviewProvisioningResult{}, err
		}
		if !found || ptr.Deref(endpoint.Properties.EnabledState, "") != state {
			return HTTPPreviewProvisioningResult{}, fmt.Errorf("owned endpoint changed before origin membership update")
		}
		ready, err := endpointReadyForHTTP(endpoint)
		if err != nil {
			return HTTPPreviewProvisioningResult{}, err
		}
		if !ready {
			return HTTPPreviewProvisioningResult{}, fmt.Errorf("owned endpoint is not configured before origin membership update")
		}
		plan, err := PlanBackends(model)
		if err != nil {
			return HTTPPreviewProvisioningResult{}, err
		}
		i := change.missing[0]
		group := graph.Backends.OriginGroups[0]
		// Add replacement bindings first, preserving traffic to remaining members.
		if _, _, err := p.backends.ensureOrigin(ctx, graph.Roots, group.Name, plan.OriginGroups[0].Origins[i], group.Origins[i]); err != nil {
			return HTTPPreviewProvisioningResult{}, err
		}
	} else if _, err := p.pruneStaleOriginUnderState(ctx, owner, graph, change.stale, state); err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	return HTTPPreviewProvisioningResult{State: HTTPPreviewPending, Diagnostic: change.Error()}, ctx.Err()
}

func (p *RouteProvisioner) suspendHTTPPreview(ctx context.Context, owner GatewayOwner, diagnostic string) (HTTPPreviewProvisioningResult, error) {
	suspended, err := p.SuspendEndpoint(ctx, owner)
	if err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	return HTTPPreviewProvisioningResult{State: HTTPPreviewSuspending, Suspension: suspended, Diagnostic: diagnostic}, nil
}

func httpPreviewProgress(ctx context.Context, state HTTPPreviewProvisioningState) (HTTPPreviewProvisioningResult, error) {
	if err := ctx.Err(); err != nil {
		return HTTPPreviewProvisioningResult{}, err
	}
	return HTTPPreviewProvisioningResult{State: state}, nil
}
