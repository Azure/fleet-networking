# Member-side AFD Private Link approval

**Status: implemented.** Approval runs whenever member private-origin discovery
is enabled. The live Azure flow, including the exact role, has not yet been
validated end to end.

## Motivation

For Zero-Public-Exposure Ingress, automate approval of AFD Premium connections
to member PLS/internal load balancers without requiring a person at each
checkpoint. AFD's shared-link status can be null while the PLS already shows a
Pending or Approved connection; request discovery must not depend on AFD Pending.

## Why the member approves

Each member already discovers and verifies the PLS bound to its exported
Service's internal frontend, and the PLS lives in the member's subscription.
Approving there keeps writes inside the member identity's existing Azure
boundary. The hub needs no PLS write permission and does not grant roles.

## Attribution

The hub knows the AFD profile and target PLS it configured, not the PLS
connection ID. AFD creates or reuses the managed private endpoint asynchronously
and does not report that ID. AFD resource names are not secret either:
`fleet-afd-<hash>` shares its hash with the public `fleet-ep-<hash>` endpoint
hostname, so a profile-name-only request message can be forged by anyone allowed
to request a private endpoint on the PLS.

The hub therefore ends each origin request message with
`approval-<hex>`, a domain-separated SHA-256 over the member Service UID and the
lowercased PLS resource ID (`pkg/common/privatelink`). The Service UID reaches
the hub through the member's InternalServiceExport and is not derivable from
public AFD names. The member recomputes the token from its own Service, so no
new hub-to-member API is needed.

Anyone who can read the Service UID can compute the token. This includes member
cluster readers and hub readers of InternalServiceExports. Members cannot read
other members' reserved hub namespaces. Enable approval only where those
principals are trusted to grant private access to the PLS.

## Behavior

1. After publishing the InternalServiceExport with a ready private origin, the
   member re-reads the discovered PLS by resource ID. It writes only if the PLS
   still references the load balancer frontend found by discovery and is
   `Succeeded`; the resource ID alone does not change when the frontend does.
2. It approves only `Pending` connections under that PLS whose description ends
   with the Service's token. A connection whose ID is outside the PLS is refused.
   The approved connection keeps the profile description without the token.
3. It never changes `Approved`, `Rejected` or `Disconnected` connections or
   requests without a token. This includes requests created before the feature,
   because origin drift checks do not rewrite request messages.
4. Approval runs on the existing two-minute private-origin rediscovery. Write
   failures return a retryable error and emit `PrivateLinkApprovalFailed`; the
   export itself is preserved. Successes emit `PrivateLinkApproved`.
5. PLS approval alone is not AFD readiness. Gateway status remains authoritative.
   Disabling discovery stops new approvals and does not revoke existing ones.

## Configuration and permissions

- The existing member flag `--enable-private-link-origin-discovery` / chart value
  `enablePrivateLinkOriginDiscovery` (default `false`) covers discovery and approval.
- Grant the member identity
  `Microsoft.Network/privateLinkServices/privateEndpointConnections/read` and
  `.../write` on each PLS the member should approve, in addition to discovery
  reads. Scope the role to those PLSes rather than the subscription.

## Remaining validation

- Prove the scoped role and installed-controller flow in a separately authorized
  live test, including untokened/foreign requests left Pending.
- Both AFD E2E proofs verify the matching PLS requests by reading their observed
  state. They rely on the member controller to approve them.

## References

- [Current design](gep-1748-gateway-api.md#asynchronous-approval)
- [Member chart approval guide](../../charts/member-net-controller-manager/README.md#automatic-afd-private-link-approval)
- [AFD Private Link lifecycle](https://learn.microsoft.com/azure/frontdoor/private-link)
- [Private Link RBAC permissions](https://learn.microsoft.com/azure/private-link/rbac-permissions)
