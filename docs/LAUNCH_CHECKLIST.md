# Novotron AI Launch Checklist

This is the M27.2 launch gate for the first live pilot. It complements the
[Pilot Validation Scorecard](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md),
which measures whether a restaurant owner trusts the product after go-live.

## Gate Rule

Do not onboard a pilot outlet or convert a release candidate to production
unless every gate below has fresh passing evidence from the same release
candidate. A gate is green only when its automated command passes or its
documented runbook has a dated evidence artifact.

Runtime port rule: Novotron services must not bind to `8080` or `8081`. The API
uses `8090` internally; production traffic enters through Caddy on `80` and
`443`.

## Release Candidate Commands

Run these commands for each production candidate:

```sh
make up
make migrate
make restore-test
make e2e
make ci
make down
```

`make restore-test` is separate from `make ci` because it validates disaster
recovery against the latest backup. Keep the command output, backup object IDs,
and restore-test run ID with the pilot release notes.

## Launch Gates

| Gate | Required Evidence | Automated Test or Runbook | Pilot Scorecard Link | Status |
|---|---|---|---|---|
| Full pilot loop | Seeded demo proves paired device, staff clock-in, offline billing, sync evidence, leakage alerts, owner review, completed manager task, digest, and notification. | `make e2e`; `backend/e2e/full_loop_test.go` `TestSeededDemoFullLoopE2E`. | [Setup Checklist](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#setup-checklist), [Daily Tracking](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#daily-tracking), [Alert Review Tracker](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#alert-review-tracker). | Green only with latest `make e2e` pass. |
| Restore-tested disaster recovery | Latest backup restores into a throwaway database, integrity SQL passes, and the worker records a successful `RESTORE_TEST` run. | `make restore-test`; `deploy/backup/README.md`; `scripts/restore-test.sh`; `scripts/restore-integrity-check.sql`. | [30-Day Decision Gate](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#30-day-decision-gate): billing reliability must be trusted. | Green only with dated restore evidence. |
| Tenant isolation and RLS | Cross-tenant reads and writes are blocked for core tenant data, stock data, alerts, and tasks. | `go test -count=1 ./backend/internal/db`; `backend/internal/db/rls_test.go` tests `TestTenantRLSPolicies`, `TestStockTenantRLSPolicies`, and `TestAlertsTasksTenantRLSPolicies`. | [Setup Checklist](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#setup-checklist): staff, devices, and outlet data must stay scoped to the correct tenant. | Green only with RLS test pass. |
| AI narration validator and fallback | Hallucinated numbers, banned wording, and provider errors fall back to deterministic safe copy. | `go test -count=1 ./backend/internal/ai ./backend/internal/alerts`; `backend/internal/ai/narrator_test.go`; `backend/internal/alerts/narration_worker_test.go`. | [Alert Quality Rules](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#alert-quality-rules): evidence-backed alert language must stay factual and neutral. | Green only with validator/fallback tests passing. |
| Backups off-server | Production backup config writes to a primary target and a provider outside the primary VM account. | `deploy/backup/README.md` WAL-G and off-server replication sections; `scripts/backup-walg.sh`; `deploy/backup/minio-replication.json`; `deploy/.env.example` `WALG_OFFSITE_S3_PREFIX` and `BACKUP_REQUIRE_OFFSITE`. | [30-Day Decision Gate](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#30-day-decision-gate): support workload and billing reliability must survive infrastructure failure. | Green only with off-server object evidence and restore evidence. |
| Secrets clean | Repository contains no committed runtime secrets, private keys, or production env files. | `make gitleaks`; `.gitleaks.toml`; `deploy/SECURITY.md`. | [Setup Checklist](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#setup-checklist): pilot setup must not leak owner, staff, or infrastructure credentials. | Green only with latest gitleaks pass. |
| GST IRN stub path | Paid qualifying bills enqueue IRN work, stub provider generates IRN, and retry exhaustion marks failure without blocking billing. | `go test -count=1 ./backend/internal/gst`; `backend/internal/gst/irn_test.go` tests `TestServiceEnqueuesAndGeneratesStubIRN` and `TestServiceRetriesThenFailsStubIRN`. | [Setup Checklist](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#setup-checklist): GST/tax settings and bill format must be ready before live billing. | Green only with GST tests passing. |
| Subscription dunning never blocks POS | Past-due subscriptions make owner cockpit writes read-only after grace, but POS sync, billing projection, and device/staff routes remain outside the owner cockpit guard. | `go test -count=1 ./backend/cmd/api ./backend/internal/subscriptions ./backend/internal/billing ./backend/internal/sync`; route test `TestV1RoutesHaveExplicitSecurityGate`; dunning test `TestServiceLocksOwnerCockpitWritesAfterGraceAndRestoresOnPayment`. | [30-Day Decision Gate](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#30-day-decision-gate): billing reliability cannot depend on subscription collection state. | Green only with route, dunning, sync, and billing tests passing. |
| Observability and sync health | `/healthz` and `/readyz` are monitored, Grafana/GlitchTip/Uptime Kuma are configured, and silent devices create owner-visible sync-health alerts and notifications. | `go test -count=1 ./backend/cmd/api ./backend/internal/synchealth`; `deploy/uptime-kuma/monitors.json`; `deploy/README.md`. | [Daily Tracking](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#daily-tracking): digest and sync status must be visible every pilot day. | Green only with health, readiness, monitor, and runbook evidence. |
| Reserved port compliance | API and production configs avoid `8080` and `8081`; Caddy owns public `80` and `443`. | `go test -count=1 ./backend/internal/config`; config tests `TestDefaultHTTPAddrAvoidsReservedLocalPorts` and `TestDeployRuntimeConfigAvoidsReservedLocalPorts`; `deploy/README.md`; `deploy/SECURITY.md`; `docs/DPDP_CONTROLS.md`. | [Setup Checklist](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md#setup-checklist): pilot deployment must use the documented network shape. | Green only with config tests and deploy config review. |

## Evidence Log Template

Copy this block into the release notes for each pilot release candidate:

| Evidence | Result | Date | Operator | Artifact |
|---|---|---|---|---|
| `make restore-test` |  |  |  |  |
| Off-server backup object and checksum |  |  |  |  |
| `make e2e` |  |  |  |  |
| `make ci` |  |  |  |  |
| Uptime Kuma monitors live |  |  |  |  |
| Pilot scorecard pre-pilot baseline complete |  |  |  |  |
