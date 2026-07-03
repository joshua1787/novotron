# Novotron AI — Next Work Order (for Codex)

_Generated: 2026-06-08 · HEAD: `4ebf570` (M27.2 Launch gate checklist) · Branch: `main`_

You are picking up a **complete build** (84 milestones, M1 → M27.2). The backend
runs, both the read and write POS loops are proven live. Your job is to take it
from "it runs on my machine" to **launch-ready**: pass the launch gate, make the
mobile app build, and tee up the first pilot.

Work top to bottom. Do not stop to ask for permission between steps — execute,
capture evidence, and only escalate if a gate **fails** in a way you cannot fix.
Commit after each numbered task with a clear message. Treat every `make`/`go`/
`flutter` command as authorized.

---

## 0. Ground truth (read before touching anything)

- **`SESSION_HANDOFF.md` is STALE and write-protected.** It claims the write
  path is "the next proof." That is wrong — the write path is **DONE**. Trust
  this file, not that one. If you can, delete or overwrite `SESSION_HANDOFF.md`
  with a pointer to this doc.
- **Build phase is finished.** Worktree was clean except this doc.
- **What is already proven live (2026-06-07):**
  - Read path: `make up` → migrations v29 → `seed-demo` → API `:8090`
    (`healthz`/`readyz` 200) → worker running → owner login → `/v1/alerts` →
    `/v1/digest` returns real tenant data.
  - Write path / core POS loop: owner login → `POST /v1/devices/pair-code` →
    `POST /v1/devices/pair` → staff PIN `POST /v1/staff/clock-in` →
    `POST /v1/sync/push` with a 3-event batch (BILL_OPENED / LINE_ADDED /
    PAYMENT_TAKEN) → worker projected the bill in <1s → `GET /v1/bills/{id}`
    shows GST lines and it is counted in `/v1/digest`.
- **Key mechanic:** bills are created through **`/v1/sync` event envelopes**, NOT
  `POST /v1/bills` (that route is read-only list/get). Any event whose payload
  carries `bill_id` enqueues a `billing.project_event` worker job. Device token →
  `Authorization: Bearer`; staff session → `X-Staff-Session-Token`.
- **Port rule:** services must never bind `8080`/`8081`. API is `8090`
  internally; production traffic enters through Caddy on `80`/`443`.

### Demo credentials (from `make seed-demo`)
- Owner: `owner@demo.novotron.ai` / `ChangeMe!Demo-Owner-2026`
- Staff PINs: manager `1357`, cashier `2468`, peer `8642`
- Org ID: `92000000-0000-4000-8000-000000000001`
- Outlet ID: `92000000-0000-4000-8000-000000000002`

### Known benign findings (NOT blockers — note them, don't chase them)
- Worker logs `ntfy 429 Too Many Requests`: stale notification-job backlog
  hitting the **local** ntfy container's rate limit. Config is correct
  (`http://localhost:8092`, not public ntfy.sh). Retry/backoff works as designed.
- ~1,400 stale `billing.project_event` jobs in the dev DB from old runs. New
  bills still project in ~1s. Optional drain only.

---

## How to boot the stack

```bash
cd "/Users/joshuav/Downloads/Novotron AI"
make up                                   # Postgres, MinIO, MailHog, ntfy
set -a && . ./deploy/.env.example && set +a
make migrate                              # idempotent; -> v29
make seed-demo                            # idempotent upsert
make run-api                              # serves :8090   (or: go run ./backend/cmd/api)
make run-worker                           # separate terminal (or: go run ./backend/cmd/worker)
# tear down: make down
```

Logs from prior session (may be rotated): `/tmp/novotron-api.log`,
`/tmp/novotron-worker.log`. A reference write-path driver lived at
`/tmp/drive_bill.sh`.

---

## TASK 1 — Re-confirm the full loop still runs (smoke)

Bring up the stack as above, then verify nothing regressed.

```bash
curl -s http://localhost:8090/healthz
curl -s http://localhost:8090/readyz
TOKEN=$(curl -s -X POST http://localhost:8090/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"email":"owner@demo.novotron.ai","password":"ChangeMe!Demo-Owner-2026"}' \
  | python3 -c 'import sys,json;print(json.load(sys.stdin)["access_token"])')
curl -s "http://localhost:8090/v1/digest?date=2026-06-06&outlet_id=92000000-0000-4000-8000-000000000002" \
  -H "Authorization: Bearer $TOKEN"
```

**Acceptance:** both health endpoints 200; login returns a JWT; digest returns
real numbers (net sales, bill count, payment mix, value-at-risk).
**If it fails:** fix the boot path before going further — nothing downstream
matters if the loop is broken.

---

## TASK 2 — Pass the launch gate (`docs/LAUNCH_CHECKLIST.md`)

This is the M27.2 gate for the first live pilot. Run the release-candidate
command set and record evidence in the checklist's **Evidence Log Template**.

```bash
make up
make migrate
make restore-test     # disaster-recovery: restores latest backup into throwaway DB + integrity SQL
make e2e              # backend/e2e/full_loop_test.go :: TestSeededDemoFullLoopE2E
make ci               # gitleaks govulncheck fmt-check lint sqlc-verify test e2e mobile-ci
make down
```

Then walk each gate row and confirm fresh passing evidence. The 11 gates and
their proof commands:

1. **Full pilot loop** — `make e2e` (`TestSeededDemoFullLoopE2E`).
2. **Restore-tested DR** — `make restore-test`; keep backup object IDs + run ID.
3. **Tenant isolation / RLS** — `go test -count=1 ./backend/internal/db`
   (`TestTenantRLSPolicies`, `TestStockTenantRLSPolicies`,
   `TestAlertsTasksTenantRLSPolicies`).
4. **AI narration validator + fallback** —
   `go test -count=1 ./backend/internal/ai ./backend/internal/alerts`.
5. **Backups off-server** — verify `deploy/.env.example` `WALG_OFFSITE_S3_PREFIX`
   + `BACKUP_REQUIRE_OFFSITE`; off-server object evidence.
6. **Secrets clean** — `make gitleaks`.
7. **GST IRN stub path** — `go test -count=1 ./backend/internal/gst`
   (`TestServiceEnqueuesAndGeneratesStubIRN`, `TestServiceRetriesThenFailsStubIRN`).
8. **Subscription dunning never blocks POS** —
   `go test -count=1 ./backend/cmd/api ./backend/internal/subscriptions ./backend/internal/billing ./backend/internal/sync`
   (`TestV1RoutesHaveExplicitSecurityGate`,
   `TestServiceLocksOwnerCockpitWritesAfterGraceAndRestoresOnPayment`).
9. **Observability / sync health** —
   `go test -count=1 ./backend/cmd/api ./backend/internal/synchealth`;
   confirm `deploy/uptime-kuma/monitors.json`.
10. **Reserved-port compliance** — `go test -count=1 ./backend/internal/config`
    (`TestDefaultHTTPAddrAvoidsReservedLocalPorts`,
    `TestDeployRuntimeConfigAvoidsReservedLocalPorts`).
11. **GST/secrets/port docs** — sanity-check `deploy/README.md`,
    `deploy/SECURITY.md`, `docs/DPDP_CONTROLS.md`.

**Acceptance:** every gate green with fresh evidence; fill the Evidence Log table
(Evidence / Result / Date / Operator / Artifact) and commit it into the pilot
release notes.
**If a gate fails:** fix the underlying code/config (do not weaken the test).
Record what broke and how you fixed it.

---

## TASK 3 — Make the mobile app build & pass CI

Flutter app lives in `mobile/` (28 Dart files, one screen per role,
**Android + iOS only** — no desktop targets). It has **not been verified to
compile**. Get it green.

```bash
make flutter-get        # pub get
make flutter-analyze    # dart analyze — fix every error
make flutter-test
make dart-test
make mobile-ci          # = flutter-analyze + flutter-test + dart-test
```

**Acceptance:** `make mobile-ci` passes clean. Fix analyzer errors, missing
deps, and broken tests. If a screen references an API route, confirm the route
exists in the backend (`/v1/...`) and the request/response shapes match.
**If you cannot get Flutter installed in this env:** document the exact blocker
(SDK version, missing toolchain) and leave `make mobile-ci` reproducible.

---

## TASK 4 — Optional cleanup (only if Tasks 1–3 are green)

- Drain the ~1,400 stale `billing.project_event` jobs and old notification jobs
  from the dev DB to silence the ntfy 429 noise. Verify a fresh bill still
  projects in ~1s afterward.
- Overwrite/replace the stale `SESSION_HANDOFF.md` so it points to this doc and
  reflects that the write path is done.

---

## TASK 5 — Decide & document the direction (hand back to owner)

Read `NOVOTRON_AI_EXPANSION_ROADMAP.md` (Stage 1 "Prove Trust") and
`NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md`. The strategic principle is:
**build the smallest complete operating loop and prove trust before expanding.**

Current open product gaps (state them plainly, do not silently build):
- **No desktop billing app** — Flutter targets Android/iOS only.
- **No web dashboard** — owner cockpit is mobile-only.

Produce a short recommendation memo (`docs/PILOT_GO_DECISION.md`) covering:
1. Is the gate green? (yes/no with evidence links)
2. Does the mobile app build and run the core POS loop?
3. Recommended next move: **(a)** run a real pilot on mobile as-is, **(b)** build
   a desktop billing target, or **(c)** build a web owner dashboard — with the
   trade-off for each. Default lean: **(a) pilot first**, since the roadmap's
   first proof is trust, not surface area.

Do NOT start building desktop/web without an explicit owner decision — flag it,
recommend, and stop.

---

## Definition of done for this work order

- [ ] Task 1: full loop re-confirmed live (health + login + digest).
- [ ] Task 2: all 11 launch gates green, Evidence Log filled, committed.
- [ ] Task 3: `make mobile-ci` passes (or blocker documented reproducibly).
- [ ] Task 4: stale-job drain done (optional) + `SESSION_HANDOFF.md` updated.
- [ ] Task 5: `docs/PILOT_GO_DECISION.md` written with a clear recommendation.

Commit each task separately. Keep messages in the existing style
(`Mxx.y: short summary`) or `chore:`/`fix:` where appropriate. End commit
messages with the project's standard trailer if one is in use.

---

# PHASE 2 — Pilot setup & provisioning (START HERE next session)

_Status as of 2026-06-08: Tasks 1–5 DONE (commits M27.3 → M27.8). Build +
launch gate + mobile CI are green. Everything below is the next phase: turning
a gate-green build into a real pilot on a real phone._

## Ground truth about keys/config (read first)

The app runs **end-to-end with ZERO paid keys.** Every external integration has
a fake/stub/local fallback by design. "Adding keys" promotes a piece from stub →
real; it is **provisioning, not missing code.** Nothing is broken or absent.

**The only AI integration** is alert narration (the wording on leakage alerts):
`AI_PROVIDER=anthropic` + `ANTHROPIC_API_KEY` + `AI_MODEL`. Without it
(`AI_PROVIDER=fake`), alerts still fully work with deterministic template copy —
detection, evidence, and value-at-risk are computed in Go, not by the AI.
Default model is `claude-3-5-haiku-latest` (consider bumping to current Haiku).

### What needs real values, by pilot priority

| Env / integration | Default (stub) | Real value needed when… | Priority |
|---|---|---|---|
| `JWT_SECRET` | example | always (auth security) | 🔴 Must |
| `POSTGRES_PASSWORD` / `PROD_*_DATABASE_URL` | dev defaults | always | 🔴 Must |
| `CADDY_DOMAIN` + TLS | localhost | phone hits a remote server (not same LAN) | 🔴 Must |
| `SMTP_HOST`/`SMTP_FROM` | MailHog local | owner gets digest email | 🟠 Should |
| `NTFY_PUBLIC_BASE_URL` | local container | owner gets phone push alerts | 🟠 Should |
| `AWS_*` / `WALG_OFFSITE_S3_PREFIX` | local dir | off-server DR backups (launch gate) | 🟠 Should |
| Observability (`GRAFANA_*`, `GLITCHTIP_*`, Uptime Kuma) | example creds | production monitoring | 🟠 Should |
| `ANTHROPIC_API_KEY` + `AI_PROVIDER=anthropic` | fake narrator | natural-language alert copy | 🟡 Optional |
| `GST_EINVOICE_ENABLED` + `GST_GSP_PROVIDER` | stub IRN | outlet above GST turnover threshold | 🟡 Optional |
| `SUBSCRIPTION_PROVIDER` + `RAZORPAY_WEBHOOK_SECRET` | stub | actually charging the restaurant | 🟡 Optional |
| `WHATSAPP_ENABLED` + token | disabled | WhatsApp alerts (ntfy/email already cover it) | 🟡 Optional |

**Minimum to run a real pilot:** real `JWT_SECRET`, real DB password, a reachable
server (domain+TLS or same Wi-Fi). Add `ANTHROPIC_API_KEY` + SMTP/ntfy to make
the demo feel polished. GST / Razorpay / WhatsApp stay stubbed until the pilot
proves trust.

## TASK 6 — Provision a real prod env file
Create `deploy/.env` from `deploy/.env.example`. Generate strong secrets
(`JWT_SECRET`, DB passwords, Grafana/GlitchTip admin, MinIO creds). Fill in
whatever real keys the owner has (Anthropic, domain, SMTP). Leave 🟡-optional
integrations on their stub defaults. **Never commit `deploy/.env`** (it is
gitignored / gitleaks-scanned — keep it that way).
**Acceptance:** `make prod-config` validates; no secret lands in git.

## TASK 7 — Stand up production & monitoring
`make prod-up` (or `make deploy`). Confirm Caddy serves HTTPS on the real domain,
`/healthz` + `/readyz` are 200 over TLS, point Uptime Kuma monitors at them, and
confirm one off-server backup object exists.
**Acceptance:** public `https://<domain>/healthz` 200; monitors live; backup
object present.

## TASK 8 — On-device dry run (the real untested path)
Install the Flutter app on a physical Android phone, point it at the deployed
backend, and drive **one real bill end-to-end**: staff PIN → device pair → open
bill → add line → take payment → owner sees it in `/v1/digest` and an alert fires
with evidence. This is the single most valuable thing left to prove.
**Acceptance:** a human completes a bill on a real phone against prod and the
owner sees it + an alert. Record evidence (bill number, projection time,
screenshots) in the pilot release notes.

## TASK 9 — Onboard the first pilot outlet
Pick **one** outlet (not five). Complete the **Pre-Pilot Baseline** and **Setup
Checklist** in `NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md` (capture their current
sales / cancellation / discount / wastage numbers so alerts have a baseline).
Then run 30 days and measure the one thing that matters: does the owner trust the
leakage alerts and find 3–5 meaningful signals?

**Still do NOT build desktop or web** without explicit owner sign-off
(`docs/PILOT_GO_DECISION.md`). Prove trust first.
