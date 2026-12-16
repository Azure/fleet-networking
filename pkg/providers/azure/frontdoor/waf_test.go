/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package frontdoor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cdn/armcdn/v2"
	"k8s.io/utils/ptr"
)

const (
	testWAFPolicyID = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/security-rg/providers/Microsoft.Network/frontdoorWebApplicationFirewallPolicies/waf"
	wafCreate       = "create"
	wafReplace      = "replace"
	wafRemove       = "remove"
	wafConverged    = "converged"
	wafProvisioning = "provisioning"
	wafMissing      = "missing"
)

func wafFixture(t *testing.T) (backendProvisioningFixture, armcdn.Route, armcdn.SecurityPolicy) {
	t.Helper()
	f, route := routeFixture(t)
	f.snapshot.model.WAFPolicyID = testWAFPolicyID
	graph, err := BuildHTTPPreviewRequests(f.snapshot.scope, f.snapshot.owner, f.snapshot.model)
	if err != nil {
		t.Fatal(err)
	}
	f.graph = graph
	policy := securityPolicyRequest(graph.Roots, testWAFPolicyID)
	policy.ID = ptr.To(graph.Roots.ProfileID + "/securityPolicies/" + wafPolicyName)
	policy.Name = ptr.To(wafPolicyName)
	policy.Properties.ProvisioningState = ptr.To(armcdn.AfdProvisioningStateSucceeded)
	policy.Properties.DeploymentStatus = ptr.To(armcdn.DeploymentStatusSucceeded)
	return f, route, policy
}

func withWAFInventory(steps []backendStep, policies ...armcdn.SecurityPolicy) []backendStep {
	for i := range steps {
		if steps[i].suffix == "/securityPolicies" {
			steps[i].body = map[string]interface{}{inventoryValueField: append([]armcdn.SecurityPolicy{}, policies...)}
		}
	}
	return steps
}

func wafRead(policy armcdn.SecurityPolicy) backendStep {
	return backendStep{method: http.MethodGet, suffix: "/securityPolicies/" + wafPolicyName,
		status: http.StatusOK, body: policy}
}

func TestWAFPendingProfileReadFailureRetriesWithoutSuspension(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f, _, _ := wafFixture(t)
			f.snapshot.profile.Properties.ProvisioningState = ptr.To(armcdn.ProfileProvisioningStateUpdating)
			f.endpoint.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
			steps := []backendStep{f.roots()[0], f.roots()[0]}
			steps[1].status = status
			provider, calls := routeProvisioningClient(t, f, steps, nil)
			got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
			var responseError *azcore.ResponseError
			if !errors.As(err, &responseError) || responseError.StatusCode != status ||
				got.EndpointHostName != "" || *calls != len(steps) {
				t.Fatalf("failed profile read did not remain retry-only: %+v, %v, calls=%d", got, err, *calls)
			}
		})
	}
}

func TestWAFRequest(t *testing.T) {
	f, _, _ := wafFixture(t)
	data, err := json.Marshal(securityPolicyRequest(f.graph.Roots, testWAFPolicyID))
	if err != nil {
		t.Fatal(err)
	}
	var actual interface{}
	if err := json.Unmarshal(data, &actual); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{
		"properties": map[string]interface{}{
			"parameters": map[string]interface{}{
				"type":      "WebApplicationFirewall",
				"wafPolicy": map[string]interface{}{"id": testWAFPolicyID},
				"associations": []interface{}{map[string]interface{}{
					"domains": []interface{}{map[string]interface{}{
						"id": f.graph.Roots.ProfileID + "/afdEndpoints/" + f.graph.Roots.EndpointName,
					}},
					"patternsToMatch": []interface{}{"/*"},
				}},
			},
		},
	}
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("incorrect WAF association: %s", data)
	}
}

func TestWAFPolicyLifecycle(t *testing.T) {
	for _, action := range []string{wafCreate, wafReplace, wafRemove, wafConverged, wafProvisioning} {
		t.Run(action, func(t *testing.T) {
			f, route, policy := wafFixture(t)
			if action == wafRemove {
				f.snapshot.model.WAFPolicyID = ""
				f.graph.WAFPolicyID = ""
			}
			if action == wafReplace {
				policy.Properties.Parameters.(*armcdn.SecurityPolicyWebApplicationFirewallParameters).WafPolicy.ID = ptr.To(testWAFPolicyID + "-old")
			}
			if action == wafProvisioning {
				policy.Properties.ProvisioningState = ptr.To(armcdn.AfdProvisioningStateUpdating)
			}
			steps := withWAFInventory(completeStagingSteps(f, route), policy)
			switch action {
			case wafCreate, wafReplace, wafRemove:
				read := wafRead(policy)
				if action == wafCreate {
					steps = withWAFInventory(steps)
					read.status = http.StatusNotFound
				}
				steps = append(steps, f.roots()...)
				steps = append(steps, read)
				write := backendStep{suffix: read.suffix, status: http.StatusAccepted, body: policy}
				switch action {
				case wafCreate:
					write.method, write.want = http.MethodPut, securityPolicyRequest(f.graph.Roots, testWAFPolicyID)
				case wafReplace:
					write.method = http.MethodPatch
					write.want = armcdn.SecurityPolicyUpdateParameters{Properties: &armcdn.SecurityPolicyUpdateProperties{
						Parameters: securityPolicyRequest(f.graph.Roots, testWAFPolicyID).Properties.Parameters,
					}}
				case wafRemove:
					write.method, write.status = http.MethodDelete, http.StatusNoContent
				}
				steps = append(steps, write)
			}
			p, calls := disabledGraphClient(t, f, steps, nil)
			got, err := p.StageDisabledGraph(context.Background(), f.snapshot.owner, f.snapshot.model)
			if err != nil || got.InventoryVerified != (action == wafConverged) || *calls != len(steps) {
				t.Fatalf("incorrect WAF lifecycle: %+v, %v, calls=%d/%d", got, err, *calls, len(steps))
			}
		})
	}
}

func TestWAFActiveGatewayProtection(t *testing.T) {
	const forbidden = "forbidden"
	for _, action := range []string{wafConverged, wafMissing, "policy replacement", "removal", wafProvisioning, forbidden} {
		t.Run(action, func(t *testing.T) {
			f, route, policy := wafFixture(t)
			f.endpoint.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
			route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
			if action == "policy replacement" {
				policy.Properties.Parameters.(*armcdn.SecurityPolicyWebApplicationFirewallParameters).WafPolicy.ID = ptr.To(testWAFPolicyID + "-old")
			}
			if action == "removal" {
				f.snapshot.model.WAFPolicyID, f.graph.WAFPolicyID = "", ""
			}
			if action == wafProvisioning {
				policy.Properties.ProvisioningState = ptr.To(armcdn.AfdProvisioningStateUpdating)
			}
			inventory := withWAFInventory(httpPreviewInventory(f, route), policy)
			if action == wafMissing {
				inventory = withWAFInventory(inventory)
			}
			if action == forbidden {
				for i := range inventory {
					if inventory[i].suffix == "/securityPolicies" {
						inventory[i].status = http.StatusForbidden
						inventory = inventory[:i+1]
						break
					}
				}
			}
			steps := append(httpPreviewReads(f, route), inventory...)
			if action != wafConverged && action != forbidden {
				steps = append(steps, suspendEndpointSteps(f)...)
			}
			p, calls := routeProvisioningClient(t, f, steps, nil)
			got, err := p.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
			if action == forbidden {
				var responseError *azcore.ResponseError
				if !errors.As(err, &responseError) || responseError.StatusCode != http.StatusForbidden {
					t.Fatalf("WAF authorization failure was lost: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if action == wafConverged {
				if got.State != HTTPPreviewProgrammed || got.EndpointHostName == "" {
					t.Fatalf("protected graph never became ready: %+v", got)
				}
			} else if action == forbidden {
				if got.State == HTTPPreviewProgrammed || got.EndpointHostName != "" {
					t.Fatalf("failed WAF observation published readiness: %+v", got)
				}
			} else if got.State != HTTPPreviewSuspending || got.EndpointHostName != "" {
				t.Fatalf("unverified protection retained readiness: %+v", got)
			}
			if *calls != len(steps) {
				t.Fatalf("WAF safety requests skipped: %d/%d", *calls, len(steps))
			}
		})
	}
}

func TestWAFRejectsForeignAndAmbiguousInventory(t *testing.T) {
	for _, action := range []string{"foreign name", "foreign endpoint", "partial path", "extra association", "nil record", "duplicate", "failed",
		"failed deployment", "unknown deployment"} {
		t.Run(action, func(t *testing.T) {
			f, route, policy := wafFixture(t)
			parameters := policy.Properties.Parameters.(*armcdn.SecurityPolicyWebApplicationFirewallParameters)
			switch action {
			case "foreign name":
				policy.Name = ptr.To("foreign-policy")
			case "foreign endpoint":
				parameters.Associations[0].Domains[0].ID = ptr.To(f.graph.Roots.ProfileID + "/afdEndpoints/other")
			case "partial path":
				parameters.Associations[0].PatternsToMatch = []*string{ptr.To("/api/*")}
			case "extra association":
				parameters.Associations = append(parameters.Associations, parameters.Associations[0])
			case "failed":
				policy.Properties.ProvisioningState = ptr.To(armcdn.AfdProvisioningStateFailed)
			case "failed deployment":
				policy.Properties.DeploymentStatus = ptr.To(armcdn.DeploymentStatusFailed)
			case "unknown deployment":
				policy.Properties.DeploymentStatus = ptr.To(armcdn.DeploymentStatus("Unknown"))
			}
			steps := withWAFInventory(completeStagingSteps(f, route), policy)
			if action == "duplicate" {
				steps = withWAFInventory(steps, policy, policy)
			}
			at := len(steps) - 1
			if action == "nil record" {
				steps[at].body = map[string]interface{}{inventoryValueField: []interface{}{nil}}
			}
			steps = steps[:at+1]
			p, calls := disabledGraphClient(t, f, steps, nil)
			got, err := p.StageDisabledGraph(context.Background(), f.snapshot.owner, f.snapshot.model)
			if err == nil || got.InventoryVerified || *calls != len(steps) {
				t.Fatalf("unsafe WAF inventory accepted: %+v, %v", got, err)
			}
		})
	}
}

func TestWAFMutationFailures(t *testing.T) {
	for _, action := range []string{wafCreate, wafReplace, wafRemove} {
		for _, status := range []int{http.StatusForbidden, http.StatusConflict, http.StatusTooManyRequests} {
			t.Run(action+"/"+http.StatusText(status), func(t *testing.T) {
				f, route, policy := wafFixture(t)
				if action == wafRemove {
					f.snapshot.model.WAFPolicyID, f.graph.WAFPolicyID = "", ""
				}
				policy.Properties.Parameters.(*armcdn.SecurityPolicyWebApplicationFirewallParameters).WafPolicy.ID = ptr.To(testWAFPolicyID + "-old")
				steps := withWAFInventory(completeStagingSteps(f, route), policy)
				read := wafRead(policy)
				method := http.MethodPatch
				if action == wafCreate {
					steps = withWAFInventory(steps)
					read.status, method = http.StatusNotFound, http.MethodPut
				} else if action == wafRemove {
					method = http.MethodDelete
				}
				steps = append(steps, f.roots()...)
				steps = append(steps, read, backendStep{method: method, suffix: read.suffix, status: status})
				p, calls := disabledGraphClient(t, f, steps, nil)
				got, err := p.StageDisabledGraph(context.Background(), f.snapshot.owner, f.snapshot.model)
				var responseError *azcore.ResponseError
				if !errors.As(err, &responseError) || responseError.StatusCode != status || got.InventoryVerified || *calls != len(steps) {
					t.Fatalf("WAF mutation failure lost: %+v, %v, calls=%d/%d", got, err, *calls, len(steps))
				}
			})
		}
	}
}

func TestWAFMutationRevalidatesOwnershipAndCandidate(t *testing.T) {
	for _, action := range []string{"endpoint enabled", "owner changed", "candidate changed"} {
		t.Run(action, func(t *testing.T) {
			f, route, policy := wafFixture(t)
			f.snapshot.model.WAFPolicyID, f.graph.WAFPolicyID = "", ""
			steps := withWAFInventory(completeStagingSteps(f, route), policy)
			roots := f.roots()
			switch action {
			case "endpoint enabled":
				endpoint := inventoryCopy(t, f.endpoint)
				endpoint.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
				roots[1].body = endpoint
			case "owner changed":
				profile := inventoryCopy(t, f.snapshot.profile)
				profile.Tags = nil
				roots[0].body = profile
				roots = roots[:1]
			case "candidate changed":
				policy = inventoryCopy(t, policy)
				policy.Properties.Parameters.(*armcdn.SecurityPolicyWebApplicationFirewallParameters).WafPolicy.ID = ptr.To(testWAFPolicyID + "-other")
			}
			steps = append(steps, roots...)
			if action == "candidate changed" {
				steps = append(steps, wafRead(policy))
			}
			p, calls := disabledGraphClient(t, f, steps, nil)
			got, err := p.StageDisabledGraph(context.Background(), f.snapshot.owner, f.snapshot.model)
			if err == nil || got.InventoryVerified || *calls != len(steps) {
				t.Fatalf("stale authorization permitted WAF mutation: %+v, %v", got, err)
			}
		})
	}
}

func TestWAFWithdrawalRemovesOnlyAssociation(t *testing.T) {
	f, route, policy := wafFixture(t)
	steps := append(f.roots(), withWAFInventory(httpPreviewInventory(f, route), policy)...)
	steps = append(steps, f.roots()...)
	steps = append(steps, wafRead(policy), backendStep{method: http.MethodDelete,
		suffix: "/securityPolicies/" + wafPolicyName, status: http.StatusNoContent})
	p, calls := disabledGraphClient(t, f, steps, nil)
	got, err := p.WithdrawHTTPPreview(context.Background(), f.snapshot.owner)
	if err != nil || got.State != EndpointSuspensionPending || *calls != len(steps) {
		t.Fatalf("withdrawal failed to remove only owned association: %+v, %v", got, err)
	}
}

func TestWAFActivationRequiresObservedProtection(t *testing.T) {
	for _, action := range []string{wafMissing, wafProvisioning, "ready", "deployment absent", "deployment not started", "deployment in progress"} {
		t.Run(action, func(t *testing.T) {
			f, route, policy := wafFixture(t)
			switch action {
			case wafProvisioning:
				policy.Properties.ProvisioningState = ptr.To(armcdn.AfdProvisioningStateUpdating)
			case "deployment absent":
				policy.Properties.DeploymentStatus = nil
			case "deployment not started":
				policy.Properties.DeploymentStatus = ptr.To(armcdn.DeploymentStatusNotStarted)
			case "deployment in progress":
				policy.Properties.DeploymentStatus = ptr.To(armcdn.DeploymentStatusInProgress)
			}
			staging := withWAFInventory(completeStagingSteps(f, route), policy)
			if action == wafMissing {
				staging = withWAFInventory(staging)
			}
			steps := append(httpPreviewReads(f, route), staging...)
			wantState := HTTPPreviewStaging
			if action == wafMissing {
				steps = append(steps, f.roots()...)
				read := wafRead(policy)
				read.status = http.StatusNotFound
				steps = append(steps, read, backendStep{method: http.MethodPut,
					suffix: read.suffix, status: http.StatusAccepted, body: policy,
					want: securityPolicyRequest(f.graph.Roots, testWAFPolicyID)})
			} else if action != wafProvisioning {
				steps = append(steps, enableEndpointStep(f))
				wantState = HTTPPreviewEndpointEnabling
			}
			p, calls := disabledGraphClient(t, f, steps, nil)
			got, err := p.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
			if err != nil || got.State != wantState || got.EndpointHostName != "" || *calls != len(steps) {
				t.Fatalf("activation bypassed WAF observation: %+v, %v, calls=%d/%d", got, err, *calls, len(steps))
			}
		})
	}
}

func TestWAFRemovesFailedAssociation(t *testing.T) {
	f, route, policy := wafFixture(t)
	f.snapshot.model.WAFPolicyID, f.graph.WAFPolicyID = "", ""
	policy.Properties.ProvisioningState = ptr.To(armcdn.AfdProvisioningStateFailed)
	policy.Properties.DeploymentStatus = ptr.To(armcdn.DeploymentStatusFailed)
	steps := withWAFInventory(completeStagingSteps(f, route), policy)
	steps = append(steps, f.roots()...)
	steps = append(steps, wafRead(policy), backendStep{method: http.MethodDelete,
		suffix: "/securityPolicies/" + wafPolicyName, status: http.StatusNoContent})
	p, calls := disabledGraphClient(t, f, steps, nil)
	got, err := p.StageDisabledGraph(context.Background(), f.snapshot.owner, f.snapshot.model)
	if err != nil || got.InventoryVerified || *calls != len(steps) {
		t.Fatalf("failed deployment prevented explicit WAF removal: %+v, %v", got, err)
	}
}

func TestWAFEnabledGraphAdvisoryDeployment(t *testing.T) {
	for _, deployment := range []*armcdn.DeploymentStatus{nil, ptr.To(armcdn.DeploymentStatusNotStarted), ptr.To(armcdn.DeploymentStatusInProgress)} {
		t.Run(string(ptr.Deref(deployment, "absent")), func(t *testing.T) {
			f, route, policy := wafFixture(t)
			f.endpoint.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
			route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
			policy.Properties.DeploymentStatus = deployment
			steps := append(httpPreviewReads(f, route), withWAFInventory(httpPreviewInventory(f, route), policy)...)
			p, calls := disabledGraphClient(t, f, steps, nil)
			got, err := p.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
			if err != nil || got.State != HTTPPreviewProgrammed || got.EndpointHostName == "" || *calls != len(steps) {
				t.Fatalf("advisory deployment withdrew a matching provisioned WAF graph: %+v, %v", got, err)
			}
		})
	}
}
