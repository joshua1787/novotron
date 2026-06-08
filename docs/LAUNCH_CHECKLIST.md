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

## Evidence Log - 2026-06-08 Release Candidate

| Evidence | Result | Date | Operator | Artifact |
|---|---|---|---|---|
| Task 1 live smoke | Pass; documented boot path reached migrations v29, reseeded the demo tenant, served API health/readiness on `:8090`, issued an owner JWT, and returned real digest numbers: `net_sales=6600`, `bills_count=8`, `payment_mix={card:1180,cash:3380,upi:2040}`, `total_value_at_risk=1920`. | 2026-06-08 | Codex | `make up`; `make migrate`; `make seed-demo`; `make run-api`; `make run-worker`; `curl /healthz`; `curl /readyz`; `POST /v1/auth/login`; `GET /v1/digest?date=2026-06-06&outlet_id=92000000-0000-4000-8000-000000000002`. |
| `make restore-test` | Pass; restored the latest `pg_dump` backup into a throwaway `postgres:16` database and integrity SQL passed. Restored counts: `{"bills": 2251, "staff": 1652, "events": 6015, "outlets": 1477, "organizations": 1446}`. | 2026-06-08 | Codex | `.cache/backups/novotron-20260608T064134Z.sql.gz`; checksum `76797038693657fe34104e9e8e0ffe30c44d51793cca069b175f506a3a6cd642`; `restore_test=passed image=postgres:16`. |
| Off-server backup object and checksum | Pass for release-candidate tooling; backup runner rejects placeholder offsite targets, requires `mc`/`mcli` when `BACKUP_REQUIRE_OFFSITE=true`, and the dev MinIO proof still contains the separate S3-compatible offsite dump plus checksum. Replace this with real provider object evidence before accepting production pilot traffic. | 2026-06-08 | Codex | `s3://novotron-offsite-proof/novotron/postgres/novotron-20260608T065120Z.sql.gz` (`23M`) and `.sha256`; `deploy/.env.example` has `BACKUP_OFFSITE_TARGET`, `BACKUP_REQUIRE_OFFSITE`, and `WALG_OFFSITE_S3_PREFIX`. |
| `make e2e` | Pass; `backend/e2e/full_loop_test.go` `TestSeededDemoFullLoopE2E` proved owner login, device pairing, staff clock-in, POS sync, billing projection, alerts, task completion, digest, and notification path. | 2026-06-08 | Codex | `NOVOTRON_E2E=true go test -count=1 ./backend/e2e` -> `ok novotron/backend/e2e`. |
| `make ci` | Pass after stopping the Task 1 live worker process so package tests had exclusive access to the worker queue; included gitleaks, govulncheck, format check, golangci-lint, `go test -count=1 ./...`, backend e2e, Flutter analyze/test, and Dart tests. | 2026-06-08 | Codex | `make ci`; gitleaks scanned 82 commits with no leaks; govulncheck found 0 called vulnerabilities; Flutter analyze reported no issues; Flutter and Dart tests passed. |
| Task 3 mobile CI | Pass; Flutter dependencies resolved, analyzer reported no issues, the mobile widget test booted the staff POS shell, and Dart sync-engine tests passed including retry, force-upgrade, wipe-signal, and device-pairing coverage. | 2026-06-08 | Codex | `make flutter-get`; `make flutter-analyze`; `make flutter-test` -> `All tests passed!`; `make dart-test` -> `All tests passed!`; `make mobile-ci` -> `No issues found!` and all tests passed. |
| Tenant isolation and RLS | Pass. | 2026-06-08 | Codex | `go test -count=1 ./backend/internal/db` -> `ok`. |
| AI narration validator and fallback | Pass. | 2026-06-08 | Codex | `go test -count=1 ./backend/internal/ai ./backend/internal/alerts` -> `ok`. |
| Secrets clean | Pass. | 2026-06-08 | Codex | `make gitleaks` -> no leaks found across 82 commits. |
| GST IRN stub path | Pass. | 2026-06-08 | Codex | `go test -count=1 ./backend/internal/gst` -> `ok`. |
| Subscription dunning never blocks POS | Pass. | 2026-06-08 | Codex | `go test -count=1 ./backend/cmd/api ./backend/internal/subscriptions ./backend/internal/billing ./backend/internal/sync` -> `ok`. |
| Observability and sync health | Pass; tests cover sync-health behavior and `deploy/uptime-kuma/monitors.json` defines API health, API readiness, Grafana, and GlitchTip monitors. | 2026-06-08 | Codex | `go test -count=1 ./backend/cmd/api ./backend/internal/synchealth`; `python3 -m json.tool deploy/uptime-kuma/monitors.json`. |
| Reserved-port compliance | Pass; configs and docs keep the API on `8090` internally, reserve public traffic for Caddy on `80`/`443`, and avoid application binds on `8080`/`8081`. | 2026-06-08 | Codex | `go test -count=1 ./backend/internal/config`; reviewed `deploy/README.md`; `deploy/SECURITY.md`; `docs/DPDP_CONTROLS.md`. |
| GST, secrets, DPDP, and backup script docs | Pass. | 2026-06-08 | Codex | Reviewed `deploy/README.md`, `deploy/SECURITY.md`, `docs/DPDP_CONTROLS.md`; `sh -n scripts/backup-walg.sh scripts/restore-test.sh`. |
| Pilot scorecard pre-pilot baseline complete | Pending owner go/no-go; no live pilot outlet has been selected in this work order. | 2026-06-08 | Codex | To be completed from `NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md` before the first live pilot day. |
