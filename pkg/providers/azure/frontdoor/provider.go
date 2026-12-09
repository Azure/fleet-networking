/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package frontdoor

import (
	"context"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cdn/armcdn/v2"

	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewaymodel"
)

// GatewayProvider shares subscription-bound clients. Only the operation's
// caller supplies a resource group; there is no mutable or default group.
type GatewayProvider struct {
	subscriptionID string
	profiles       *armcdn.ProfilesClient
	endpoints      *armcdn.AFDEndpointsClient
	groups         *armcdn.AFDOriginGroupsClient
	origins        *armcdn.AFDOriginsClient
	routes         *armcdn.RoutesClient
	domains        *armcdn.AFDCustomDomainsClient
	ruleSets       *armcdn.RuleSetsClient
	policies       *armcdn.SecurityPoliciesClient
	secrets        *armcdn.SecretsClient
}

// NewGatewayProvider builds all SDK clients on one ARM pipeline without contacting Azure.
func NewGatewayProvider(subscriptionID string, credential azcore.TokenCredential, options *arm.ClientOptions) (*GatewayProvider, error) {
	factory, err := armcdn.NewClientFactory(subscriptionID, credential, options)
	if err != nil {
		return nil, fmt.Errorf("initialize AFD clients: %w", err)
	}
	return &GatewayProvider{
		subscriptionID: subscriptionID,
		profiles:       factory.NewProfilesClient(), endpoints: factory.NewAFDEndpointsClient(),
		groups: factory.NewAFDOriginGroupsClient(), origins: factory.NewAFDOriginsClient(),
		routes: factory.NewRoutesClient(), domains: factory.NewAFDCustomDomainsClient(),
		ruleSets: factory.NewRuleSetsClient(), policies: factory.NewSecurityPoliciesClient(), secrets: factory.NewSecretsClient(),
	}, nil
}

func (p *GatewayProvider) scope(group string) ResourceScope {
	return ResourceScope{SubscriptionID: p.subscriptionID, ResourceGroup: group}
}

func (p *GatewayProvider) provisioner(group string) *RouteProvisioner {
	roots := &RootProvisioner{scope: p.scope(group), profiles: p.profiles, endpoints: p.endpoints}
	return &RouteProvisioner{
		backends: &BackendProvisioner{roots: roots, groups: p.groups, origins: p.origins},
		routes:   p.routes, domains: p.domains, ruleSets: p.ruleSets, policies: p.policies, secrets: p.secrets,
	}
}

func (p *GatewayProvider) ReconcileHTTPPreview(ctx context.Context, owner GatewayOwner, model gatewaymodel.GlobalGateway) (HTTPPreviewProvisioningResult, error) {
	return p.provisioner(owner.ResourceGroup).ReconcileHTTPPreview(ctx, owner, model)
}

func (p *GatewayProvider) SuspendEndpoint(ctx context.Context, owner GatewayOwner) (EndpointSuspensionResult, error) {
	return p.provisioner(owner.ResourceGroup).SuspendEndpoint(ctx, owner)
}

func (p *GatewayProvider) WithdrawHTTPPreview(ctx context.Context, owner GatewayOwner) (EndpointSuspensionResult, error) {
	return p.provisioner(owner.ResourceGroup).WithdrawHTTPPreview(ctx, owner)
}

func (p *GatewayProvider) Observe(ctx context.Context, owner GatewayOwner, model gatewaymodel.GlobalGateway) (PrivateOriginsObservation, error) {
	observer := OriginObserver{scope: p.scope(owner.ResourceGroup), profiles: p.profiles, origins: p.origins}
	return observer.Observe(ctx, owner, model)
}

func (p *GatewayProvider) DeleteProfile(ctx context.Context, owner GatewayOwner) (bool, error) {
	cleanup := ProfileCleanup{scope: p.scope(owner.ResourceGroup), profiles: p.profiles}
	return cleanup.DeleteProfile(ctx, owner)
}
