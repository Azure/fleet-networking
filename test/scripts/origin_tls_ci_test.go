/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package scripts

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestHTTPSPipelineParametersAndSecretDelivery(t *testing.T) {
	var pipeline struct {
		Parameters []struct {
			Name    string
			Default interface{}
		}
		Jobs []map[string][]struct {
			Condition string
			Variables map[string]string
		}
	}
	data := readAFDFile(t, filepath.Join("..", "..", ".pipeline", "e2e-tests.yaml"))
	if err := yaml.Unmarshal([]byte(data), &pipeline); err != nil {
		t.Fatal(err)
	}
	for _, parameter := range pipeline.Parameters {
		if parameter.Name == "enableOriginTLS" {
			t.Fatal("AFD CI must not expose an HTTPS coverage opt-out")
		}
	}
	for name, want := range map[string]interface{}{"afdOnly": false, "originCertificateSecretVersion": "latest"} {
		found := false
		for _, parameter := range pipeline.Parameters {
			if parameter.Name == name {
				found = true
				if parameter.Default != want {
					t.Fatalf("%s default=%v, want %v", name, parameter.Default, want)
				}
			}
		}
		if !found {
			t.Fatalf("missing pipeline parameter %s", name)
		}
	}
	for _, expansion := range pipeline.Jobs {
		for _, jobs := range expansion {
			for _, job := range jobs {
				if job.Condition != "and(succeeded(), or(eq('${{ parameters.afdOnly }}', 'false'), eq(variables['ENABLE_AZURE_FRONT_DOOR'], 'true')))" ||
					job.Variables["ENABLE_AFD_PRIVATE_HTTPS_PROOF"] != "$(ENABLE_AZURE_FRONT_DOOR)" ||
					job.Variables["ENABLE_ORIGIN_TLS"] != "$(ENABLE_AFD_PRIVATE_HTTPS_PROOF)" ||
					job.Variables["ORIGIN_TLS_NAMESPACE"] != "https-proof-$(E2E_RUN_ID)" {
					t.Fatal("pipeline must scope HTTPS to AFD and choose a run-specific namespace")
				}
			}
		}
	}
	var checkedRun, checkedCleanup bool
	for _, step := range certificatePipelineSteps(t) {
		switch step.DisplayName {
		case "Run E2E tests":
			checkedRun = true
			if step.Inputs.AzureSubscription != "${{ parameters.serviceConnection }}" || !strings.Contains(step.Inputs.InlineScript,
				"if [[ \"$ENABLE_AFD_PRIVATE_HTTPS_PROOF\" == true ]]; then\n  bash test/scripts/origin-tls-e2e.sh\nelse\n  make e2e-tests\nfi") {
				t.Fatal("HTTPS download/test wrapper must use the existing authenticated task; HTTP must remain unchanged")
			}
		case "Clean up this run's resources":
			checkedCleanup = true
			if step.Condition != "always()" || !strings.Contains(step.Inputs.InlineScript, "make e2e-cleanup") {
				t.Fatal("owned resource cleanup must always run independently of certificate acquisition")
			}
		}
	}
	if !checkedRun || !checkedCleanup || strings.Contains(data, "origin-tls-federation") {
		t.Fatal("missing delivery/cleanup task or obsolete federation dependency")
	}
}

func TestHTTPSPipelineRunInputBindings(t *testing.T) {
	var pipeline struct {
		Parameters []struct {
			Name, Type string
			Default    interface{}
		}
		Variables map[string]map[string]string
	}
	data := readAFDFile(t, filepath.Join("..", "..", ".pipeline", "e2e-tests.yaml"))
	if err := yaml.Unmarshal([]byte(data), &pipeline); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"azureSubscriptionId", "originTLSHostname"} {
		found := false
		for _, parameter := range pipeline.Parameters {
			if parameter.Name == name {
				found = true
				if parameter.Type != "string" || parameter.Default != "use-pipeline-variable" {
					t.Fatalf("%s must be a non-secret string parameter that preserves existing variable-based runs", name)
				}
			}
		}
		if !found {
			t.Fatalf("missing pipeline parameter %s", name)
		}
	}
	for parameter, variable := range map[string]string{
		"azureSubscriptionId": "AZURE_SUBSCRIPTION_ID",
		"originTLSHostname":   "ORIGIN_TLS_HOSTNAME",
	} {
		condition := "${{ if ne(parameters." + parameter + ", 'use-pipeline-variable') }}"
		if pipeline.Variables[condition][variable] != "${{ parameters."+parameter+" }}" {
			t.Fatalf("%s must override %s only when explicitly supplied", parameter, variable)
		}
	}
}

func TestHTTPSPipelinePrerequisiteInputs(t *testing.T) {
	var script string
	for _, step := range certificatePipelineSteps(t) {
		if step.DisplayName == "Check E2E prerequisites" {
			var found bool
			script, _, found = strings.Cut(step.Bash, "for tool in ")
			if !found {
				t.Fatal("prerequisite validation must precede tool checks and downloads")
			}
		}
	}
	if script == "" {
		t.Fatal("pipeline prerequisite validation not found")
	}
	for _, tt := range []struct {
		name, subscription, hostname, proof, want string
		fails                                     bool
	}{
		{"missing subscription", "", "", "false", "azureSubscriptionId", true},
		{"HTTPS missing hostname", "test-subscription", "", enabled, "originTLSHostname", true},
		{"HTTP without hostname", "test-subscription", "", "false", "validated", false},
		{"HTTPS with hostname", "test-subscription", "origin.example.com", enabled, "validated", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("AZURE_SUBSCRIPTION_ID", tt.subscription)
			t.Setenv("ORIGIN_TLS_HOSTNAME", tt.hostname)
			t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", tt.proof)
			output, err := runAFDScript(t, "-c", script+"printf 'validated\\n'\n")
			if (err != nil) != tt.fails || !strings.Contains(output, tt.want) {
				t.Fatalf("prerequisite inputs: %v %s", err, output)
			}
		})
	}
}

func TestHTTPSMemberSetupDoesNotProvisionServingIdentity(t *testing.T) {
	for _, proof := range []string{"false", enabled} {
		t.Run(proof, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", enabled)
			t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", proof)
			t.Setenv("ENABLE_ORIGIN_TLS", "")
			for key, value := range httpsSecretEnvironment() {
				t.Setenv(key, value)
			}
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			t.Setenv("TLS_TEST_CALLS", log)
			writeAFDCommand(t, filepath.Join(dir, "az"), `#!/bin/bash
set -euo pipefail
printf '%s\n' "$*" >>"$TLS_TEST_CALLS"
`)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, "-ec", `export RESOURCE_GROUP="$AZURE_RESOURCE_GROUP" MEMBER_1_LOCATION=westus MEMBER_2_LOCATION=eastus NODE_COUNT=1
bash ./aks-shared-vnet.sh`)
			if err != nil {
				t.Fatalf("member setup: %v %s", err, output)
			}
			calls := readAFDFile(t, log)
			for _, forbidden := range []string{"--enable-oidc-issuer", "--enable-workload-identity", "azure-keyvault-secrets-provider", "federated-credential", "identity show"} {
				if strings.Contains(calls, forbidden) {
					t.Fatalf("TLS Secret delivery unexpectedly requires %s", forbidden)
				}
			}
			if strings.Count(calls, "aks create ") != 2 || strings.Contains(calls, "-hub") {
				t.Fatal("member setup must still provision only the two members")
			}
		})
	}
}

func TestHTTPSProfileCleanupNamespaceAndHubOwnership(t *testing.T) {
	cleanup := readAFDFile(t, "cleanup-shared-group.sh")
	_, validation, found := strings.Cut(cleanup, `profiles="$(jq `)
	if !found {
		t.Fatal("profile inventory not found")
	}
	validation, _, found = strings.Cut(`profiles="$(jq `+validation, "\nprincipals=()")
	if !found {
		t.Fatal("profile validation boundary not found")
	}
	_, finalCheck, found := strings.Cut(cleanup, `remaining="$(az resource list `)
	if !found {
		t.Fatal("final inventory check not found")
	}
	finalCheck = `remaining="$(az resource list ` + finalCheck
	for _, tt := range []struct {
		name, proof, namespace string
		foreignHub, missingHub bool
		selected, fails        bool
	}{
		{"HTTPS profile", enabled, "https-proof-script", false, false, true, false},
		{"other run", enabled, "https-proof-other", false, false, false, false},
		{"default HTTP ignores HTTPS", "false", "https-proof-script", false, false, false, false},
		{"foreign hub", enabled, "https-proof-script", true, false, true, true},
		{"missing hub", enabled, "https-proof-script", false, true, true, true},
		{"ordinary HTTP profile", "false", "ordinary", false, false, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", enabled)
			t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", tt.proof)
			t.Setenv("ENABLE_ORIGIN_TLS", "")
			for key, value := range httpsSecretEnvironment() {
				t.Setenv(key, value)
			}
			const scope = "/subscriptions/test-subscription/resourceGroups/test-rg/providers/"
			const hubUID = "33333333-3333-3333-3333-333333333333"
			const gatewayUID = "44444444-4444-4444-4444-444444444444"
			name := fmt.Sprintf("fleet-afd-%x", sha256.Sum256([]byte("36:"+gatewayUID)))[:42]
			namespace := tt.namespace
			if namespace == "ordinary" {
				namespace = strings.TrimSuffix(afdCluster("hub"), "-hub") + "-abcde"
			}
			profile := map[string]interface{}{
				"id": scope + "Microsoft.Cdn/profiles/" + name, "name": name, "type": "Microsoft.Cdn/profiles",
				"tags": map[string]string{
					"networking.fleet.azure.com.controller":        "networking.fleet.azure.com/afd",
					"networking.fleet.azure.com.hub-uid":           hubUID,
					"networking.fleet.azure.com.gateway-uid":       gatewayUID,
					"networking.fleet.azure.com.gateway-namespace": namespace,
					"networking.fleet.azure.com.gateway-name":      "https",
				},
			}
			if tt.foreignHub {
				profile["tags"].(map[string]string)["networking.fleet.azure.com.hub-uid"] = "foreign"
			}
			resources := []map[string]interface{}{profile}
			if !tt.missingHub {
				resources = append(resources, map[string]interface{}{
					"id":   scope + "Microsoft.ContainerService/managedClusters/" + afdCluster("hub"),
					"name": afdCluster("hub"), "type": "Microsoft.ContainerService/managedClusters",
					"tags": map[string]string{
						"source": "fleet-networking", "fleet-e2e-run": "unit-afd-1", "fleet-e2e-afd": enabled,
					},
				})
			}
			data, err := json.Marshal(resources)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("TLS_TEST_RESOURCES", string(data))
			data, err = json.Marshal([]map[string]interface{}{profile})
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("TLS_TEST_REMAINING", string(data))
			dir := t.TempDir()
			writeAFDCommand(t, filepath.Join(dir, "az"), `#!/bin/bash
set -euo pipefail
case "$1 $2" in
  "aks show") jq --arg name "$HUB_AZURE_CLUSTER" '.[] | select(.name == $name)' <<<"$TLS_TEST_RESOURCES" ;;
  "aks get-credentials") ;;
  "resource list") printf '%s\n' "$TLS_TEST_REMAINING" ;;
  *) echo "unexpected cleanup mutation/read" >&2; exit 1 ;;
esac
`)
			writeAFDCommand(t, filepath.Join(dir, "kubectl"), "#!/bin/bash\necho "+hubUID+"\n")
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			script := `set -euo pipefail
source ./e2e-config.sh
group_id="/subscriptions/$AZURE_SUBSCRIPTION_ID/resourceGroups/$AZURE_RESOURCE_GROUP"
resources="$TLS_TEST_RESOURCES"
owned="$(jq --arg run "$E2E_RUN_ID" '[.[] | select(.tags["fleet-e2e-run"] == $run)]' <<<"$resources")"
tls_namespace=""
if [[ "$ENABLE_AFD_PRIVATE_HTTPS_PROOF" == true ]]; then tls_namespace="$ORIGIN_TLS_NAMESPACE"; fi
`
			output, err := runAFDScript(t, "-ec", script+validation+"\n"+`printf 'selected=%s\n' "$(jq length <<<"$profiles")"`)
			if (err != nil) != tt.fails {
				t.Fatalf("profile ownership: %v %s", err, output)
			}
			if !tt.fails && strings.Contains(output, "selected=1") != tt.selected {
				t.Fatalf("incorrect namespace selection: %s", output)
			}
			output, err = runAFDScript(t, "-ec", script+finalCheck)
			if (err != nil) != tt.selected {
				t.Fatalf("final cleanup must detect remaining profiles for the selected namespace: %v %s", err, output)
			}
		})
	}
}
