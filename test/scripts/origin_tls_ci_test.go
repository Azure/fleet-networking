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

func TestHTTPSPipelineParametersAndFederationOrdering(t *testing.T) {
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
	if err := yaml.Unmarshal([]byte(readAFDFile(t, filepath.Join("..", "..", ".pipeline", "e2e-tests.yaml"))), &pipeline); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"afdOnly", "enableOriginTLS"} {
		found := false
		for _, parameter := range pipeline.Parameters {
			if parameter.Name == name {
				found = true
				if parameter.Default != false {
					t.Fatalf("%s must default off", name)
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
					job.Variables["ENABLE_AFD_PRIVATE_HTTPS_PROOF"] != "${{ lower(and(parameters.enableOriginTLS, eq(lower(scenario.value.ENABLE_AZURE_FRONT_DOOR), 'true'))) }}" ||
					job.Variables["ENABLE_ORIGIN_TLS"] != "$(ENABLE_AFD_PRIVATE_HTTPS_PROOF)" ||
					job.Variables["ORIGIN_TLS_NAMESPACE"] != "https-proof-$(E2E_RUN_ID)" {
					t.Fatal("pipeline must isolate opt-in HTTPS to AFD and choose a run-specific namespace")
				}
			}
		}
	}
	for _, step := range certificatePipelineSteps(t) {
		switch step.DisplayName {
		case "Set up E2E environment":
			script := step.Inputs.InlineScript
			preflight, setup, federation := strings.Index(script, "origin-tls-federation.sh preflight"),
				strings.Index(script, "make e2e-setup"), strings.Index(script, "origin-tls-federation.sh setup")
			if preflight < 0 || setup <= preflight || federation <= setup ||
				strings.Count(script, `if [[ "$ENABLE_AFD_PRIVATE_HTTPS_PROOF" == true ]]`) != 2 {
				t.Fatal("identity preflight must precede provisioning and gated federation must follow it")
			}
		case "Clean up this run's resources":
			script := step.Inputs.InlineScript
			if step.Condition != "always()" || !strings.Contains(script,
				"origin-tls-federation.sh cleanup\nfi\nmake e2e-cleanup") ||
				!strings.Contains(script, `if [[ "$ENABLE_AFD_PRIVATE_HTTPS_PROOF" == true ]]`) {
				t.Fatal("always-run cleanup must remove verified federation before AKS deletion")
			}
		}
	}
}

func TestHTTPSMemberCSIFlags(t *testing.T) {
	for _, proof := range []string{"false", enabled} {
		t.Run(proof, func(t *testing.T) {
			afdTestEnvironment(t)
			t.Setenv("ENABLE_AZURE_FRONT_DOOR", enabled)
			t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", proof)
			for key, value := range httpsCSIEnvironment() {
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
			for _, flag := range []string{"--enable-oidc-issuer", "--enable-workload-identity", "--enable-addons azure-keyvault-secrets-provider"} {
				want := 0
				if proof == enabled {
					want = 2
				}
				if strings.Count(calls, flag) != want {
					t.Fatalf("member CSI flags (%s): %s", flag, calls)
				}
			}
			if strings.Contains(calls, "-hub") {
				t.Fatal("member CSI setup must not provision the hub")
			}
		})
	}
}

func TestHTTPSFederationLifecycle(t *testing.T) {
	log, state := installOriginFederationStub(t)
	if err := os.WriteFile(state, []byte(`[{"name":"unrelated-shared-credential"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"preflight", "setup", "setup", "cleanup", "cleanup"} {
		output, err := runAFDScript(t, "./origin-tls-federation.sh", action)
		if err != nil {
			t.Fatalf("%s: %v %s", action, err, output)
		}
	}
	calls := readAFDFile(t, log)
	if strings.Count(calls, "federated-credential create ") != 2 || strings.Count(calls, "federated-credential delete ") != 2 {
		t.Fatalf("federation must be idempotent and manage only two run credentials: %s", calls)
	}
	var remaining []struct{ Name string }
	if err := json.Unmarshal([]byte(readAFDFile(t, state)), &remaining); err != nil ||
		len(remaining) != 1 || remaining[0].Name != "unrelated-shared-credential" {
		t.Fatalf("run credentials remain or unrelated credentials were changed: %+v %v", remaining, err)
	}
}

func TestHTTPSExternalIdentityFederation(t *testing.T) {
	for _, mode := range []string{"ID and name", "ID only", "case-insensitive ID"} {
		t.Run(mode, func(t *testing.T) {
			log, state := installOriginFederationStub(t)
			useExternalOriginIdentity(t)
			if mode == "ID only" {
				t.Setenv("ORIGIN_AKV_IDENTITY_NAME", "")
			} else if mode == "case-insensitive ID" {
				t.Setenv("ORIGIN_AKV_IDENTITY_RESOURCE_ID", strings.ToUpper(os.Getenv("ORIGIN_AKV_IDENTITY_RESOURCE_ID")))
			}
			for _, action := range []string{"preflight", "setup", "setup", "cleanup", "cleanup"} {
				if output, err := runAFDScript(t, "./origin-tls-federation.sh", action); err != nil {
					t.Fatalf("%s with %s: %v %s", action, mode, err, output)
				}
			}
			calls := readAFDFile(t, log)
			if strings.Count(calls, "federated-credential create ") != 2 ||
				strings.Count(calls, "federated-credential delete ") != 2 ||
				strings.TrimSpace(readAFDFile(t, state)) != "[]" {
				t.Fatalf("external federation was not idempotent or cleanup left credentials: %s", calls)
			}
		})
	}
}

func TestHTTPSIdentityResourceIDRejectsInvalidOrConflictingInput(t *testing.T) {
	const prefix = "/subscriptions/55555555-5555-5555-5555-555555555555/resourceGroups/fixture-identities/providers/"
	for _, id := range []string{
		"not-an-arm-id",
		"/subscriptions/not-a-uuid/resourceGroups/fixture-identities/providers/Microsoft.ManagedIdentity/userAssignedIdentities/shared-origin-identity",
		prefix + "Microsoft.KeyVault/vaults/shared-origin-identity",
		prefix + "Microsoft.ManagedIdentity/userAssignedIdentities/other-identity",
		prefix + "Microsoft.ManagedIdentity/userAssignedIdentities/shared-origin-identity/federatedIdentityCredentials/child",
		prefix + "Microsoft.ManagedIdentity/userAssignedIdentities/shared-origin-identity/",
		prefix + "Microsoft.ManagedIdentity/userAssignedIdentities/shared-origin-identity\n",
	} {
		t.Run(id, func(t *testing.T) {
			log, _ := installOriginFederationStub(t)
			t.Setenv("ORIGIN_AKV_IDENTITY_RESOURCE_ID", id)
			if output, err := runAFDScript(t, "./origin-tls-federation.sh", "preflight"); err == nil {
				t.Fatalf("invalid identity ID accepted: %s", output)
			}
			if _, err := os.Stat(log); !os.IsNotExist(err) {
				t.Fatalf("invalid identity reference reached Azure: %v", err)
			}
		})
	}
}

func TestHTTPSExternalIdentityFailsClosed(t *testing.T) {
	for _, fault := range []string{"identity-read", "identity-scope", "identity-client", "identity-tenant", "member-scope", "member-run", "credential-scope"} {
		t.Run(fault, func(t *testing.T) {
			log, state := installOriginFederationStub(t)
			useExternalOriginIdentity(t)
			if output, err := runAFDScript(t, "./origin-tls-federation.sh", "setup"); err != nil {
				t.Fatalf("prepare external federation: %v %s", err, output)
			}
			before := readAFDFile(t, state)
			t.Setenv("TLS_TEST_FAULT", fault)
			if output, err := runAFDScript(t, "./origin-tls-federation.sh", "cleanup"); err == nil {
				t.Fatalf("external cleanup accepted %s: %s", fault, output)
			}
			if readAFDFile(t, state) != before || strings.Contains(readAFDFile(t, log), "federated-credential delete ") {
				t.Fatal("external cleanup submitted an unverified credential for deletion")
			}
		})
	}
}

func useExternalOriginIdentity(t *testing.T) {
	t.Helper()
	t.Setenv("TLS_TEST_IDENTITY_SUBSCRIPTION", "55555555-5555-5555-5555-555555555555")
	t.Setenv("TLS_TEST_IDENTITY_GROUP", "fixture-identities")
	t.Setenv("ORIGIN_AKV_IDENTITY_RESOURCE_ID", "/subscriptions/"+os.Getenv("TLS_TEST_IDENTITY_SUBSCRIPTION")+
		"/resourceGroups/"+os.Getenv("TLS_TEST_IDENTITY_GROUP")+"/providers/Microsoft.ManagedIdentity/userAssignedIdentities/shared-origin-identity")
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
			for key, value := range httpsCSIEnvironment() {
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

func TestHTTPSFederationFailsClosed(t *testing.T) {
	for _, tt := range []struct {
		fault, action string
	}{
		{"identity-scope", "preflight"}, {"identity-client", "preflight"}, {"identity-tenant", "preflight"},
		{"identity-run-owned", "preflight"}, {"identity-read", "preflight"}, {"inventory-read", "setup"},
		{"inventory-invalid", "setup"}, {"member-run", "setup"}, {"member-scope", "setup"},
		{"issuer", "setup"}, {"create", "setup"}, {"create-unobserved", "setup"},
	} {
		t.Run(tt.fault, func(t *testing.T) {
			log, state := installOriginFederationStub(t)
			t.Setenv("TLS_TEST_FAULT", tt.fault)
			output, err := runAFDScript(t, "./origin-tls-federation.sh", tt.action)
			if err == nil {
				t.Fatalf("unverified prerequisites were accepted: %s", output)
			}
			if strings.TrimSpace(readAFDFile(t, state)) != "[]" || strings.Contains(readAFDFile(t, log), "federated-credential delete ") {
				t.Fatal("failed verification changed existing credentials")
			}
		})
	}
}

func TestHTTPSFederationRejectsForeignCredentialsAndFailedDeletion(t *testing.T) {
	for _, fault := range []string{"credential-issuer", "credential-subject", "credential-audience", "credential-scope", "member-run", "inventory-read", "delete", "delete-unobserved"} {
		t.Run(fault, func(t *testing.T) {
			log, state := installOriginFederationStub(t)
			if output, err := runAFDScript(t, "./origin-tls-federation.sh", "setup"); err != nil {
				t.Fatalf("prepare matching fixture: %v %s", err, output)
			}
			before := readAFDFile(t, state)
			t.Setenv("TLS_TEST_FAULT", fault)
			if output, err := runAFDScript(t, "./origin-tls-federation.sh", "cleanup"); err == nil {
				t.Fatalf("cleanup accepted %s: %s", fault, output)
			}
			if readAFDFile(t, state) != before {
				t.Fatal("unverified cleanup changed credentials")
			}
			if !strings.HasPrefix(fault, "delete") && strings.Contains(readAFDFile(t, log), "federated-credential delete ") {
				t.Fatal("unverified credential was submitted for deletion")
			}
		})
	}
}

func installOriginFederationStub(t *testing.T) (string, string) {
	t.Helper()
	afdTestEnvironment(t)
	t.Setenv("ENABLE_AZURE_FRONT_DOOR", enabled)
	t.Setenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF", enabled)
	for key, value := range httpsCSIEnvironment() {
		t.Setenv(key, value)
	}
	t.Setenv("ORIGIN_AKV_IDENTITY_NAME", "shared-origin-identity")
	t.Setenv("TLS_TEST_FAULT", "")
	t.Setenv("TLS_TEST_IDENTITY_SUBSCRIPTION", "test-subscription")
	t.Setenv("TLS_TEST_IDENTITY_GROUP", "test-rg")
	dir := t.TempDir()
	log, state := filepath.Join(dir, "calls"), filepath.Join(dir, "credentials")
	if err := os.WriteFile(state, []byte("[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TLS_TEST_CALLS", log)
	t.Setenv("TLS_TEST_STATE", state)
	t.Setenv("TLS_TEST_PREFIX", strings.TrimSuffix(afdCluster("hub"), "-hub"))
	writeAFDCommand(t, filepath.Join(dir, "az"), originFederationAzureStub)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log, state
}

const originFederationAzureStub = `#!/bin/bash
set -euo pipefail
printf '%s\n' "$*" >>"$TLS_TEST_CALLS"
operation="$1 $2"; shift 2
if [[ "$operation" == "identity federated-credential" ]]; then
  operation="$operation $1"; shift
fi
name=""; issuer=""; subject=""; audience=""; subscription=""; group=""
while (($#)); do
  case "$1" in
    --subscription) subscription="$2"; shift 2 ;;
    --resource-group) group="$2"; shift 2 ;;
    --identity-name) [[ "$2" == shared-origin-identity ]]; shift 2 ;;
    --name) name="$2"; shift 2 ;;
    --issuer) issuer="$2"; shift 2 ;;
    --subject) subject="$2"; shift 2 ;;
    --audiences) audience="$2"; shift 2 ;;
    -o) [[ "$2" == json ]]; shift 2 ;;
    *) echo "unexpected argument $1" >&2; exit 1 ;;
  esac
done
scope="/subscriptions/test-subscription/resourceGroups/test-rg/providers"
identity="/subscriptions/$TLS_TEST_IDENTITY_SUBSCRIPTION/resourceGroups/$TLS_TEST_IDENTITY_GROUP/providers/Microsoft.ManagedIdentity/userAssignedIdentities/shared-origin-identity"
case "$operation" in
  identity*)
    [[ "$subscription" == "$TLS_TEST_IDENTITY_SUBSCRIPTION" && "$group" == "$TLS_TEST_IDENTITY_GROUP" ]] ;;
  "aks show")
    [[ "$subscription" == test-subscription && "$group" == test-rg ]] ;;
  *) echo "unexpected Azure operation $operation" >&2; exit 1 ;;
esac
fault="$TLS_TEST_FAULT"
case "$operation" in
  "identity show")
    [[ "$name" == shared-origin-identity && "$fault" != identity-read ]]
    filter='.'
    case "$fault" in
      identity-scope) filter='.id = "/foreign/identity"' ;;
      identity-client) filter='.clientId = "foreign"' ;;
      identity-tenant) filter='.tenantId = "foreign"' ;;
      identity-run-owned) filter='.tags["fleet-e2e-run"] = "foreign"' ;;
    esac
    jq -n --arg id "$identity" --arg name "$name" --arg client "$ORIGIN_AKV_CLIENT_ID" --arg tenant "$ORIGIN_AKV_TENANT_ID" \
      '{id:$id,name:$name,clientId:$client,tenantId:$tenant}' | jq "$filter"
    ;;
  "aks show")
    [[ "$name" == "$TLS_TEST_PREFIX-member1" || "$name" == "$TLS_TEST_PREFIX-member2" ]]
    filter='.'
    case "$fault" in
      member-run) filter='.tags["fleet-e2e-run"] = "foreign"' ;;
      member-scope) filter='.id = "/foreign/cluster"' ;;
      issuer) filter='.oidcIssuerProfile.issuerUrl = "http://untrusted/"' ;;
    esac
    jq -n --arg id "$scope/Microsoft.ContainerService/managedClusters/$name" --arg issuer "https://issuer.example/$name/" \
      '{id:$id,tags:{source:"fleet-networking","fleet-e2e-run":"unit-afd-1"},oidcIssuerProfile:{enabled:true,issuerUrl:$issuer}}' | jq "$filter"
    ;;
  "identity federated-credential list")
    [[ "$fault" != inventory-read ]]
    filter='.'
    case "$fault" in
      inventory-invalid) filter='{}' ;;
      credential-issuer) filter='map(.issuer = "https://foreign/")' ;;
      credential-subject) filter='map(.subject = "foreign")' ;;
      credential-audience) filter='map(.audiences = ["foreign"])' ;;
      credential-scope) filter='map(.id = "/foreign/credential")' ;;
    esac
    jq "$filter" "$TLS_TEST_STATE"
    ;;
  "identity federated-credential create")
    [[ "$fault" != create ]]
    [[ "$name" == "$TLS_TEST_PREFIX-origin-member1" || "$name" == "$TLS_TEST_PREFIX-origin-member2" ]]
    [[ "$subject" == system:serviceaccount:https-proof-script:origin-serving ]]
    [[ "$audience" == api://AzureADTokenExchange ]]
    if [[ "$fault" != create-unobserved ]]; then
      jq --arg id "$identity/federatedIdentityCredentials/$name" --arg name "$name" --arg issuer "$issuer" --arg subject "$subject" --arg audience "$audience" \
        '. + [{id:$id,name:$name,issuer:$issuer,subject:$subject,audiences:[$audience]}]' "$TLS_TEST_STATE" >"$TLS_TEST_STATE.next"
      mv "$TLS_TEST_STATE.next" "$TLS_TEST_STATE"
    fi
    ;;
  "identity federated-credential delete")
    [[ "$fault" != delete ]]
    [[ "$name" == "$TLS_TEST_PREFIX-origin-member1" || "$name" == "$TLS_TEST_PREFIX-origin-member2" ]]
    if [[ "$fault" == delete-unobserved ]]; then exit 0; fi
    jq --arg name "$name" 'map(select(.name != $name))' "$TLS_TEST_STATE" >"$TLS_TEST_STATE.next"
    mv "$TLS_TEST_STATE.next" "$TLS_TEST_STATE"
    ;;
  *) echo "unexpected Azure mutation/read $operation" >&2; exit 1 ;;
esac
`
