#!/bin/bash
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/e2e-config.sh"
action="${1:-}"
if [[ "$ENABLE_AFD_PRIVATE_HTTPS_PROOF" != true ||
      ! "$action" =~ ^(preflight|setup|cleanup)$ ]]; then
  echo "error: TLS federation requires the HTTPS proof and preflight, setup or cleanup" >&2
  exit 1
fi
identity_id="${ORIGIN_AKV_IDENTITY_RESOURCE_ID:-}"
identity_name="${ORIGIN_AKV_IDENTITY_NAME:-}"
identity_subscription="$AZURE_SUBSCRIPTION_ID"
identity_group="$AZURE_RESOURCE_GROUP"
if [[ -n "$identity_id" ]]; then
  uuid_pattern='[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}'
  identity_pattern="^/subscriptions/($uuid_pattern)/resourcegroups/([a-z0-9_.()-]{1,90})/providers/microsoft[.]managedidentity/userassignedidentities/([a-z0-9][a-z0-9_-]{2,127})$"
  if [[ ! "${identity_id,,}" =~ $identity_pattern ]]; then
    echo "error: ORIGIN_AKV_IDENTITY_RESOURCE_ID must be an exact user-assigned managed identity ARM resource ID" >&2
    exit 1
  fi
  identity_subscription="${BASH_REMATCH[1]}"
  identity_group="${BASH_REMATCH[2]}"
  resource_name="${BASH_REMATCH[3]}"
  if [[ -n "$identity_name" && "${identity_name,,}" != "$resource_name" ]]; then
    echo "error: ORIGIN_AKV_IDENTITY_NAME conflicts with ORIGIN_AKV_IDENTITY_RESOURCE_ID" >&2
    exit 1
  fi
  identity_name="$resource_name"
fi
if [[ ! "$identity_name" =~ ^[a-zA-Z0-9][a-zA-Z0-9_-]{2,127}$ ]]; then
  echo "error: set ORIGIN_AKV_IDENTITY_RESOURCE_ID, or ORIGIN_AKV_IDENTITY_NAME for an identity in the test resource group" >&2
  exit 1
fi
test_args=(--subscription "$AZURE_SUBSCRIPTION_ID" --resource-group "$AZURE_RESOURCE_GROUP")
identity_args=(--subscription "$identity_subscription" --resource-group "$identity_group")
identity_id="${identity_id:-/subscriptions/$identity_subscription/resourceGroups/$identity_group/providers/Microsoft.ManagedIdentity/userAssignedIdentities/$identity_name}"
identity="$(az identity show "${identity_args[@]}" --name "$identity_name" -o json)"
if ! jq -e --arg id "$identity_id" --arg client "$ORIGIN_AKV_CLIENT_ID" --arg tenant "$ORIGIN_AKV_TENANT_ID" \
  --arg prefix "$E2E_RESOURCE_PREFIX" '
  (.id | ascii_downcase) == ($id | ascii_downcase) and
  (.clientId | ascii_downcase) == ($client | ascii_downcase) and
  (.tenantId | ascii_downcase) == ($tenant | ascii_downcase) and
  (.tags["fleet-e2e-run"] // "") == "" and
  (.name | ascii_downcase | startswith($prefix) | not)
' <<<"$identity" >/dev/null; then
  echo "error: existing origin identity does not match the approved scope/client/tenant" >&2
  exit 1
fi
if [[ "$action" == preflight ]]; then
  echo "Origin Workload Identity reference verified; AKV permission remains an external prerequisite."
  exit 0
fi

subject="system:serviceaccount:$ORIGIN_TLS_NAMESPACE:origin-serving"
for index in 1 2; do
  member_var="MEMBER_${index}_AZURE_CLUSTER"
  member="${!member_var}"
  name="${E2E_RESOURCE_PREFIX}-origin-member${index}"
  credentials="$(az identity federated-credential list "${identity_args[@]}" \
    --identity-name "$identity_name" -o json)"
  credential="$(jq -ce --arg name "$name" 'arrays | [.[] | select(.name == $name)]' <<<"$credentials")"
  if [[ "$(jq 'length' <<<"$credential")" == 0 && "$action" == cleanup ]]; then
    echo "Origin federation already absent for member-$index."
    continue
  fi
  cluster="$(az aks show "${test_args[@]}" --name "$member" -o json)"
  cluster_id="/subscriptions/$AZURE_SUBSCRIPTION_ID/resourceGroups/$AZURE_RESOURCE_GROUP/providers/Microsoft.ContainerService/managedClusters/$member"
  if ! jq -e --arg id "$cluster_id" --arg run "$E2E_RUN_ID" '
    (.id | ascii_downcase) == ($id | ascii_downcase) and
    .tags.source == "fleet-networking" and .tags["fleet-e2e-run"] == $run and
    .oidcIssuerProfile.enabled == true and
    (.oidcIssuerProfile.issuerUrl | type == "string" and startswith("https://") and endswith("/"))
  ' <<<"$cluster" >/dev/null; then
    echo "error: refusing origin federation for an unverified member/issuer" >&2
    exit 1
  fi
  issuer="$(jq -er '.oidcIssuerProfile.issuerUrl' <<<"$cluster")"
  if [[ "$(jq 'length' <<<"$credential")" == 0 ]]; then
    az identity federated-credential create "${identity_args[@]}" \
      --identity-name "$identity_name" --name "$name" --issuer "$issuer" \
      --subject "$subject" --audiences api://AzureADTokenExchange >/dev/null
    credential="$(az identity federated-credential list "${identity_args[@]}" \
      --identity-name "$identity_name" -o json |
      jq -ce --arg name "$name" 'arrays | [.[] | select(.name == $name)]')"
  fi
  if ! jq -e --arg id "$identity_id/federatedIdentityCredentials/$name" --arg issuer "$issuer" --arg subject "$subject" '
    length == 1 and (.[0].id | ascii_downcase) == ($id | ascii_downcase) and
    .[0].issuer == $issuer and .[0].subject == $subject and
    .[0].audiences == ["api://AzureADTokenExchange"]
  ' <<<"$credential" >/dev/null; then
    echo "error: refusing an unverified or conflicting origin federation" >&2
    exit 1
  fi
  if [[ "$action" == cleanup ]]; then
    az identity federated-credential delete "${identity_args[@]}" \
      --identity-name "$identity_name" --name "$name"
    remaining="$(az identity federated-credential list "${identity_args[@]}" \
      --identity-name "$identity_name" -o json)"
    if ! jq -e --arg name "$name" 'arrays | all(.[]; .name != $name)' <<<"$remaining" >/dev/null; then
      echo "error: origin federation deletion was not observed" >&2
      exit 1
    fi
  fi
done
