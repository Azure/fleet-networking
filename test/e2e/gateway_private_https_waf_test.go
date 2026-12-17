//go:build e2e

/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package e2e

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"k8s.io/utils/ptr"

	"go.goms.io/fleet-networking/pkg/providers/azure/frontdoor"
)

const (
	privateHTTPSWAFAPIVersion  = "2022-05-01"
	privateHTTPSWAFBlockPath   = "/fleet-waf-block"
	privateHTTPSWAFBlockBody   = "fleet-networking-e2e-waf-block"
	privateHTTPSWAFUpdatedPath = "/fleet-waf-updated"
)

//go:embed fixtures/waf-policy.json
var privateHTTPSWAFPolicyFixture string

func updatePrivateHTTPSWAFRule(ctx context.Context, resources *armresources.Client, id, run string) error {
	if err := verifyPrivateHTTPSWAFPolicy(ctx, resources, id, run, false); err != nil {
		return err
	}
	var policy armresources.GenericResource
	fixture := strings.ReplaceAll(privateHTTPSWAFPolicyFixture, privateHTTPSWAFBlockPath, privateHTTPSWAFUpdatedPath)
	if err := json.Unmarshal([]byte(fixture), &policy); err != nil {
		return fmt.Errorf("decode WAF update fixture: %w", err)
	}
	policy.Tags = map[string]*string{"source": ptr.To("fleet-networking"), "fleet-e2e-run": ptr.To(run)}
	updateCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	poller, err := resources.BeginCreateOrUpdateByID(updateCtx, id, privateHTTPSWAFAPIVersion, policy, nil)
	if err != nil {
		return fmt.Errorf("update attached test WAF rule: %w", err)
	}
	if _, err := poller.PollUntilDone(updateCtx, &runtime.PollUntilDoneOptions{Frequency: privateHTTPConvergencePoll}); err != nil {
		return fmt.Errorf("wait for attached test WAF rule update: %w", err)
	}
	return nil
}

func privateHTTPSWAFPolicyID(scope frontdoor.ResourceScope, run, prefix, configured string) (string, error) {
	if run == "" || prefix == "" {
		return "", fmt.Errorf("HTTPS WAF proof requires E2E_RUN_ID and the derived E2E_RESOURCE_PREFIX")
	}
	expected := fmt.Sprintf("/subscriptions/%s/resourceGroups/%s/providers/Microsoft.Network/frontdoorWebApplicationFirewallPolicies/%swaf",
		scope.SubscriptionID, scope.ResourceGroup, prefix)
	if !strings.EqualFold(configured, expected) {
		return "", fmt.Errorf("AFD_WAF_POLICY_ID must identify the run-scoped WAF created by setup")
	}
	return expected, nil
}

func verifyPrivateHTTPSWAFPolicy(ctx context.Context, resources *armresources.Client, id, run string, detached bool) error {
	readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	policy, err := resources.GetByID(readCtx, id, privateHTTPSWAFAPIVersion, nil)
	if err != nil {
		return fmt.Errorf("observe run-owned WAF policy: %w", err)
	}
	if !strings.EqualFold(ptr.Deref(policy.ID, ""), id) ||
		!strings.EqualFold(ptr.Deref(policy.Type, ""), "Microsoft.Network/frontdoorWebApplicationFirewallPolicies") ||
		ptr.Deref(policy.Tags["source"], "") != "fleet-networking" ||
		ptr.Deref(policy.Tags["fleet-e2e-run"], "") != run ||
		policy.SKU == nil || ptr.Deref(policy.SKU.Name, "") != "Premium_AzureFrontDoor" {
		return fmt.Errorf("WAF policy does not match the run identity, ownership and Premium SKU")
	}
	data, err := json.Marshal(policy.Properties)
	if err != nil {
		return fmt.Errorf("encode observed WAF properties: %w", err)
	}
	var properties struct {
		ProvisioningState string `json:"provisioningState"`
		PolicySettings    struct {
			EnabledState                  string `json:"enabledState"`
			Mode                          string `json:"mode"`
			CustomBlockResponseStatusCode int    `json:"customBlockResponseStatusCode"`
			CustomBlockResponseBody       string `json:"customBlockResponseBody"`
		} `json:"policySettings"`
		SecurityPolicyLinks   *[]json.RawMessage `json:"securityPolicyLinks"`
		FrontendEndpointLinks *[]json.RawMessage `json:"frontendEndpointLinks"`
	}
	if err := json.Unmarshal(data, &properties); err != nil {
		return fmt.Errorf("decode observed WAF properties: %w", err)
	}
	settings := properties.PolicySettings
	body, err := base64.StdEncoding.DecodeString(settings.CustomBlockResponseBody)
	if err != nil || string(body) != privateHTTPSWAFBlockBody || properties.ProvisioningState != "Succeeded" ||
		settings.EnabledState != "Enabled" || settings.Mode != "Prevention" || settings.CustomBlockResponseStatusCode != http.StatusForbidden {
		return fmt.Errorf("run WAF is not the successfully provisioned deterministic Prevention fixture")
	}
	if detached && (properties.SecurityPolicyLinks == nil || properties.FrontendEndpointLinks == nil ||
		len(*properties.SecurityPolicyLinks) != 0 || len(*properties.FrontendEndpointLinks) != 0) {
		return fmt.Errorf("run WAF associations remain or their absence is unverified")
	}
	return nil
}

func validatePrivateHTTPSWAFBlock(reply privateHTTPReply) error {
	if reply.Status != http.StatusForbidden || reply.AzureRef == "" || string(reply.Body) != privateHTTPSWAFBlockBody {
		return fmt.Errorf("no exact WAF blocking evidence: HTTP %d, edge reference=%q, expected test response=%t",
			reply.Status, reply.AzureRef, string(reply.Body) == privateHTTPSWAFBlockBody)
	}
	return nil
}
