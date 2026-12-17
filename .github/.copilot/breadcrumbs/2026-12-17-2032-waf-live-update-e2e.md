# WAF live update and policy switch E2E

## Requirements and approval

- Follow-up to merged #476; user approved a separate PR covering attached-policy
  rule updates and switching the HTTPS Gateway between two run-owned WAF policies.
- Keep initial attachment, exact allowed/blocked traffic proof and cleanup.
- No live Azure run authorized. Validate offline on `test/afd-waf-live-updates`,
  created from `origin/main` at f7ee9c7c.

## Plan

1. [x] Provision and grant scoped access to a second run-owned fixture policy;
   include both exact names in existing shared cleanup.
2. [x] Update the attached policy's blocked path without changing Gateway intent;
   require new paths blocked and previous paths allowed with exact edge/app proof.
3. [x] Switch Gateway annotation to the second policy; independently verify the
   desired association and inverse traffic behavior, then both policies detached.
4. [x] Update docs and existing harness checks; run offline tests, compile and lint.

## Decisions

- Use the existing fixture JSON and custom 403 marker; do not mutate production
  policy definitions or add dependencies.
- Primary policy initially blocks `/fleet-waf-block`; its live update blocks
  `/fleet-waf-updated`. Replacement policy retains the original rule, making
  policy-switch enforcement distinguishable from the first policy.
- All live writes use the test caller. The Gateway controller still owns only
  the association, not the policy definitions.

## Implementation

- Setup applies the same baseline fixture to the primary policy and an exact
  `replacement` suffix policy; each receives policy-scoped hub access.
- The test caller updates the primary policy using the existing generic ARM SDK
  dependency and embedded JSON fixture, preserving source/run tags and waiting
  for the asynchronous operation with a 15-minute context deadline.
- Each phase checks root-level and nested blocking paths, exact custom HTTP 403
  response and Azure edge reference, previous-blocking-path application identity,
  and ordinary HTTPS traffic over an uninterrupted one-minute stability window.
- The live rule update must leave Gateway spec/annotations unchanged; the model
  and provider verification are reused without changing expected WAF identity.
- The policy switch changes only the Gateway WAF annotation and expected model
  WAF ID. Complete provider graph verification must observe the second policy;
  the endpoint hostname must stay the same and the original policy must detach.
- Gateway cleanup must preserve both policies without associations. Shared cleanup
  recognizes both exact derived names, removes role assignments and deletes both
  policies after their link inventories are empty, including failed-run cleanup.
- Existing shell mocks now track each fixture independently; the existing
  installed-CLI check also requires two successful fixture deletions.
- Changed files: HTTPS proof and WAF helper, WAF setup/cleanup script, shared
  cleanup allowlist, existing CLI mocks/check, E2E guide, certificate runbook,
  and this breadcrumb. No production-controller or dependency changes.

## Validation and risks

- Passed `GOTOOLCHAIN=go1.26.10 AFD_VALIDATE_LOCAL_TOOLS=true go test -race ./test/scripts -count=1`
  (25.940s). Local tool validation calls only installed CLI help.
- Passed `GOTOOLCHAIN=go1.26.10 go test -race -tags=e2e ./test/e2e -run '^TestPrivateHTTP' -count=1`
  (2.412s); compiles the complete E2E scenario without running `TestE2E`.
- Passed `GOTOOLCHAIN=go1.26.10 go vet -tags=e2e ./test/e2e ./test/scripts`.
- Passed `GOTOOLCHAIN=go1.26.10 make lint`, Bash syntax checks, patch whitespace
  and an added-local-Markdown-link target check (no new local links).
- The added two-policy cleanup assertion initially ran inside the CLI-command
  loop; moved it after EOF and reran the complete suite successfully.
- No live Azure reads/writes, E2E provisioning or cleanup performed.
- New live phases may need substantial propagation time and Azure costs;
successful offline checks are not live-enforcement evidence.
