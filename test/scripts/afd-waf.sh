#!/bin/bash
set -o errexit
set -o nounset
set -o pipefail

source "$(dirname "${BASH_SOURCE[0]}")/e2e-config.sh"
api_version=2022-05-01
fixture="$(dirname "${BASH_SOURCE[0]}")/../e2e/fixtures/waf-policy.json"

case "${1:?expected setup or cleanup}" in
setup)
  if [[ "$ENABLE_AFD_PRIVATE_HTTPS_PROOF" != true ]]; then
    exit 0
  fi
  principal="${2:?hub principal is required}"
  body="$(jq --arg run "$E2E_RUN_ID" \
    '.tags = {"source":"fleet-networking", "fleet-e2e-run":$run}' "$fixture")"
  az rest --method put --url "https://management.azure.com$AFD_WAF_POLICY_ID?api-version=$api_version" \
    --body "$body" >/dev/null
  az resource wait --ids "$AFD_WAF_POLICY_ID" --api-version "$api_version" \
    --custom "properties.provisioningState=='Succeeded'" --interval 15 --timeout 900
  az role assignment create --subscription "$AZURE_SUBSCRIPTION_ID" --role "Network Contributor" \
    --assignee-object-id "$principal" --assignee-principal-type ServicePrincipal --scope "$AFD_WAF_POLICY_ID" >/dev/null
  ;;
cleanup)
  if [[ "$RETAIN_AFD_E2E_SETUP" == true ]]; then
    echo "error: refusing WAF cleanup with retained setup" >&2
    exit 1
  fi
  resources="$(az resource list --subscription "$AZURE_SUBSCRIPTION_ID" --resource-group "$AZURE_RESOURCE_GROUP" -o json)"
  exists="$(jq --arg id "$AFD_WAF_POLICY_ID" 'any(.[]; (.id | ascii_downcase) == ($id | ascii_downcase))' <<<"$resources")"
  if [[ "$exists" == false ]]; then
    exit 0
  fi
  az resource wait --ids "$AFD_WAF_POLICY_ID" --api-version "$api_version" --interval 15 --timeout 900 \
    --custom "properties.securityPolicyLinks==\`[]\` && properties.frontendEndpointLinks==\`[]\`"
  az resource delete --ids "$AFD_WAF_POLICY_ID" --api-version "$api_version"
  az resource wait --ids "$AFD_WAF_POLICY_ID" --api-version "$api_version" --deleted --interval 15 --timeout 900
  ;;
*)
  echo "error: expected setup or cleanup" >&2
  exit 1
  ;;
esac
