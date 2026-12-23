# Member-side AFD PLS auto-approval

## Requirements / user input
- "For the AFD work, I also want to automate PLS approval" — "automate via member controller".
- User: the hub knows which request it initiated; attribute requests via hub-initiated data, not ask again.
- Follow-up: "just enable by default, dont' need new flag".

## Decisions
- Hub knows profile + PLS, not the connection ID; profile names are derivable from the
  public AFD hostname, so a profile-only message is spoofable.
- Hub appends a per-Service token (SHA-256 of domain tag, member Service UID, lowercased
  PLS ID) to the origin request message. Member recomputes it. No API/CRD change.
- The member initializes the approval client whenever private-origin discovery is enabled.
  Keep the existing discovery default; remove the separate approval flag and chart value.
- Preserve the profile description without the token after approval, so the E2E checkpoint
  can still correlate early approvals.

## Plan / checklist
1. [x] Shared token helper `pkg/common/privatelink`.
2. [x] Hub request message carries token (frontdoor `requests.go`).
3. [x] Member approves only Pending, tokened, in-PLS connections after export publish.
4. [x] Client wiring to the existing discovery setting; no separate approval flag or chart value.
5. [x] Tests: approve/skip/foreign/out-of-PLS/403/discovery disabled.
6. [x] E2E helpers use prefix match; docs/charts updated.
7. [ ] Live Azure validation incl. minimal scoped RBAC (not authorized here).

## Before / after
- Before: every AFD private-origin connection needed manual PLS-owner approval.
- After: member auto-approves new tokened requests whenever discovery is enabled; legacy untokened
  requests stay manual.

## Validation
- go vet on changed packages; `make lint` clean.
- go test -race (envtest 1.35.0): member serviceexport, member manager cmd, hub gateway.
- go test frontdoor; go test -tags e2e ./test/e2e -run '^TestPrivateHTTP'; helm template.
- Follow-up: race suites for the member manager, serviceexport, hub gateway and frontdoor pass.
  Offline private HTTP tests and `make lint` pass. Helm renders the existing discovery argument
  for both values and no separate approval argument.

## Risks
- Live behavior and exact RBAC unverified.
- Anyone able to read the member Service UID can compute the token.
- Existing origins keep untokened messages until recreated.

## References
- docs/design/gep-1748-private-link-auto-approval-proposal.md
- charts/member-net-controller-manager/README.md#automatic-afd-private-link-approval

## Follow-up: E2E approval permission
- `test/scripts/install-afd.sh` grants each member kubelet identity Network Contributor on its
  own verified node resource group (PLSes are created later, so PLS scope is not possible at setup).
- `test/scripts/afd_test.go` asserts exactly those two member grants and 7 total assignments.
- The user requested removing test-caller approval entirely. HTTP and HTTPS proofs now observe
  member approval without writing. Setup and CI no longer take an AFD caller identity or grant
  it approval permissions. Traffic Manager setup is unchanged.
- Cleanup refuses legacy AFD caller-grant runs with instructions to use the original setup revision.
- Offline script tests, tagged HTTP/HTTPS proof tests, shell syntax, pipeline YAML and lint passed.
  The cleanup selector was checked against member, caller and out-of-scope grants; only the
  member grant on the verified node group was selected. No live Azure operations were run.
