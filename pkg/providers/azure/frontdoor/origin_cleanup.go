/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package frontdoor

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cdn/armcdn/v2"
	"k8s.io/utils/ptr"

	"go.goms.io/fleet-networking/pkg/common/azureerrors"
	"go.goms.io/fleet-networking/pkg/common/origintls"
)

func verifyStaleOrigin(roots RootRequests, group OriginGroupRequest, origin armcdn.AFDOrigin) error {
	// The verified parent grants authority; generated name shape only narrows it.
	name := ptr.Deref(origin.Name, "")
	if !fleetGeneratedName(name, "fleet-origin-") {
		return fmt.Errorf("extra AFD origin %q is not eligible for bounded Fleet cleanup", name)
	}
	ref := OriginReference{OriginGroup: group.Name, Origin: name}
	if err := verifyOriginIdentity(roots.ProfileID+"/originGroups/"+group.Name+"/origins/"+name, ref, origin); err != nil {
		return err
	}
	properties := origin.Properties
	if properties == nil || properties.SharedPrivateLinkResource == nil || properties.SharedPrivateLinkResource.PrivateLink == nil {
		return fmt.Errorf("extra AFD origin %q lacks verified private configuration", name)
	}
	link := properties.SharedPrivateLinkResource
	id, err := arm.ParseResourceID(ptr.Deref(link.PrivateLink.ID, ""))
	location := ptr.Deref(link.PrivateLinkLocation, "")
	if err != nil || !strings.EqualFold(id.ResourceType.String(), "Microsoft.Network/privateLinkServices") ||
		id.SubscriptionID == "" || id.ResourceGroupName == "" || location == "" || strings.TrimSpace(location) != location {
		return fmt.Errorf("extra AFD origin %q lacks a valid PLS identity/location", name)
	}
	address, err := netip.ParseAddr(ptr.Deref(properties.HostName, ""))
	privateIP := err == nil && address.Is4() && address.IsPrivate()
	tlsDNS := origintls.ValidateHostname(ptr.Deref(properties.HostName, "")) == nil && ptr.Deref(properties.HTTPSPort, 0) > 0
	if (!privateIP && !tlsDNS) ||
		ptr.Deref(properties.Weight, 0) < 1 || ptr.Deref(properties.Weight, 0) > 1000 {
		return fmt.Errorf("extra AFD origin %q lacks a supported private endpoint/weight", name)
	}
	desired := staleOriginConfiguration(origin)
	if tlsDNS {
		desired.HTTPPort = 0
		if desired.HTTPSPort < 1 || desired.HTTPSPort > 65535 {
			return fmt.Errorf("retired TLS origin has an invalid HTTPS port")
		}
	} else if len(group.Origins) != 0 && group.Origins[0].Parameters.Properties.HTTPPort != nil {
		desired.HTTPPort = *group.Origins[0].Parameters.Properties.HTTPPort
	} else if desired.HTTPPort < 1 || desired.HTTPPort > 65535 {
		return fmt.Errorf("retired AFD origin %q has an invalid HTTP port", name)
	}
	desired.Priority = 1
	desired.OriginHostHeader = ""
	desired.EnforceCertificateNameCheck = true
	if !matchesPrivateOrigin(desired, properties) {
		return fmt.Errorf("extra AFD origin %q differs from the supported private Fleet configuration", name)
	}
	// Removing an owned stale binding does not require its connectivity to be healthy.
	return verifyStaleOriginState(properties)
}

func fleetGeneratedName(name, prefix string) bool {
	suffix, matched := strings.CutPrefix(strings.ToLower(name), prefix)
	hash, err := hex.DecodeString(suffix)
	return matched && err == nil && len(hash) == 16
}

func staleOriginConfiguration(origin armcdn.AFDOrigin) Origin {
	properties := origin.Properties
	link := properties.SharedPrivateLinkResource
	result := Origin{
		HostName: ptr.Deref(properties.HostName, ""), HTTPPort: ptr.Deref(properties.HTTPPort, 0),
		Weight: int64(ptr.Deref(properties.Weight, 0)), Priority: ptr.Deref(properties.Priority, 0),
		OriginHostHeader: ptr.Deref(properties.OriginHostHeader, ""), EnforceCertificateNameCheck: ptr.Deref(properties.EnforceCertificateNameCheck, false),
		PrivateLink: PrivateLinkTarget{ResourceID: ptr.Deref(link.PrivateLink.ID, ""), Location: ptr.Deref(link.PrivateLinkLocation, "")},
	}
	if origintls.ValidateHostname(result.HostName) == nil {
		result.HTTPSPort, result.HTTPPort = ptr.Deref(properties.HTTPSPort, 0), 0
	}
	return result
}

func verifyStaleOriginState(properties *armcdn.AFDOriginProperties) error {
	switch ptr.Deref(properties.ProvisioningState, "") {
	case armcdn.AfdProvisioningStateSucceeded, armcdn.AfdProvisioningStateFailed,
		armcdn.AfdProvisioningStateCreating, armcdn.AfdProvisioningStateUpdating, armcdn.AfdProvisioningStateDeleting:
	default:
		return fmt.Errorf("stale AFD origin has unknown provisioning state")
	}
	switch ptr.Deref(properties.DeploymentStatus, "") {
	case "", armcdn.DeploymentStatusSucceeded, armcdn.DeploymentStatusFailed, armcdn.DeploymentStatusInProgress, armcdn.DeploymentStatusNotStarted:
	default:
		return fmt.Errorf("stale AFD origin has unknown deployment state")
	}
	switch ptr.Deref(properties.SharedPrivateLinkResource.Status, "") {
	case "", armcdn.SharedPrivateLinkResourceStatusApproved, armcdn.SharedPrivateLinkResourceStatusPending,
		armcdn.SharedPrivateLinkResourceStatusRejected, armcdn.SharedPrivateLinkResourceStatusDisconnected, armcdn.SharedPrivateLinkResourceStatusTimeout:
		return nil
	default:
		return fmt.Errorf("stale AFD origin has unknown Private Link approval state")
	}
}

func staleOriginBusy(origin armcdn.AFDOrigin) bool {
	switch ptr.Deref(origin.Properties.ProvisioningState, "") {
	case armcdn.AfdProvisioningStateCreating, armcdn.AfdProvisioningStateUpdating, armcdn.AfdProvisioningStateDeleting:
		return true
	default:
		return false
	}
}

func (p *RouteProvisioner) pruneStaleOrigin(ctx context.Context, owner GatewayOwner, graph HTTPPreviewRequests,
	stale []armcdn.AFDOrigin) error {
	_, err := p.pruneStaleOriginUnderState(ctx, owner, graph, stale, armcdn.EnabledStateDisabled)
	return err
}

// blocked reports an existing ARM operation that prevented a cleanup attempt.
func (p *RouteProvisioner) pruneStaleOriginUnderState(ctx context.Context, owner GatewayOwner, graph HTTPPreviewRequests,
	stale []armcdn.AFDOrigin, state armcdn.EnabledState) (blocked bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	sort.Slice(stale, func(i, j int) bool { return strings.ToLower(*stale[i].ID) < strings.ToLower(*stale[j].ID) })
	selected := stale[0]
	// Do not race another ARM operation, including a deletion already in flight.
	if staleOriginBusy(selected) {
		return true, ctx.Err()
	}

	root, group := p.backends.roots, graph.Backends.OriginGroups[0]
	// A failed cleanup read must not escalate member isolation to endpoint suspension.
	actual, err := p.backends.origins.Get(ctx, root.scope.ResourceGroup, graph.Roots.ProfileName, group.Name, *selected.Name, nil)
	if err := ctx.Err(); err != nil {
		return false, &armReadError{err}
	}
	if azureerrors.IsNotFound(err) {
		return false, ctx.Err()
	}
	if err != nil {
		return false, &armReadError{fmt.Errorf("reobserve stale AFD origin before cleanup: %w", err)}
	}
	if err := verifyOriginIdentity(*selected.ID, OriginReference{OriginGroup: group.Name, Origin: *selected.Name}, actual.AFDOrigin); err != nil {
		return false, err
	}
	if err := verifyStaleOrigin(graph.Roots, group, actual.AFDOrigin); err != nil {
		return false, err
	}
	if !matchesPrivateOrigin(staleOriginConfiguration(selected), actual.Properties) {
		return false, fmt.Errorf("stale AFD origin configuration changed before cleanup")
	}
	if staleOriginBusy(actual.AFDOrigin) {
		return true, ctx.Err()
	}
	// DELETE exposes no If-Match option; fresh reads still cannot exclude external writers.
	_, endpoint, found, err := p.backends.observeRoots(ctx, owner, graph.Roots)
	if err != nil {
		return false, err
	}
	if !found || ptr.Deref(endpoint.Properties.EnabledState, "") != state {
		return false, fmt.Errorf("owned AFD roots changed before stale-origin cleanup")
	}
	ready, err := endpointReadyForHTTP(endpoint)
	if err != nil {
		return false, err
	}
	if !ready {
		return false, fmt.Errorf("owned AFD roots are not configured before stale-origin cleanup")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := p.backends.origins.BeginDelete(ctx, root.scope.ResourceGroup, graph.Roots.ProfileName, group.Name, *selected.Name, nil); err != nil &&
		!azureerrors.IsNotFound(err) {
		return false, fmt.Errorf("begin owned stale AFD origin deletion: %w", err)
	}
	return false, ctx.Err()
}
