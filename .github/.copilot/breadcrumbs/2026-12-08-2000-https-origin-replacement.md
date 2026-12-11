# Safe complete HTTPS origin replacement

## Requirement and approval

The user asked to validate and address the review finding that TLS hostname
rotation renames every origin and can attempt to delete the final origin while
its group remains associated with a route. The user explicitly approved:
observe suspended ingress, stage replacements while Disabled before final-origin
pruning, and verify stale absence/full inventory before reactivation.

No live Azure operations or pipeline restart are authorized by this change.

## Evidence and before/after

`backend.go` includes TLS hostname in origin names. `http_provision.go` currently
prunes every stale HTTPS origin before creating missing origins.
`withdrawal.go` already removes a route association before final-origin deletion,
consistent with the reported Azure restriction. The reported ARM rejection has
not been independently reproduced live.

Before: complete replacement can repeatedly attempt deletion of the last origin;
endpoint suspension alone retains the route association.

After: complete replacement first suspends ingress and observes Disabled state,
then reuses disabled staging to add replacements before pruning the final stale
origin. Partial replacement keeps existing isolate-before-add semantics when an
eligible desired origin remains. Current ownership, inventory, one-write and
reactivation guards remain authoritative.

## Plan and success criteria

1. [x] Add failing offline regressions for single- and multi-member complete
   replacement, observed suspension and replacement creation ordering.
2. [x] Implement the smallest lifecycle change using existing suspension/staging.
3. [x] Verify restart, failed staging, stale absence before reactivation, partial
   HTTPS isolation and HTTP compatibility using the existing mocked ARM boundary.
4. [x] Run affected package race tests, vet, configured lint and documentation
   link/whitespace checks. Record exact outcomes and live limitations.
5. [ ] Review, commit and publish normally; verify PR head and clean worktree.

## Implementation and validation

`http_provision.go` detects when every desired HTTPS origin is missing while
stale origins remain. Enabled ingress is suspended first; observed Disabled
ingress uses the existing disabled staging path to create a replacement.
Once a desired origin exists, the normal isolate-before-add path can prune
stale origins without emptying the associated group. The existing complete
inventory/absence checks remain the only path to reactivation.

`https_test.go` derives real old/new origin names from different TLS hostnames,
covers one and two members, and verifies SDK request ordering for suspension,
replacement creation, stale deletion, deletion-in-progress and endpoint
reactivation. Each lifecycle phase uses a fresh provider. Failed replacement
creation preserves the original Azure error and observed suspension.
The customer how-to, proposal and certificate runbook now explicitly describe
temporary rotation interruption rather than implying seamless migration.

Initial regression:
`go test -count=1 ./pkg/providers/azure/frontdoor -run "^TestHTTPSFullReplacementSuspendsThenStagesBeforePruning$"`
failed for all four single-/multi-member and Enabled/Disabled cases: the
unmodified provider attempted a stale-origin GET instead of suspension/staging.
The same command passed after the lifecycle fix.

Focused regression command:
`go test -count=1 ./pkg/providers/azure/frontdoor -run "^TestHTTPS(FullReplacement|Replacement)"`
passed.

Final validation passed:

```text
go test -count=1 -race ./pkg/providers/azure/frontdoor
go vet ./pkg/providers/azure/frontdoor
hack/tools/bin/golangci-lint-v1.64.7 run ./pkg/providers/azure/frontdoor/...
npx.cmd --no-install markdown-link-check --config .github\workflows\markdown.links.config.json --quiet docs\design\gep-1748-https-origins-proposal.md docs\howtos\gateway-api-afd-configuration.md test\https-origins-certificates.md .github\.copilot\breadcrumbs\2026-12-08-2000-https-origin-replacement.md
git diff --check
```

The complete provider race suite includes the existing partial HTTPS
isolate-before-add test, HTTP replacement/activation tests, withdrawal,
ownership/inventory rejection and cancellation/timeout checks. The new
regressions additionally cover a failed replacement PUT without pruning or
reactivation, retained stale origins, and a deletion still in progress.
No API, chart, generated artifact or dependency change is required.

## Remaining limitations and publication

Mocked ARM requests verify ordering, ownership guards and reported state; they
do not establish Azure's acceptance of a real hostname rotation or edge
enforcement timing. No new live test or pipeline restart was performed.
Run `195346597` uses the earlier `47dda57` revision and cannot validate this fix.

The validation record precedes commit/push. Final publication and remote/PR head
verification are recorded in git/PR history.

## References

- [HTTPS proposal](../../../docs/design/gep-1748-https-origins-proposal.md)
- [Prior hub-only revision](2026-12-08-1740-hub-only-origin-tls.md)
- [Provider lifecycle](../../../pkg/providers/azure/frontdoor/http_provision.go)
- [Existing route-before-last-origin withdrawal](../../../pkg/providers/azure/frontdoor/withdrawal.go)
