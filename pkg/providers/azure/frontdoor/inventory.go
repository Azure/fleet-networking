/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package frontdoor

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cdn/armcdn/v2"
	"k8s.io/utils/ptr"

	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewaymodel"
)

// resourceInventory tracks full ARM identities, never names alone.
type resourceInventory map[string]bool

var errInventoryPending = errors.New("AFD inventory provisioning is still in progress")

func newResourceInventory(ids ...string) resourceInventory {
	inventory := make(resourceInventory, len(ids))
	for _, id := range ids {
		inventory[strings.ToLower(id)] = false
	}
	return inventory
}

func (inventory resourceInventory) observe(id *string) error {
	if id == nil {
		return fmt.Errorf("AFD inventory resource lacks an ARM identity")
	}
	key := strings.ToLower(*id)
	seen, expected := inventory[key]
	if !expected {
		return graphMismatch("unexpected AFD inventory resource %q; automatic cleanup of this resource is not implemented", *id)
	}
	if seen {
		return fmt.Errorf("duplicate AFD inventory resource %q", *id)
	}
	inventory[key] = true
	return nil
}

func (inventory resourceInventory) complete() error {
	for id, seen := range inventory {
		if !seen {
			return graphMismatch("expected AFD resource %q is missing from complete inventory", id)
		}
	}
	return nil
}

func requireExplicitInventoryPage(collection string, explicit bool) error {
	// Continuation links do not prove an omitted/null page was empty.
	if !explicit {
		return fmt.Errorf("AFD %s inventory lacks an explicit resource array; absence is unconfirmed", collection)
	}
	return nil
}

func (p *RouteProvisioner) verifyInventoryAndFindExtraOrigins(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway, graph HTTPPreviewRequests) ([]armcdn.AFDOrigin, error) {
	return p.observeHTTPInventory(ctx, owner, model, graph, armcdn.EnabledStateDisabled, armcdn.EnabledStateDisabled)
}

func (p *RouteProvisioner) observeHTTPInventory(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway, graph HTTPPreviewRequests,
	endpointState, routeState armcdn.EnabledState) ([]armcdn.AFDOrigin, error) {
	return p.observeHTTPInventoryWithTopology(ctx, owner, model, graph, endpointState, routeState, false)
}

type originTopologyChange struct {
	missing []int
	stale   []armcdn.AFDOrigin
}

func (e *originTopologyChange) Error() string {
	return fmt.Sprintf("private origin membership changing: %d missing, %d retired", len(e.missing), len(e.stale))
}

func (p *RouteProvisioner) observeHTTPInventoryWithTopology(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway, graph HTTPPreviewRequests,
	endpointState, routeState armcdn.EnabledState, topology bool) ([]armcdn.AFDOrigin, error) {
	profile, endpoint, found, err := p.backends.observeRoots(ctx, owner, graph.Roots)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("owned AFD roots unavailable before inventory verification")
	}
	if err := validateAFDDeploymentState(endpoint.Properties.DeploymentStatus); err != nil {
		return nil, err
	}
	converged, err := endpointReadyForHTTP(endpoint)
	if err != nil {
		return nil, err
	}
	if ptr.Deref(endpoint.Properties.EnabledState, "") != endpointState {
		return nil, fmt.Errorf("owned AFD endpoint changed before inventory verification")
	}
	if !converged {
		return nil, errInventoryPending
	}
	bootstrap, err := bootstrapEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	// Later collection properties must not contradict earlier convergence.
	// Sequential reads still cannot exclude subsequent external changes.
	for _, verify := range []func(context.Context, HTTPPreviewRequests) error{
		func(ctx context.Context, graph HTTPPreviewRequests) error {
			return p.verifyEndpointInventory(ctx, graph, endpointState, bootstrap)
		},
		func(ctx context.Context, graph HTTPPreviewRequests) error {
			return p.verifyRouteInventory(ctx, graph, routeState, bootstrap)
		},
		func(ctx context.Context, graph HTTPPreviewRequests) error {
			return p.verifyGroupInventory(ctx, graph, bootstrap)
		},
	} {
		if err := verify(ctx, graph); err != nil {
			return nil, err
		}
	}
	stale, err := p.observeOriginInventory(ctx, owner, model, profile, graph,
		!topology && (endpointState == armcdn.EnabledStateEnabled || routeState == armcdn.EnabledStateEnabled), bootstrap, topology)
	var change *originTopologyChange
	if err != nil && !errors.As(err, &change) {
		return nil, err
	}
	if err := p.verifyUnsupportedInventory(ctx, graph); err != nil {
		return nil, err
	}
	if err := p.verifyWAFPolicyInventory(ctx, graph); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, &armReadError{ctx.Err()}
	}
	return stale, err
}

func (p *RouteProvisioner) verifyEndpointInventory(ctx context.Context, graph HTTPPreviewRequests, state armcdn.EnabledState, bootstrap bool) error {
	scope, roots := p.backends.roots.scope, graph.Roots
	inventory := newResourceInventory(roots.ProfileID + "/afdEndpoints/" + roots.EndpointName)
	pager := p.backends.roots.endpoints.NewListByProfilePager(scope.ResourceGroup, roots.ProfileName, nil)
	for pager.More() {
		if err := ctx.Err(); err != nil {
			return &armReadError{err}
		}
		page, err := pager.NextPage(ctx)
		if err != nil {
			return &armReadError{fmt.Errorf("list AFD endpoint inventory: %w", err)}
		}
		if err := ctx.Err(); err != nil {
			return &armReadError{err}
		}
		if err := requireExplicitInventoryPage("endpoints", page.Value != nil); err != nil {
			return err
		}
		for _, endpoint := range page.Value {
			if endpoint == nil {
				return fmt.Errorf("AFD endpoint inventory contains a nil resource")
			}
			if err := inventory.observe(endpoint.ID); err != nil {
				return err
			}
			if err := verifyEndpointIdentity(roots, *endpoint); err != nil {
				return err
			}
			listedBootstrap, err := bootstrapEndpoint(*endpoint)
			if err != nil {
				return err
			}
			if ptr.Deref(endpoint.Properties.EnabledState, "") != state || listedBootstrap != bootstrap {
				return fmt.Errorf("listed AFD endpoint changed during inventory verification")
			}
			if err := validateAFDDeploymentState(endpoint.Properties.DeploymentStatus); err != nil {
				return err
			}
			converged, err := endpointReadyForHTTP(*endpoint)
			if err != nil {
				return fmt.Errorf("listed AFD endpoint is not converged: %w", err)
			}
			if !converged {
				return errInventoryPending
			}
		}
	}
	return inventory.complete()
}

func (p *RouteProvisioner) verifyRouteInventory(ctx context.Context, graph HTTPPreviewRequests, state armcdn.EnabledState, bootstrap bool) error {
	scope, roots := p.backends.roots.scope, graph.Roots
	inventory := newResourceInventory(roots.ProfileID + "/afdEndpoints/" + roots.EndpointName + "/routes/" + graph.RouteName)
	pager := p.routes.NewListByEndpointPager(scope.ResourceGroup, roots.ProfileName, roots.EndpointName, nil)
	for pager.More() {
		if err := ctx.Err(); err != nil {
			return &armReadError{err}
		}
		page, err := pager.NextPage(ctx)
		if err != nil {
			return &armReadError{fmt.Errorf("list AFD route inventory: %w", err)}
		}
		if err := ctx.Err(); err != nil {
			return &armReadError{err}
		}
		if err := requireExplicitInventoryPage("routes", page.Value != nil); err != nil {
			return err
		}
		for _, route := range page.Value {
			if route == nil {
				return fmt.Errorf("AFD route inventory contains a nil resource")
			}
			if err := inventory.observe(route.ID); err != nil {
				return err
			}
			if err := verifyRouteIdentity(graph, *route); err != nil {
				return err
			}
			enabled := ptr.Deref(route.Properties.EnabledState, "")
			if enabled != armcdn.EnabledStateEnabled && enabled != armcdn.EnabledStateDisabled {
				return fmt.Errorf("listed AFD route has unknown enabled state %q", enabled)
			}
			if enabled != state ||
				!matchesHTTPPreviewRoute(graph.Route.Properties, route.Properties) {
				return graphMismatch("listed AFD route changed during inventory verification")
			}
			if err := verifyInventoryDeployment(route.Properties.ProvisioningState, route.Properties.DeploymentStatus, bootstrap); err != nil {
				return fmt.Errorf("listed AFD route is not converged: %w", err)
			}
		}
	}
	return inventory.complete()
}

func (p *RouteProvisioner) verifyGroupInventory(ctx context.Context, graph HTTPPreviewRequests, bootstrap bool) error {
	scope, roots := p.backends.roots.scope, graph.Roots
	group := graph.Backends.OriginGroups[0]
	inventory := newResourceInventory(roots.ProfileID + "/originGroups/" + group.Name)
	pager := p.backends.groups.NewListByProfilePager(scope.ResourceGroup, roots.ProfileName, nil)
	for pager.More() {
		if err := ctx.Err(); err != nil {
			return &armReadError{err}
		}
		page, err := pager.NextPage(ctx)
		if err != nil {
			return &armReadError{fmt.Errorf("list AFD origin-group inventory: %w", err)}
		}
		if err := ctx.Err(); err != nil {
			return &armReadError{err}
		}
		if err := requireExplicitInventoryPage("origin groups", page.Value != nil); err != nil {
			return err
		}
		for _, actual := range page.Value {
			if actual == nil {
				return fmt.Errorf("AFD origin-group inventory contains a nil resource")
			}
			if err := inventory.observe(actual.ID); err != nil {
				return err
			}
			if err := verifyGroupIdentity(roots, group.Name, *actual); err != nil {
				return err
			}
			if !matchesOriginGroupPolicy(group.Parameters.Properties, actual.Properties) {
				return graphMismatch("listed AFD origin-group policy changed after staging")
			}
			if err := verifyInventoryDeployment(actual.Properties.ProvisioningState, actual.Properties.DeploymentStatus, bootstrap); err != nil {
				return fmt.Errorf("listed AFD origin group is not converged: %w", err)
			}
		}
	}
	return inventory.complete()
}

func (p *RouteProvisioner) observeOriginInventory(ctx context.Context, owner GatewayOwner,
	model gatewaymodel.GlobalGateway, profile armcdn.Profile, graph HTTPPreviewRequests, rejectExtras, bootstrap, topology bool) ([]armcdn.AFDOrigin, error) {
	scope, roots := p.backends.roots.scope, graph.Roots
	group := graph.Backends.OriginGroups[0]
	inventory := newOriginInventory(roots, group)
	inventory.rejectExtras = rejectExtras
	pager := p.backends.origins.NewListByOriginGroupPager(scope.ResourceGroup, roots.ProfileName, group.Name, nil)
	for pager.More() {
		if err := ctx.Err(); err != nil {
			return nil, &armReadError{err}
		}
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, &armReadError{fmt.Errorf("list AFD origin inventory: %w", err)}
		}
		if err := ctx.Err(); err != nil {
			return nil, &armReadError{err}
		}
		if err := requireExplicitInventoryPage("origins", page.Value != nil); err != nil {
			return nil, err
		}
		for _, origin := range page.Value {
			if err := inventory.observe(origin); err != nil {
				return nil, err
			}
		}
	}
	if !topology {
		if err := inventory.seen.complete(); err != nil {
			return nil, err
		}
	}
	origins, err := ObservePrivateOrigins(scope, owner, model, profile, inventory.observed)
	if err != nil {
		return nil, err
	}
	change := &originTopologyChange{stale: inventory.stale}
	for i, origin := range origins.Origins {
		if origin.State == PrivateOriginMissing && topology {
			change.missing = append(change.missing, i)
			continue
		}
		if origin.Configured {
			continue
		}
		if origin.State == PrivateOriginProvisioning {
			if err := validateAFDDeploymentState(inventory.observed[origin.Reference].Properties.DeploymentStatus); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("listed AFD origin %q is %s: %w", origin.Reference.Origin, origin.State, errInventoryPending)
		}
		if origin.State == PrivateOriginUnknown {
			return nil, fmt.Errorf("listed AFD origin %q has unconfirmed convergence (%s)", origin.Reference.Origin, origin.State)
		}
		if origin.State == PrivateOriginApprovalPending {
			return nil, graphMismatch("listed AFD origin %q changed to %s; AFD Private Link approval is asynchronous and requires the authorized PLS owner to approve the request",
				origin.Reference.Origin, origin.State)
		}
		return nil, graphMismatch("listed AFD origin %q changed to %s after staging", origin.Reference.Origin, origin.State)
	}
	if topology && (len(change.missing) != 0 || len(change.stale) != 0) {
		// The caller checks all unsupported collections before acting on this.
		return inventory.stale, change
	}
	if !origins.OriginsConfigured {
		return nil, fmt.Errorf("listed AFD origins do not establish complete private-origin convergence")
	}
	return inventory.stale, ctx.Err()
}

type originInventory struct {
	roots        RootRequests
	group        OriginGroupRequest
	references   map[string]OriginReference
	seen         resourceInventory
	observed     map[OriginReference]armcdn.AFDOrigin
	stale        []armcdn.AFDOrigin
	rejectExtras bool
}

func newOriginInventory(roots RootRequests, group OriginGroupRequest) originInventory {
	inventory := originInventory{
		roots: roots, group: group, seen: make(resourceInventory, len(group.Origins)),
		references: make(map[string]OriginReference, len(group.Origins)),
		observed:   make(map[OriginReference]armcdn.AFDOrigin, len(group.Origins)),
	}
	for _, origin := range group.Origins {
		id := strings.ToLower(roots.ProfileID + "/originGroups/" + group.Name + "/origins/" + origin.Name)
		inventory.seen[id] = false
		inventory.references[id] = OriginReference{OriginGroup: group.Name, Origin: origin.Name}
	}
	return inventory
}

func (inventory *originInventory) observe(origin *armcdn.AFDOrigin) error {
	if origin == nil || origin.Properties == nil || origin.ID == nil {
		return fmt.Errorf("AFD origin inventory lacks a resource, properties or ARM identity")
	}
	key := strings.ToLower(*origin.ID)
	if ref, expected := inventory.references[key]; expected {
		if err := inventory.seen.observe(origin.ID); err != nil {
			return err
		}
		expectedID := inventory.roots.ProfileID + "/originGroups/" + ref.OriginGroup + "/origins/" + ref.Origin
		if err := verifyOriginIdentity(expectedID, ref, *origin); err != nil {
			return err
		}
		inventory.observed[ref] = *origin
		return nil
	}
	if inventory.rejectExtras {
		return graphMismatch("enabled AFD graph contains unexpected origin %q; disabled restaging is required", *origin.ID)
	}
	if err := verifyStaleOrigin(inventory.roots, inventory.group, *origin); err != nil {
		ref := OriginReference{OriginGroup: inventory.group.Name, Origin: ptr.Deref(origin.Name, "")}
		if identityErr := verifyOriginIdentity(inventory.roots.ProfileID+"/originGroups/"+ref.OriginGroup+"/origins/"+ref.Origin, ref, *origin); identityErr != nil {
			return identityErr
		}
		if origin.Properties.SharedPrivateLinkResource != nil {
			if stateErr := verifyStaleOriginState(origin.Properties); stateErr != nil {
				return stateErr
			}
		}
		// Affirmative unsupported configuration can suspend owned ingress,
		// but never grants authority to delete an unverified extra.
		return graphMismatch("extra owned AFD origin is outside the supported private configuration: %v", err)
	}
	if inventory.seen[key] {
		return fmt.Errorf("duplicate stale AFD origin %q", *origin.ID)
	}
	inventory.seen[key] = true
	inventory.stale = append(inventory.stale, *origin)
	return nil
}

func verifyInventoryDeployment(provisioning *armcdn.AfdProvisioningState, deployment *armcdn.DeploymentStatus, bootstrap bool) error {
	ready, err := afdProvisioningReady(provisioning)
	if err != nil {
		return err
	}
	if err := validateAFDDeploymentState(deployment); err != nil {
		return err
	}
	if !ready {
		return fmt.Errorf("AFD provisioning=%s: %w", ptr.Deref(provisioning, ""), errInventoryPending)
	}
	return nil
}
