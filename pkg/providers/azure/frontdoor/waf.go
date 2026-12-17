/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package frontdoor

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cdn/armcdn/v2"
	"k8s.io/utils/ptr"

	"go.goms.io/fleet-networking/pkg/annotations"
	"go.goms.io/fleet-networking/pkg/common/azureerrors"
)

const wafPolicyName = "fleet-waf"

type wafPolicyChange struct {
	observed *armcdn.SecurityPolicy
	pending  bool
}

func (c *wafPolicyChange) Error() string {
	const message = "WAF security-policy association has not converged to current Gateway intent"
	if c.observed == nil || c.observed.Properties == nil {
		return message + "; association is absent"
	}
	return fmt.Sprintf("%s; provisioning=%s; deployment=%s", message,
		ptr.Deref(c.observed.Properties.ProvisioningState, ""), ptr.Deref(c.observed.Properties.DeploymentStatus, ""))
}

func validateWAFPolicyID(id string) error {
	if id == "" {
		return nil
	}
	if err := annotations.ValidateWAFPolicyID(id); err != nil {
		return fmt.Errorf("annotation %q has invalid value %q: %w", annotations.AFDWAFPolicyIDAnnotation, id, err)
	}
	return nil
}

func securityPolicyRequest(roots RootRequests, policyID string) armcdn.SecurityPolicy {
	return armcdn.SecurityPolicy{Properties: &armcdn.SecurityPolicyProperties{
		Parameters: &armcdn.SecurityPolicyWebApplicationFirewallParameters{
			Type:      ptr.To(armcdn.SecurityPolicyTypeWebApplicationFirewall),
			WafPolicy: &armcdn.ResourceReference{ID: ptr.To(policyID)},
			Associations: []*armcdn.SecurityPolicyWebApplicationFirewallAssociation{{
				Domains: []*armcdn.ActivatedResourceReference{{
					ID: ptr.To(roots.ProfileID + "/afdEndpoints/" + roots.EndpointName),
				}},
				PatternsToMatch: []*string{ptr.To(httpPreviewPattern)},
			}},
		},
	}}
}

// The exclusive owned profile and exact child identity/shape authorize changes;
// a familiar name alone never authorizes adopting another association.
func verifyWAFPolicyIdentity(roots RootRequests, policy *armcdn.SecurityPolicy) (string, error) {
	if policy == nil || !strings.EqualFold(ptr.Deref(policy.ID, ""), roots.ProfileID+"/securityPolicies/"+wafPolicyName) ||
		(policy.Name != nil && !strings.EqualFold(*policy.Name, wafPolicyName)) || policy.Properties == nil {
		return "", graphMismatch("AFD security-policy inventory contains an unrecognized child")
	}
	properties := policy.Properties
	if properties.ProfileName != nil && !strings.EqualFold(*properties.ProfileName, roots.ProfileName) {
		return "", graphMismatch("AFD security policy contradicts its owned profile")
	}
	parameters, ok := properties.Parameters.(*armcdn.SecurityPolicyWebApplicationFirewallParameters)
	if !ok || parameters == nil || ptr.Deref(parameters.Type, "") != armcdn.SecurityPolicyTypeWebApplicationFirewall ||
		parameters.WafPolicy == nil || len(parameters.Associations) != 1 {
		return "", graphMismatch("AFD security policy is not a single supported WAF association")
	}
	id := ptr.Deref(parameters.WafPolicy.ID, "")
	if id == "" || validateWAFPolicyID(id) != nil {
		return "", graphMismatch("AFD security policy has no valid external WAF policy reference")
	}
	association := parameters.Associations[0]
	if association == nil || len(association.Domains) != 1 || association.Domains[0] == nil ||
		!strings.EqualFold(ptr.Deref(association.Domains[0].ID, ""), roots.ProfileID+"/afdEndpoints/"+roots.EndpointName) ||
		len(association.PatternsToMatch) != 1 || ptr.Deref(association.PatternsToMatch[0], "") != httpPreviewPattern {
		return "", graphMismatch("AFD WAF association does not exclusively protect the owned endpoint on /*")
	}
	return id, nil
}

func (p *RouteProvisioner) verifyWAFPolicyInventory(ctx context.Context, graph HTTPPreviewRequests) error {
	pager := p.policies.NewListByProfilePager(p.backends.roots.scope.ResourceGroup, graph.Roots.ProfileName, nil)
	var observed *armcdn.SecurityPolicy
	var pending bool
	var policyID string
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return &armReadError{fmt.Errorf("list AFD WAF security policies: %w", err)}
		}
		if err := ctx.Err(); err != nil {
			return &armReadError{err}
		}
		if err := requireExplicitInventoryPage("security policies", page.Value != nil); err != nil {
			return err
		}
		for _, policy := range page.Value {
			if observed != nil {
				return graphMismatch("AFD profile contains multiple security policies")
			}
			policyID, err = verifyWAFPolicyIdentity(graph.Roots, policy)
			if err != nil {
				return err
			}
			changing := !strings.EqualFold(policyID, graph.WAFPolicyID)
			ready, err := afdProvisioningReady(policy.Properties.ProvisioningState)
			if err != nil {
				if !changing || ptr.Deref(policy.Properties.ProvisioningState, "") != armcdn.AfdProvisioningStateFailed {
					return fmt.Errorf("observe WAF association provisioning: %w", err)
				}
				ready = true
			}
			if err := validateAFDDeploymentState(policy.Properties.DeploymentStatus); err != nil {
				if !changing || ptr.Deref(policy.Properties.DeploymentStatus, "") != armcdn.DeploymentStatusFailed {
					return fmt.Errorf("observe WAF association deployment: %w", err)
				}
			}
			// Non-failed deployment projections are advisory, as for the other AFD
			// resources. Provisioning/configuration and live enforcement are separate.
			pending = !ready
			observed = policy
		}
	}
	if err := ctx.Err(); err != nil {
		return &armReadError{err}
	}
	if !strings.EqualFold(policyID, graph.WAFPolicyID) || pending {
		return &wafPolicyChange{observed: observed, pending: pending}
	}
	return nil
}

// Reobserve ownership, Disabled ingress, and the candidate immediately before
// one bounded mutation. Submission is never evidence of deployed protection.
func (p *RouteProvisioner) reconcileWAFPolicy(ctx context.Context, owner GatewayOwner, graph HTTPPreviewRequests, change *wafPolicyChange) error {
	if change.pending {
		return nil
	}
	_, endpoint, found, err := p.backends.observeRoots(ctx, owner, graph.Roots)
	if err != nil {
		return err
	}
	if !found || ptr.Deref(endpoint.Properties.EnabledState, "") != armcdn.EnabledStateDisabled {
		return fmt.Errorf("owned AFD endpoint must be observed Disabled before changing WAF protection")
	}
	ready, err := endpointReadyForHTTP(endpoint)
	if err != nil {
		return err
	}
	if !ready {
		return fmt.Errorf("owned AFD endpoint is not configured before changing WAF protection")
	}
	scope := p.backends.roots.scope
	current, err := p.policies.Get(ctx, scope.ResourceGroup, graph.Roots.ProfileName, wafPolicyName, nil)
	if err := ctx.Err(); err != nil {
		return &armReadError{err}
	}
	if azureerrors.IsNotFound(err) {
		if change.observed != nil {
			return nil
		}
		if _, err := p.policies.BeginCreate(ctx, scope.ResourceGroup, graph.Roots.ProfileName, wafPolicyName,
			securityPolicyRequest(graph.Roots, graph.WAFPolicyID), nil); err != nil {
			return fmt.Errorf("create AFD WAF association: %w", err)
		}
		return nil
	}
	if err != nil {
		return &armReadError{fmt.Errorf("reobserve AFD WAF association: %w", err)}
	}
	if _, err := verifyWAFPolicyIdentity(graph.Roots, &current.SecurityPolicy); err != nil {
		return err
	}
	if change.observed == nil || !reflect.DeepEqual(change.observed.Properties, current.Properties) {
		return fmt.Errorf("AFD WAF association changed before mutation")
	}
	if graph.WAFPolicyID == "" {
		if _, err := p.policies.BeginDelete(ctx, scope.ResourceGroup, graph.Roots.ProfileName, wafPolicyName, nil); err != nil {
			return fmt.Errorf("delete AFD WAF association: %w", err)
		}
	} else {
		parameters := armcdn.SecurityPolicyUpdateParameters{Properties: &armcdn.SecurityPolicyUpdateProperties{
			Parameters: securityPolicyRequest(graph.Roots, graph.WAFPolicyID).Properties.Parameters,
		}}
		if _, err := p.policies.BeginPatch(ctx, scope.ResourceGroup, graph.Roots.ProfileName, wafPolicyName, parameters, nil); err != nil {
			return fmt.Errorf("replace AFD WAF association: %w", err)
		}
	}
	return nil
}
