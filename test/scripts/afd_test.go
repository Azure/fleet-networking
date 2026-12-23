/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package scripts

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAFDConfiguration(t *testing.T) {
	tests := []struct {
		name, enabled, network, group, want string
		fails                               bool
	}{
		{"default off", "", "shared-vnet", "test-rg", "false|false||", false},
		{"AFD without ATM", "true", "shared-vnet", "test-rg", "false|true|true|true", false},
		{"unsupported topology", "true", "peered-vnet", "test-rg", "requires shared-vnet", true},
		{"invalid flag", "yes", "shared-vnet", "test-rg", "must be true or false", true},
		{"missing group", "true", "shared-vnet", "", "AZURE_RESOURCE_GROUP", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", tt.enabled)
			t.Setenv("AZURE_NETWORK_SETTING", tt.network)
			t.Setenv("AZURE_RESOURCE_GROUP", tt.group)
			output, err := runAFDScript(t, "-ec", `source ./e2e-config.sh
printf '%s|%s|%s|%s\n' "$ENABLE_TRAFFIC_MANAGER" "$ENABLE_AZURE_FRONT_DOOR" "${ENABLE_GATEWAY_API:-}" "${ENABLE_AFD_PRIVATE_HTTP_PROOF:-}"`)
			if (err != nil) != tt.fails || !strings.Contains(output, tt.want) {
				t.Fatalf("configuration: output=%s error=%v", output, err)
			}
		})
	}
}

func TestAFDStandardTestCommand(t *testing.T) {
	for _, enabled := range []string{"false", "true"} {
		t.Run(enabled, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", enabled)
			bin := t.TempDir()
			goStub := "#!/bin/bash\nprintf '%s\\n' \"${AFD_PROOF_CONTROLLER_IMAGE:-}\" \"$@\"\n"
			writeAFDCommand(t, filepath.Join(bin, "go"), goStub)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, "./run-e2e.sh")
			if err != nil {
				t.Fatalf("test runner failed: %s: %v", output, err)
			}
			if enabled == "true" {
				for _, want := range []string{
					afdRegistry() + "/hub-gateway-controller-manager:candidate",
					"-count=1", "10h", "-ginkgo.timeout=9h30m",
				} {
					if !strings.Contains(output, want) {
						t.Errorf("missing %q in %s", want, output)
					}
				}
				if strings.Contains(output, "label-filter") {
					t.Fatal("standard entry must include baseline scenarios, not only AFD")
				}
			} else if !strings.Contains(output, "50m") || strings.Contains(output, "10h") {
				t.Fatalf("default suite deadline changed: %s", output)
			}
		})
	}
}

func TestHTTPSProofDefaultsAndOptOuts(t *testing.T) {
	tests := []struct {
		name, proof, retention, afd string
		fails                       bool
		selected                    bool
	}{
		{"AFD defaults HTTPS", "", "", "true", false, true},
		{"HTTP proof opt-out", "false", "", "true", false, false},
		{"non-AFD stays off", "", "", "false", false, false},
		{"explicit HTTPS", "true", "", "true", false, true},
		{"cannot retain key fixtures", "true", "true", "true", true, false},
		{"requires AFD", "true", "", "false", true, false},
		{"invalid selection", "yes", "", "true", true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", tt.afd)
			t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", tt.proof)
			t.Setenv("RETAIN_AFD_E2E_SETUP", tt.retention)
			for key, value := range httpsSecretEnvironment() {
				t.Setenv(key, value)
			}
			bin := t.TempDir()
			writeAFDCommand(t, filepath.Join(bin, "go"), "#!/bin/bash\nprintf 'go %s\\n' \"$*\"\n")
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, "./run-e2e.sh")
			if (err != nil) != tt.fails {
				t.Fatalf("HTTPS selection failed: %s %v", output, err)
			}

			if tt.fails {
				return
			}
			httpsSelected := strings.Contains(output, "-ginkgo.label-filter=afd-private-https-proof")
			if httpsSelected != tt.selected {
				t.Fatalf("HTTP and HTTPS proof selection mixed: %s", output)
			}
		})
	}
}

func httpsSecretEnvironment() map[string]string {
	return map[string]string{
		"ORIGIN_TLS_NAMESPACE": "https-proof-script", "ORIGIN_TLS_HOSTNAME": "origin.example.com",
	}
}

func TestHTTPSProofRequiresNamespaceAndHostnameBeforeRunningCommands(t *testing.T) {
	type testCase struct{ name, key, value string }
	tests := make([]testCase, 0, len(httpsSecretEnvironment()))
	for key := range httpsSecretEnvironment() {
		tests = append(tests, testCase{"missing " + key, key, ""})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", "true")
			t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", "")
			for key, value := range httpsSecretEnvironment() {
				t.Setenv(key, value)
			}
			t.Setenv(tt.key, tt.value)
			bin := t.TempDir()
			writeAFDCommand(t, filepath.Join(bin, "go"), "#!/bin/bash\necho unexpected-go-command\n")
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, "./run-e2e.sh")
			if err == nil || !strings.Contains(output, "error:") || strings.Contains(output, "unexpected-go-command") {
				t.Fatalf("incomplete HTTPS inputs reached the runner: %v %s", err, output)
			}
		})
	}
}

func TestAFDRetainedDiagnostic(t *testing.T) {
	tests := []struct {
		name, retention, enabled, script, want string
		fails                                  bool
	}{
		{"retained cleanup refused", "true", "true", "./cleanup.sh", "retained", true},
		{"invalid cleanup flag", "yes", "true", "./cleanup.sh", "true or false", true},
		{"retained focused runner", "true", "true", "./run-e2e.sh", "-ginkgo.label-filter=afd-private-http-proof", false},
		{"invalid runner flag", "yes", "true", "./run-e2e.sh", "true or false", true},
		{"retention without AFD", "true", "false", "./run-e2e.sh", "requires ENABLE_AZURE_FRONT_DOOR=true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("RETAIN_AFD_E2E_SETUP", tt.retention)
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", tt.enabled)
			bin := t.TempDir()
			writeAFDCommand(t, filepath.Join(bin, "go"), "#!/bin/bash\nprintf 'go %s\\n' \"$*\"\n")
			writeAFDCommand(t, filepath.Join(bin, "az"), "#!/bin/bash\nprintf 'az %s\\n' \"$*\"\n")
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, tt.script)
			if (err != nil) != tt.fails || !strings.Contains(output, tt.want) {
				t.Fatalf("retention workflow: output=%s error=%v", output, err)
			}
			if tt.fails && (strings.Contains(output, "az group delete") || strings.Contains(output, "go test")) {
				t.Fatalf("refused retention configuration performed work: %s", output)
			}
		})
	}
}

func TestAFDSetupReaderScope(t *testing.T) {
	tests := []struct {
		name, firstOwner, secondOwner, secondID string
		missingBinding, fails                   bool
		wantWrites                              int
	}{
		{"verified member groups", "member-1", "member-2", "", false, false, 7},
		{"foreign first owner", "unrelated", "member-2", "", false, true, 0},
		{"foreign second owner", "member-1", "unrelated", "", false, true, 0},
		{"foreign second cluster", "member-1", "member-2", "/subscriptions/foreign/clusters/member-2", false, true, 0},
		{"unobserved hub binding", "member-1", "member-2", "", true, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			log := installAFDCommandStubs(t)
			t.Setenv("AFD_TEST_MANAGED_BY", tt.firstOwner)
			t.Setenv("AFD_TEST_SECOND_MANAGED_BY", tt.secondOwner)
			t.Setenv("AFD_TEST_SECOND_CLUSTER_ID", tt.secondID)
			if tt.missingBinding {
				t.Setenv("AFD_TEST_EMPTY_BINDINGS", "true")
			}
			output, err := runAFDScript(t, "./install-afd.sh")
			if (err != nil) != tt.fails {
				t.Fatalf("scope validation: output=%s error=%v", output, err)
			}
			commands, readErr := os.ReadFile(log)
			if readErr != nil {
				t.Fatal(readErr)
			}
			writes := strings.Count(string(commands), "role assignment create")
			if writes != tt.wantWrites || strings.Contains(string(commands), "approve") {
				t.Fatalf("unexpected setup writes or approvals: %s", commands)
			}
			if !tt.fails {
				for _, member := range []string{"member-1", "member-2"} {
					want := "--assignee-object-id " + afdCluster("hub") + "-principal --assignee-principal-type ServicePrincipal --scope /subscriptions/test-subscription/resourceGroups/MC_" + afdCluster(member)
					if !strings.Contains(string(commands), want) {
						t.Errorf("missing hub Reader grant on verified %s node group", member)
					}
				}
			}
			if tt.missingBinding && !strings.Contains(output, "not independently observed") {
				t.Fatalf("missing binding evidence did not surface explicitly: %s", output)
			}
		})
	}
}

const afdAzureStub = `#!/bin/bash
set -euo pipefail
printf '%s\n' "$*" >>"$AFD_TEST_COMMAND_LOG"
jq -cn --args '$ARGS.positional' -- az "$@" >>"$AFD_TEST_COMMAND_LOG.jsonl"
if [[ "$1" == rest ]]; then kind=rest; shift; else kind="$1 $2"; shift 2; fi
verb="${1:-}"
if [[ "$kind" == "role assignment" || "$kind" == "network private-link-service" ]]; then
  kind="$kind $verb"
  shift
fi
case "$kind" in
  "account show") required="--subscription --query -o"; allowed="$required" ;;
  "aks show") required="--subscription --resource-group --name"; allowed="$required" ;;
  "group show") required="--subscription --name"; allowed="$required" ;;
  "network private-link-service show") required="--subscription --ids"; allowed="$required" ;;
  "role assignment create")
    required="--subscription --role --assignee-object-id --assignee-principal-type --scope"; allowed="$required" ;;
  "role assignment list") required="--subscription --scope"; allowed="$required --all" ;;
  "resource list") required="--subscription --resource-group -o"; allowed="$required" ;;
  "resource wait") required="--ids --api-version --interval --timeout"; allowed="$required --custom --deleted" ;;
  "resource delete") required="--ids --api-version"; allowed="$required" ;;
  rest) required="--method --url --body"; allowed="$required" ;;
  *) echo "unexpected Azure operation: $kind" >&2; exit 1 ;;
esac
declare -A options=()
while [[ $# -gt 0 ]]; do
  key="$1"
  [[ " $allowed " == *" $key "* && -z "${options[$key]+found}" ]] || {
    echo "invalid or repeated argument for $kind: $key" >&2; exit 2;
  }
  if [[ "$key" == --all || "$key" == --deleted ]]; then
    options[$key]=true
    shift
  else
    [[ $# -ge 2 && -n "$2" && "$2" != -* ]] || { echo "missing value for $key" >&2; exit 2; }
    options[$key]="$2"
    shift 2
  fi
done
for key in $required; do
  [[ -n "${options[$key]:-}" ]] || { echo "missing required argument $key" >&2; exit 2; }
done
[[ "${options[--subscription]:-test-subscription}" == test-subscription ]] || { echo "wrong subscription" >&2; exit 2; }
if [[ "$kind" == "role assignment list" && -n "${options[--all]:-}" && -n "${options[--scope]:-}" ]]; then
  echo "ERROR: group or scope are not required when --all is used" >&2
  exit 2
fi
if [[ "${AFD_TEST_FAIL_COMMAND:-}" == "$kind" ]]; then
  echo "injected CLI failure: $kind" >&2
  exit 23
fi
name="${options[--name]:-}"
scope="${options[--scope]:-}"
id="${options[--ids]:-}"
base="/subscriptions/test-subscription/resourceGroups/test-rg/providers/Microsoft.ContainerService/managedClusters"
case "$kind" in
  "account show")
    [[ "${options[--query]}" == tenantId && "${options[-o]}" == tsv ]]
    printf 'test-tenant\n' ;;
  "aks show")
    cluster_id="$base/$name"
    if [[ "$name" == "$MEMBER_2_AZURE_CLUSTER" && -n "${AFD_TEST_SECOND_CLUSTER_ID:-}" ]]; then cluster_id="$AFD_TEST_SECOND_CLUSTER_ID"; fi
    printf '{"id":"%s","nodeResourceGroup":"MC_%s","location":"test-location","identityProfile":{"kubeletidentity":{"objectId":"%s-principal","clientId":"%s-client"}}}\n' "$cluster_id" "$name" "$name" "$name" ;;
  "group show")
    member="${name#MC_}"
    if [[ "$member" == "$MEMBER_1_AZURE_CLUSTER" && "$AFD_TEST_MANAGED_BY" != member-1 ]]; then member="$AFD_TEST_MANAGED_BY"; fi
    if [[ "$member" == "$MEMBER_2_AZURE_CLUSTER" && "${AFD_TEST_SECOND_MANAGED_BY:-member-2}" != member-2 ]]; then member="$AFD_TEST_SECOND_MANAGED_BY"; fi
    printf '{"id":"/subscriptions/test-subscription/resourceGroups/%s","managedBy":"%s/%s"}\n' "$name" "$base" "$member" ;;
  "network private-link-service show")
    printf '{"id":"%s","provisioningState":"Succeeded"}\n' "$id" ;;
  "role assignment create"|"role assignment list")
    if [[ "$verb" == list && "${AFD_TEST_EMPTY_BINDINGS:-}" == true ]]; then printf '[]\n'; exit 0; fi
    printf '[{"principalId":"%s-principal","scope":"%s","roleDefinitionId":"/roles/acdd72a7-3385-48ef-bd42-f606fba81ae7"}]\n' "${HUB_AZURE_CLUSTER:-hub}" "$scope" ;;
  "resource list")
    files=()
    for policy_id in "$AFD_WAF_POLICY_ID" "${AFD_WAF_POLICY_ID}replacement"; do
      file="${AFD_TEST_WAF_STATE:-}.${policy_id##*/}"
      if [[ -s "$file" ]]; then files+=("$file"); fi
    done
    if [[ "${#files[@]}" -gt 0 ]]; then jq -s '.' "${files[@]}"; else printf '[]\n'; fi ;;
  rest)
    [[ "${options[--method]}" == put ]]
    id="${options[--url]#https://management.azure.com}"
    id="${id%%\?*}"
    [[ ( "$id" == "$AFD_WAF_POLICY_ID" || "$id" == "${AFD_WAF_POLICY_ID}replacement" ) &&
       "${options[--url]}" == "https://management.azure.com$id?api-version=2022-05-01" ]]
    jq --arg id "$id" --arg name "${id##*/}" '
      .id=$id | .name=$name | .type="Microsoft.Network/frontdoorWebApplicationFirewallPolicies" |
      .properties.provisioningState="Succeeded" | .properties.securityPolicyLinks=[] | .properties.frontendEndpointLinks=[]
    ' <<<"${options[--body]}" >"$AFD_TEST_WAF_STATE.${id##*/}" ;;
  "resource wait")
    [[ ( "$id" == "$AFD_WAF_POLICY_ID" || "$id" == "${AFD_WAF_POLICY_ID}replacement" ) &&
       "${options[--api-version]}" == 2022-05-01 &&
       "${options[--interval]}" == 15 && "${options[--timeout]}" == 900 ]]
    if [[ -n "${options[--custom]:-}" ]]; then
      case "${options[--custom]}" in
        "properties.provisioningState=='Succeeded'")
          jq -e '.properties.provisioningState=="Succeeded"' "$AFD_TEST_WAF_STATE.${id##*/}" >/dev/null ;;
        "properties.securityPolicyLinks=="*" && properties.frontendEndpointLinks=="*)
          jq -e '.properties.securityPolicyLinks==[] and .properties.frontendEndpointLinks==[]' "$AFD_TEST_WAF_STATE.${id##*/}" >/dev/null ;;
        *) echo "unexpected resource wait condition" >&2; exit 2 ;;
      esac
    fi ;;
  "resource delete")
    [[ ( "$id" == "$AFD_WAF_POLICY_ID" || "$id" == "${AFD_WAF_POLICY_ID}replacement" ) &&
       "${options[--api-version]}" == 2022-05-01 ]]
    : >"$AFD_TEST_WAF_STATE.${id##*/}" ;;
  *) echo "unexpected Azure operation: $kind" >&2; exit 1 ;;
esac
`

func TestAFDInstallationWithoutATM(t *testing.T) {
	afdTestEnvironment(t)
	log := installAFDCommandStubs(t)
	output, err := runAFDScript(t, "./install-afd.sh")
	if err != nil {
		t.Fatalf("installation failed: %s: %v", output, err)
	}
	commands, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"--role CDN Profile Contributor", "--role Reader",
		"--scope /subscriptions/test-subscription/resourceGroups/MC_" + afdCluster("member-1"),
		"--scope /subscriptions/test-subscription/resourceGroups/MC_" + afdCluster("member-2"),
		"helm install hub-gateway-controller-manager", "--set afd.enabled=true",
		"--set-string fleetSystemNamespace=fleet-system",
		"--set enablePrivateLinkOriginDiscovery=true", "--kube-context member-1-admin",
		"--kube-context member-2-admin", afdRegistry() + "/hub-gateway-controller-manager",
		"--assignee-object-id " + afdCluster("member-1") + "-principal", "--assignee-object-id " + afdCluster("member-2") + "-principal",
	} {
		if !strings.Contains(string(commands), want) {
			t.Errorf("missing installation prerequisite %q in %s", want, commands)
		}
	}
	// Only member identities get approval-capable roles, each on its own node group.
	for _, member := range []string{"member-1", "member-2"} {
		want := "--role Network Contributor --assignee-object-id " + afdCluster(member) + "-principal --assignee-principal-type ServicePrincipal --scope /subscriptions/test-subscription/resourceGroups/MC_" + afdCluster(member)
		if !strings.Contains(string(commands), want) {
			t.Errorf("missing member approval grant for %s", member)
		}
	}
	if strings.Count(string(commands), "Network Contributor") != 2 || strings.Contains(string(commands), "approve") ||
		strings.Count(string(commands), "role assignment create") != 7 {
		t.Fatalf("installation exceeded the bounded role preparation: %s", commands)
	}
}

func TestAFDCleanupApprovalMetadata(t *testing.T) {
	for _, tt := range []struct {
		name, legacy, want string
	}{
		{"member-only run reaches hub verification", "false", "verify tagged hub"},
		{"legacy caller grants require the setup revision", "true", "use the original setup revision"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("AFD_TEST_LEGACY_GRANT", tt.legacy)
			dir := t.TempDir()
			writeAFDCommand(t, filepath.Join(dir, "az"), `#!/bin/bash
set -euo pipefail
case "$1 $2" in
  "resource list")
    jq -n --arg name "$HUB_AZURE_CLUSTER" --arg run "$E2E_RUN_ID" --arg legacy "$AFD_TEST_LEGACY_GRANT" '
      [{name: $name, type: "Microsoft.ContainerService/managedClusters",
        id: ("/subscriptions/test-subscription/resourceGroups/test-rg/providers/Microsoft.ContainerService/managedClusters/" + $name),
        tags: ({"source":"fleet-networking", "fleet-e2e-run":$run, "fleet-e2e-atm":"false", "fleet-e2e-afd":"true"} +
          (if $legacy == "true" then {"fleet-e2e-auto-approval":"true"} else {} end))}]' ;;
  "aks show") echo "verify tagged hub" >&2; exit 23 ;;
  *) echo "unexpected Azure operation: $*" >&2; exit 1 ;;
esac
`)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			output, err := runAFDScript(t, "./cleanup-shared-group.sh")
			if err == nil || !strings.Contains(output, tt.want) {
				t.Fatalf("cleanup preflight: output=%s error=%v", output, err)
			}
		})
	}
}

func afdTestEnvironment(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Run POSIX harness tests with Go inside WSL, not a Windows Go process")
	}
	for _, name := range []string{
		"ENABLE_TRAFFIC_MANAGER", "ENABLE_AZURE_FRONT_DOOR", "ENABLE_GATEWAY_API",
		"ENABLE_AFD_PRIVATE_HTTP_PROOF", "AFD_PROOF_CONTROLLER_IMAGE", "REGISTRY",
		"ENABLE_AFD_PRIVATE_HTTPS_PROOF",
		"ORIGIN_TLS_NAMESPACE", "ORIGIN_TLS_HOSTNAME", "ORIGIN_AKV_NAME", "ORIGIN_AKV_CERT_NAME",
		"ORIGIN_AKV_CERT_VERSION",
		"ORIGIN_CERT_CHAIN_FILE", "ORIGIN_KEY_FILE",
		"RETAIN_AFD_E2E_SETUP",
		"HUB_CLUSTER", "MEMBER_CLUSTER_1", "MEMBER_CLUSTER_2",
		"E2E_RUN_ID", "E2E_RESOURCE_PREFIX", "E2E_TEST_PRINCIPAL_ID",
		"HUB_AZURE_CLUSTER", "MEMBER_1_AZURE_CLUSTER", "MEMBER_2_AZURE_CLUSTER", "REGISTRY_NAME",
		"HUB_GATEWAY_CONTROLLER_MANAGER_IMAGE_NAME", "HUB_GATEWAY_CONTROLLER_MANAGER_IMAGE_VERSION",
		"AFD_PROOF_CONTROLLER_NAMESPACE", "AFD_PROOF_CONTROLLER_DEPLOYMENT",
		"AFD_TEST_FAIL_COMMAND", "AFD_TEST_EMPTY_BINDINGS", "AFD_TEST_REAL_HELM",
		"AFD_TEST_SECOND_MANAGED_BY", "AFD_TEST_SECOND_CLUSTER_ID",
		"AFD_TEST_RENDERED",
		"AFD_TEST_WAF_STATE", "AFD_WAF_POLICY_NAME", "AFD_WAF_POLICY_ID",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("AZURE_SUBSCRIPTION_ID", "test-subscription")
	t.Setenv("AZURE_RESOURCE_GROUP", "test-rg")
	t.Setenv("AZURE_NETWORK_SETTING", "shared-vnet")
	t.Setenv("E2E_RUN_ID", "unit-afd-1")
	// Legacy HTTP cases opt out explicitly; default-selection tests clear these.
	t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", "false")
	t.Setenv("TAG", "candidate")
}

func afdCluster(name string) string {
	hash := sha256.Sum256([]byte("test-subscription/test-rg/unit-afd-1"))
	return fmt.Sprintf("fne%x-%s", hash[:8], strings.ReplaceAll(name, "-", ""))
}

func afdRegistry() string {
	hash := sha256.Sum256([]byte("test-subscription/test-rg/unit-afd-1"))
	return fmt.Sprintf("fne%xacr.azurecr.io", hash[:8])
}

func runAFDScript(t *testing.T, args ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("Bash is required for the E2E script tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "bash", args...).CombinedOutput()
	return string(output), err
}

func writeAFDCommand(t *testing.T, path, contents string) {
	t.Helper()
	// #nosec G306 -- Private mock executables need owner read/execute, with no group/world access.
	if err := os.WriteFile(path, []byte(contents), 0o500); err != nil {
		t.Fatal(err)
	}
}
