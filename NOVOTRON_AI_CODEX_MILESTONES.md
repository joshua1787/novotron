# Novotron AI — Codex Build Manual (Scratch → Production)

> **Purpose.** This is the single source of truth for an autonomous coding agent
> (Codex) to build Novotron AI from an empty repository to a production-ready,
> self-hosted system **without human intervention**. Work milestones in order.
> Inside a milestone, work steps in order. Do not skip. Do not redesign.
>
> Each **step** is a self-contained prompt: paste it, implement it, run its
> acceptance checks, and only advance when every check is green.

---

## 0. Operating Contract (READ FIRST — applies to every step)

You are an autonomous engineer. For **every step** below, follow this loop exactly:

1. **Load context.** Read the files the step references and any files it will
   touch. Never edit a file you have not read.
2. **Implement** exactly what the step's *Deliverables* list says. Match existing
   code style. Do not invent scope. Do not pull in dependencies the step does not
   name.
3. **Write the tests** the step requires (or extend existing ones).
4. **Self-verify.** Run the *Acceptance* commands. They must pass with no manual
   steps. If a command needs services, bring them up via `make up` (defined in
   M0) first.
5. **Gate.** If any acceptance check fails, fix and re-run. **Do not advance to
   the next step until all checks for the current step pass.**
6. **Commit.** One commit per step: `git commit -m "M<n>.<s>: <title>"`.
   Never commit on a red test suite. Never `--force`.
7. **Record.** Append one line to `PROGRESS.md`: `M<n>.<s> ✅ <title> (<date>)`.

### Global rules (never violate)
- **Append-only money.** Financial records are never updated or deleted in place.
  Corrections are *new reversal events*. (See M4, M5, M8.)
- **Tenant safety.** Every tenant table carries `org_id` and is protected by
  Postgres Row-Level Security. `org_id` comes from the authenticated session,
  never from a request body. (See M3.)
- **AI never concludes.** The AI layer only restates numbers produced by the
  deterministic rules engine. It must never assert theft/fraud/guilt. Every AI
  output is validated against source numbers and falls back to a template on
  mismatch. (See M11.)
- **Offline-first.** The POS must complete a sale with no network. Sync is
  retry-forever and idempotent. The server assigns canonical ordering. (See M17.)
- **Secrets** live in env/secret stores, never in git. `.env.example` is
  committed; `.env` is git-ignored.
- **Reserved local ports.** Do not bind Novotron services to `8080` or `8081`.
  The default local API port is `8090` unless an environment-specific config
  says otherwise.
- **Determinism in tests.** No test may depend on network, wall-clock time, or
  AI. Inject clocks and fakes.
- **Every step ships green.** `make ci` (defined in M0.4) must pass at the end of
  every step from M0.4 onward.

### Definition of "Production-ready" (the finish line)
A fresh Linux VPS can run `make deploy` and obtain: HTTPS API + worker + Postgres
+ MinIO + observability, automated off-server backups with a tested restore,
multi-tenant isolation proven by tests, a Flutter POS that bills offline and
syncs, an owner cockpit showing evidence-backed leakage alerts, GST-compliant
invoices, and SaaS subscription billing — all reproducible from this repo.

### Tech stack (do not substitute without an ADR — see M0.5)
- **Backend:** Go (latest stable). Modular monolith. `cmd/api`, `cmd/worker`,
  `cmd/migrate`. Stdlib-first HTTP (`net/http` + `chi` router allowed).
- **DB:** PostgreSQL 16+. Migrations via `goose`. Queries via `sqlc` (typed).
- **Event/job bus:** Postgres only — `outbox` table + `jobs` table with
  `SELECT … FOR UPDATE SKIP LOCKED`. **No NATS/Redis** until a documented
  bottleneck (M15 note).
- **Object storage:** MinIO (S3 API).
- **Reverse proxy/TLS:** Caddy (automatic Let's Encrypt).
- **Mobile/desktop:** Flutter; local store Drift (SQLite).
- **AI:** pluggable gateway; default provider = Anthropic Claude (Haiku for cost),
  behind an interface so it can be swapped or run fully offline.
- **Observability:** Loki + Grafana (logs first), Uptime Kuma, OpenTelemetry
  traces optional. GlitchTip for errors.
- **Containers:** Docker + docker-compose (dev and prod overlays).

### Reference assets already in this repo (read, don't delete)
- `apps/api/lib/detectors.js`, `narrator.js`, `digest.js` — **behavioral
  reference** for the Go rules engine (M9) and AI narrator (M11). Port the
  *logic*, not the storage.
- `apps/api/data/seed-data.js` — canonical bill fields and demo entities.
- `NOVOTRON_AI_STAGE_1_PRD.md`, `NOVOTRON_AI_COMPLETE_BLOCK_DIAGRAM.md`,
  `CODEX_BUILD_SPEC.md` — product intent. Architecture in *this* file wins on
  conflict.

---

## Milestone Map

| # | Milestone | Outcome |
|---|---|---|
| M0 | Repo, tooling, CI | Reproducible dev env, `make` targets, green CI |
| M1 | Database foundation (migration #1) | All expensive-to-retrofit schema in place |
| M2 | Go backend skeleton | api+worker+migrate run, health, config, logging |
| M3 | Auth & multi-tenancy | Orgs/users/devices, JWT, RLS, pairing/revocation |
| M4 | Sync & event ingest | Idempotent append-only ingest, server ordering, outbox |
| M5 | Billing domain | Bills/lines/payments/discount/cancel/reversal + GST calc |
| M6 | Catalog & staff | Menu, recipes, staff lifecycle (stable IDs) |
| M7 | Shifts & cash reconciliation | Shift sessions, cash count variance |
| M8 | Audit & reversal model | Append-only audit, reversal correctness |
| M9 | Rules engine (leakage) | 5 named rules, baselines, precision tracking |
| M10 | Inventory & stock variance | Analog-hole defense |
| M11 | AI summary gateway | Narrate-not-conclude + validation + fallback |
| M12 | Alerts & owner cockpit API | Digest, evidence links, review feedback loop |
| M13 | Manager tasks | Follow-up loop |
| M14 | Notifications | ntfy/email/WhatsApp tiered delivery |
| M15 | Worker platform | jobs queue, schedulers, baseline recompute |
| M16 | Purchasing & vendor price | Purchase events, price-drift alerts |
| M17 | Flutter foundation | Offline SQLite, sync queue, idempotency outbox |
| M18 | Flutter Staff POS | Offline billing UI end-to-end |
| M19 | Flutter Owner cockpit | Digest + evidence + review UI |
| M20 | Flutter Manager app | Task list UI |
| M21 | GST e-invoicing | IRN/QR via GSP, async + retry |
| M22 | SaaS subscription billing | Razorpay subscriptions, dunning |
| M23 | Observability | Loki/Grafana/Uptime Kuma, sync-health |
| M24 | Backups & DR | pgBackRest off-server + tested restore |
| M25 | Security & DPDP | Secrets, encryption, retention, consent |
| M26 | Production deploy | Caddy + compose prod, one-command deploy |
| M27 | E2E acceptance & pilot | Full-loop green, pilot checklist |

---

# M0 — Repository, Tooling & CI

**Goal:** a clean monorepo any machine can build and test reproducibly.

### Step 0.1 — Initialize monorepo skeleton
**Codex prompt:**
> Create a Go module `novotron` at repo root with this layout (empty dirs get a
> `.keep`): `backend/cmd/{api,worker,migrate}`, `backend/internal/{config,
> httpx,db,auth,tenant,catalog,billing,payments,shifts,inventory,purchasing,
> audit,sync,rules,intelligence,alerts,digest,tasks,notifications,ai,platform}`,
> `backend/migrations`, `backend/sqlc`, `mobile/`, `deploy/`, `docs/adr/`.
> Add root `go.mod` (latest Go), `.gitignore` (Go, Flutter, `.env`, `data/`,
> build artifacts), `.editorconfig`, and `PROGRESS.md` with a header.
> Move the existing `apps/` to `reference/legacy-node/` unchanged and add a
> `reference/README.md` explaining it is a behavioral reference only.
**Deliverables:** dir tree, `go.mod`, `.gitignore`, `PROGRESS.md`, `reference/`.
**Acceptance:**
- [ ] `go build ./...` succeeds (no-op build of empty packages is fine).
- [ ] `git status` clean after commit; `apps/` no longer at root.

### Step 0.2 — Dev infrastructure via docker-compose
**Codex prompt:**
> Create `deploy/docker-compose.dev.yml` with services: `postgres` (16,
> healthcheck, volume), `minio` (with console, healthcheck, volume), and
> `mailhog` (for email tests). Add `deploy/.env.example` with all needed vars
> (DB DSN, MinIO keys, JWT secret placeholder). No app containers yet.
**Deliverables:** compose file, `.env.example`.
**Acceptance:**
- [ ] `docker compose -f deploy/docker-compose.dev.yml up -d` brings all services healthy.
- [ ] `docker compose … ps` shows healthy; teardown works.

### Step 0.3 — Makefile (the autonomous control surface)
**Codex prompt:**
> Create a root `Makefile` with targets: `up`/`down` (dev compose),
> `migrate`/`migrate-down`, `sqlc` (generate), `run-api`, `run-worker`,
> `test` (go test ./...), `lint` (golangci-lint), `fmt`, `tidy`, and a composite
> `ci` = `fmt-check + lint + sqlc-verify + test`. Targets must work on a clean
> checkout (auto-install tool versions into `./bin` pinned in `tools.go`).
**Deliverables:** `Makefile`, `backend/tools.go` with pinned tool deps.
**Acceptance:**
- [ ] `make up` then `make down` works.
- [ ] `make fmt lint test` all succeed on the empty skeleton.

### Step 0.4 — CI pipeline
**Codex prompt:**
> Add GitHub Actions `.github/workflows/ci.yml` that, on push/PR: spins up
> Postgres+MinIO as services, runs `make ci`, and runs migrations against the
> service DB. Cache Go modules. Fail the job if `sqlc` output is stale or
> `gofmt` would change files.
**Deliverables:** CI workflow.
**Acceptance:**
- [ ] Workflow YAML validates; `make ci` (the same command CI runs) passes locally.

### Step 0.5 — ADR process
**Codex prompt:**
> Add `docs/adr/0001-architecture-baseline.md` recording the stack decisions from
> this manual's Operating Contract (modular monolith, Postgres-only bus, RLS,
> append-only, offline-first, AI-never-concludes). Add `docs/adr/TEMPLATE.md`.
> Rule for future steps: any deviation from the named stack requires a new ADR.
**Acceptance:**
- [ ] ADR 0001 exists and lists every "Global rule" with a one-line rationale.

**M0 Definition of Done:** clean checkout → `make up && make ci` green; CI green.

---

# M1 — Database Foundation (Migration #1)

**Goal:** put every *expensive-to-retrofit* decision into the first migrations so
later milestones never need destructive schema changes. This is the highest-
leverage milestone — get it right.

### Step 1.1 — Tenancy & identity core
**Codex prompt:**
> Create goose migration creating: `organizations(id uuid pk, name, gstin,
> created_at)`, `outlets(id uuid pk, org_id fk, name, address, gstin,
> place_of_supply, created_at)`, `users(id uuid pk, org_id fk, role
> [OWNER|MANAGER|ADMIN], email, phone, password_hash, status, created_at)`,
> `staff(id uuid pk, org_id fk, current_outlet_id fk null, role, display_name,
> pin_hash, status [ACTIVE|INACTIVE], consent_given_at null, created_at)`,
> `staff_outlet_history(id, staff_id, outlet_id, from_ts, to_ts null)`,
> `devices(id uuid pk, org_id fk, outlet_id fk, public_key text, status
> [ACTIVE|REVOKED], token_version int default 1, paired_at, last_seen_at null)`.
> Every table has `org_id` except `organizations`. Add FK indexes.
**Acceptance:**
- [ ] `make migrate` applies and `make migrate-down` reverts cleanly.
- [ ] A smoke SQL test inserts an org→outlet→user→staff→device chain.

### Step 1.2 — Append-only event log, partitioned
**Codex prompt:**
> Create `events` as a **range-partitioned** table by a `server_seq_ts timestamptz`
> column: columns `event_id uuid`, `org_id`, `outlet_id`, `device_id`,
> `staff_id null`, `local_seq bigint`, `server_seq bigserial`, `client_ts`,
> `server_seq_ts default now()`, `type text`, `schema_version int`,
> `payload jsonb`, `bill_id uuid null`. Unique constraint on
> `(device_id, local_seq)` (idempotency). Create the current + next month
> partitions and a SQL function `ensure_event_partition(month)` to create future
> ones. Index `(org_id, outlet_id, server_seq)` and `(bill_id)`.
**Acceptance:**
- [ ] Insert duplicate `(device_id, local_seq)` is rejected by the unique index.
- [ ] `ensure_event_partition` creates a partition; insert routes into it.

### Step 1.3 — Outbox & jobs tables (the bus)
**Codex prompt:**
> Create `outbox(id bigserial pk, org_id, topic text, payload jsonb,
> created_at, published_at null)` and `jobs(id bigserial pk, org_id null, kind
> text, payload jsonb, run_after timestamptz default now(), attempts int default
> 0, max_attempts int default 20, locked_at null, locked_by null, status
> [PENDING|DONE|DEAD] default PENDING, last_error null, created_at)`. Index for
> `SELECT … FOR UPDATE SKIP LOCKED` polling (`status, run_after`).
**Acceptance:**
- [ ] Concurrent `SELECT … FOR UPDATE SKIP LOCKED LIMIT 1` from two sessions
      returns two different rows (proves no double-pick).

### Step 1.4 — Billing & GST schema (tax fields in from day one)
**Codex prompt:**
> Create `bills(id uuid pk, org_id, outlet_id, bill_number text, staff_id,
> shift_session_id null, status [DRAFT|PAID|CANCELLED], payment_mode null,
> gross_minor bigint, discount_minor bigint, net_minor bigint, value_before_minor,
> value_after_minor, edited_after_payment bool default false, gstin_buyer null,
> place_of_supply, irn text null, irn_qr text null, irn_status
> [NA|PENDING|GENERATED|FAILED] default NA, created_at, paid_at null,
> cancelled_at null, edited_at null)`. Create `bill_lines(id, bill_id, org_id,
> menu_item_id, name, qty, rate_minor, hsn_sac_code, taxable_minor, cgst_rate,
> cgst_minor, sgst_rate, sgst_minor, igst_rate, igst_minor, line_total_minor)`.
> All money is integer minor units (paise). Create `payments(id, bill_id, org_id,
> mode, amount_minor, ref null, settled bool default false, created_at)`.
> Unique `(org_id, outlet_id, bill_number)`.
**Acceptance:**
- [ ] Insert a bill + 2 lines + payment; sums reconcile (`net = gross - discount`).
- [ ] Bill number uniqueness enforced per outlet.

### Step 1.5 — Row-Level Security on every tenant table
**Codex prompt:**
> Enable RLS on every table that has `org_id`. For each, add policy
> `USING (org_id = current_setting('app.current_org', true)::uuid)` for SELECT/
> UPDATE/DELETE and a matching `WITH CHECK` for INSERT. Create a dedicated DB
> role `novotron_app` that is **not** `BYPASSRLS`. Add a separate `novotron_admin`
> role for migrations only. Document in the migration header how `SET LOCAL
> app.current_org` must be set per transaction.
**Acceptance:**
- [ ] As `novotron_app` with `app.current_org` = Org A, `SELECT * FROM bills`
      returns **zero** rows belonging to Org B (seed both orgs in the test).
- [ ] Insert with a mismatched `org_id` is rejected by `WITH CHECK`.

### Step 1.6 — Stock & recipe schema (analog-hole defense, schema only)
**Codex prompt:**
> Create `ingredients(id, org_id, name, unit)`, `menu_items(id, org_id, outlet_id
> null, name, price_minor, category, hsn_sac_code, active bool)`, `recipes(id,
> org_id, menu_item_id, ingredient_id, qty_per_unit)`, and `stock_events(event
> mirror: id, org_id, outlet_id, ingredient_id, type
> [PURCHASE_IN|RECIPE_CONSUMED|WASTAGE|MANUAL_ADJUST|STOCKTAKE], qty numeric,
> ref null, server_seq bigserial, created_at)`. RLS on all. Logic comes later;
> this is schema only.
**Acceptance:**
- [ ] Migrations apply/revert; RLS isolation test extended to these tables.

### Step 1.7 — Alerts, reviews, tasks, baselines schema
**Codex prompt:**
> Create `baselines(id, org_id, outlet_id, staff_id null, metric, shift_type null,
> window text, mean numeric, stddev numeric, sample_size int, computed_at)`,
> `alerts(id, org_id, outlet_id, rule_key, severity, staff_id null,
> shift_session_id null, summary_text null, evidence jsonb, status
> [NEW|USEFUL|FALSE_ALARM|RESOLVED|NEEDS_FOLLOWUP] default NEW, created_at,
> reviewed_at null, reviewed_by null)`, `alert_evidence_events(alert_id,
> event_id)` link table, and `tasks(id, org_id, outlet_id, alert_id null,
> assignee_staff_id, title, detail, status [OPEN|DONE|CANCELLED], due_at null,
> created_at, completed_at null)`. RLS on all.
**Acceptance:**
- [ ] Migrations apply/revert; isolation test covers `alerts` and `tasks`.

**M1 Definition of Done:** full migration set applies and reverts; the RLS
isolation test (two orgs, zero cross-leak) passes; `make ci` green.

---

# M2 — Go Backend Skeleton

**Goal:** runnable api, worker, and migrate binaries with config, DB pool,
logging, and health — nothing domain-specific yet.

### Step 2.1 — Config & structured logging
**Codex prompt:**
> Implement `internal/config` loading from env (12-factor) with validation and
> typed struct. Implement `internal/httpx/log` using `log/slog` JSON handler with
> a request-ID middleware that injects/propagates `X-Request-ID`.
**Acceptance:**
- [ ] Unit test: missing required env → clear error; valid env → populated struct.

### Step 2.2 — DB pool + tenant context helper
**Codex prompt:**
> In `internal/db`, create a `pgxpool` constructor and a `WithTenant(ctx, tx,
> orgID)` helper that runs `SET LOCAL app.current_org` at transaction start. Add
> `Tx(ctx, fn)` that opens a tx, sets tenant context if present, commits/rolls
> back. Connect as role `novotron_app`.
**Acceptance:**
- [ ] Integration test: a query inside `Tx` with Org A sees only Org A rows
      (re-uses M1.5 fixtures).

### Step 2.3 — sqlc wiring
**Codex prompt:**
> Configure `sqlc.yaml` (pgx/v5, emit interfaces). Write the first trivial query
> (`SELECT 1`) and generate. Wire `make sqlc` and `sqlc-verify` (fails if
> generated code is stale).
**Acceptance:**
- [ ] `make sqlc` is a no-op on a clean tree; `sqlc-verify` passes.

### Step 2.4 — HTTP server + health/ready
**Codex prompt:**
> In `cmd/api`, build a `chi` server with middleware (request-ID, recoverer,
> slog access log, timeout). Endpoints: `GET /healthz` (process up),
> `GET /readyz` (pings DB + MinIO). Graceful shutdown on SIGTERM. Port from config.
**Acceptance:**
- [ ] `make run-api` then `curl http://127.0.0.1:8090/healthz` → 200;
      `/readyz` → 200 with services up, 503 with DB down.

### Step 2.5 — Worker skeleton
**Codex prompt:**
> In `cmd/worker`, build a loop that polls `jobs` with `FOR UPDATE SKIP LOCKED`,
> dispatches by `kind` to a registry (empty for now), handles retry with
> exponential backoff (`attempts`, `run_after`), and marks `DONE`/`DEAD`.
> Graceful shutdown. Add a `noop` job kind for testing.
**Acceptance:**
- [ ] Enqueue a `noop` job → worker marks it `DONE`. A handler that always errors
      → job retried then `DEAD` at `max_attempts`.

### Step 2.6 — migrate binary
**Codex prompt:**
> `cmd/migrate` wraps goose up/down/status using the admin role. `make migrate`
> uses it.
**Acceptance:**
- [ ] `cmd/migrate status` lists applied migrations.

**M2 DoD:** all three binaries build and run; health/worker integration tests green.

---

# M3 — Auth & Multi-Tenancy

**Goal:** real authn/authz, device trust lifecycle, staff PIN, and the RLS
context enforced end-to-end through HTTP.

### Step 3.1 — Password & PIN hashing, JWT
**Codex prompt:**
> In `internal/auth`, implement argon2id hashing for user passwords and staff
> PINs. Implement JWT (access ~15m, refresh ~30d) carrying `user_id, org_id,
> role`. `org_id` is always taken from the token, never request input.
**Acceptance:**
- [ ] Unit tests: hash/verify round-trip; tampered JWT rejected; expired rejected.

### Step 3.2 — Auth middleware → tenant context
**Codex prompt:**
> Add middleware that validates the bearer token, loads org/role into context,
> and ensures every DB tx for the request runs with `app.current_org` = token's
> org. Add role-gate helpers (`RequireOwner`, `RequireManager`).
**Acceptance:**
- [ ] Integration test: request with Org A token cannot read Org B data even via
      a deliberately org-id-spoofed request body.

### Step 3.3 — Owner/user auth endpoints
**Codex prompt:**
> Endpoints: `POST /v1/auth/login`, `POST /v1/auth/refresh`,
> `POST /v1/auth/logout`. Rate-limit login (token bucket in Postgres). Lockout
> after N failures.
**Acceptance:**
- [ ] E2E test: login → access protected route → refresh → logout invalidates.

### Step 3.4 — Device pairing & token issuance
**Codex prompt:**
> Owner endpoint `POST /v1/devices/pair-code` generates a one-time 6-digit code
> (10-min TTL, single use) bound to an outlet. Device endpoint
> `POST /v1/devices/pair` accepts the code + device public key, creates the
> `devices` row, and returns a long-lived signed device token (carries
> `device_id, org_id, outlet_id, token_version`).
**Acceptance:**
- [ ] E2E: pair with valid code succeeds; reused/expired code rejected.

### Step 3.5 — Device revocation & token versioning
**Codex prompt:**
> Owner endpoint `POST /v1/devices/{id}/revoke` sets `status=REVOKED` and
> bumps `token_version`. Device-auth middleware rejects tokens whose
> `token_version` < current or status `REVOKED`, returning a `WIPE_LOCAL` signal.
**Acceptance:**
- [ ] E2E: a revoked device's previously valid token is rejected with `WIPE_LOCAL`.

### Step 3.6 — Staff PIN session (who is acting)
**Codex prompt:**
> Endpoint `POST /v1/staff/clock-in` on a paired device: staff selects identity +
> PIN → returns a short staff-session token used to stamp `staff_id` on events.
> Device token authenticates the hardware; staff token identifies the actor.
**Acceptance:**
- [ ] E2E: wrong PIN rejected; correct PIN yields a staff session; events later
      carry both `device_id` and `staff_id`.

**M3 DoD:** isolation tests green; full pairing→clock-in→revoke lifecycle tested.

---

# M4 — Sync & Event Ingest (the hard core)

**Goal:** the offline→online contract: idempotent, append-only, server-ordered,
outbox-publishing ingestion. Conflicts become evidence, not merge errors.

### Step 4.1 — Event envelope & schema versioning
**Codex prompt:**
> In `internal/sync`, define the event envelope (`event_id, device_id, local_seq,
> client_ts, type, schema_version, payload`) and a per-type, per-version decoder
> registry. Payloads are additive-only. Provide `DecodeEvent` that accepts the
> last 3 schema versions and rejects older with `FORCE_UPGRADE`.
**Acceptance:**
- [ ] Unit: a v(N-2) payload decodes; v(N-3) returns `FORCE_UPGRADE`.

### Step 4.2 — Ingest transaction
**Codex prompt:**
> Endpoint `POST /v1/sync/push` (device-auth) accepts a batch of events in
> `local_seq` order. In **one tx per event** (or batched tx): dedup on
> `(device_id, local_seq)` (idempotent no-op on repeat), assign `server_seq`,
> insert into `events`, and write a matching `outbox` row (topic by event type).
> Return acks `{event_id, server_seq}` and the device's last acked `local_seq`.
**Acceptance:**
- [ ] Replaying the same batch twice produces identical acks and no duplicate rows.
- [ ] Events get strictly increasing `server_seq` in submission order.

### Step 4.3 — Pull / catch-up
**Codex prompt:**
> Endpoint `GET /v1/sync/pull?since=<server_seq>` returns events for the device's
> outlet after a cursor (for multi-device convergence and re-install recovery),
> respecting RLS. Include a `FORCE_UPGRADE` flag when the device protocol is too
> old.
**Acceptance:**
- [ ] Device B sees Device A's events after pull; cursor advances correctly.

### Step 4.4 — Bill state projection (fold events → state)
**Codex prompt:**
> Implement a projector that folds events for a `bill_id` into current `bills`/
> `bill_lines`/`payments` rows (append-only events are the source of truth; these
> tables are a materialized projection). The projector runs as an outbox/worker
> consumer. Never mutates events.
**Acceptance:**
- [ ] Given an ordered event stream (open→add→add→pay), the projection matches
      expected totals; replaying events rebuilds identical state.

### Step 4.5 — Conflict-as-evidence: post-payment edit
**Codex prompt:**
> When an event mutates a bill already in `PAID` state (e.g. `LINE_ADDED` after
> `PAYMENT_TAKEN`), the projector must: apply it, set `edited_after_payment=true`,
> record `value_before`/`value_after`, and emit a `post_payment_edit` signal to
> `outbox` for the rules engine. No event is ever rejected for this reason.
**Acceptance:**
- [ ] Test: post-payment `LINE_ADDED` → bill flagged, signal emitted, totals
      correct, original payment event still present and unaltered.

**M4 DoD:** ingest is idempotent and ordered; projection is replay-deterministic;
post-payment edits surface as signals; `make ci` green.

---

# M5 — Billing Domain

**Goal:** the event types and command handlers that produce billing events, with
correct GST tax computation. Commands emit events; events drive projection (M4).

### Step 5.1 — Money & GST tax engine
**Codex prompt:**
> In `internal/billing/tax`, implement integer-minor money math and GST split:
> given line taxable value, HSN rate, and intra/inter-state flag (from outlet
> `place_of_supply` vs buyer), compute CGST/SGST or IGST. Round per GST rules.
> Pure, fully unit-tested.
**Acceptance:**
- [ ] Table tests cover intra-state (CGST+SGST) and inter-state (IGST), multiple
      rates, and rounding edge cases.

### Step 5.2 — Billing event types & commands
**Codex prompt:**
> Define event types `BILL_OPENED, LINE_ADDED, LINE_VOIDED, DISCOUNT_APPLIED,
> PAYMENT_TAKEN, BILL_CANCELLED, BILL_REVERSED`. Implement command handlers that
> validate and **emit events** (they do not write bills directly — M4 projects):
> open, addLine, voidLine, applyDiscount, takePayment, cancel, reverse.
> Port discount role-permission rules from `reference/legacy-node/.../billing.js`.
**Acceptance:**
- [ ] A waiter discount over role `maxPercent` is rejected with `DiscountNotPermitted`.
- [ ] Full sequence emits events that project to a bill matching expected totals
      incl. GST.

### Step 5.3 — Reversal (never delete money)
**Codex prompt:**
> Implement `BILL_REVERSED` / refund as a new compensating event referencing the
> original. The projection nets it out; the original event remains. Provide a
> `reverse` command (manager-gated).
**Acceptance:**
- [ ] Reversing a paid bill leaves both events present; projection shows net 0;
      audit (M8) records the link.

### Step 5.4 — Bill query API
**Codex prompt:**
> Read endpoints: `GET /v1/bills?…filters`, `GET /v1/bills/{id}` (with lines,
> payments, event timeline). RLS-scoped.
**Acceptance:**
- [ ] E2E: created bill is retrievable with full event timeline; cross-org access 404s.

**M5 DoD:** GST math verified; commands→events→projection loop green; reversals correct.

---

# M6 — Catalog & Staff Setup

### Step 6.1 — Menu & category CRUD
**Codex prompt:**
> Owner endpoints to CRUD `menu_items` (name, price, category, HSN, active) and
> ingredients. Price changes are audited (M8). Seed a demo menu mirroring
> `reference/legacy-node` items.
**Acceptance:**
- [ ] CRUD E2E; price change emits an audit event.

### Step 6.2 — Recipes (bill of materials)
**Codex prompt:**
> Endpoints to set per-item recipes (`menu_item_id → ingredients[] qty`). Used by
> M10 variance. Allow items without recipes (partial setup must still deliver value).
**Acceptance:**
- [ ] Recipe set/get E2E; items without recipes are valid.

### Step 6.3 — Staff lifecycle with stable IDs
**Codex prompt:**
> Endpoints to create/deactivate/reactivate staff and transfer between outlets,
> maintaining `staff_outlet_history`. `staff_id` (UUID) is permanent; nothing keys
> off display name. Rehire reactivates the same id.
**Acceptance:**
- [ ] Transfer updates history with from/to; reactivation preserves the id so
      baselines (M9) survive.

**M6 DoD:** catalog + recipes + staff lifecycle complete; audits on changes.

---

# M7 — Shifts & Cash Reconciliation

### Step 7.1 — Shift sessions
**Codex prompt:**
> Events `SHIFT_OPENED`/`SHIFT_CLOSED`; commands open/close a `shift_sessions`
> row (staff, opened_at, closed_at). Bills reference `shift_session_id`.
**Acceptance:**
- [ ] Open→bills→close E2E; bills correctly attributed to the session.

### Step 7.2 — Cash drawer reconciliation
**Codex prompt:**
> On close, staff enters counted cash; compute expected = Σ cash payments in the
> session; store variance. Emit `cash_variance` signal to outbox when |variance|
> exceeds threshold.
**Acceptance:**
- [ ] A seeded cash shortfall produces a `cash_variance` signal with correct delta.

**M7 DoD:** shift lifecycle + cash variance signal verified.

---

# M8 — Audit & Reversal Model

### Step 8.1 — Append-only audit events
**Codex prompt:**
> In `internal/audit`, ensure every money- or config-changing command also writes
> an immutable `audit_events` record (actor, action, target, before/after,
> request_id, ts). Provide an `audit.Record` helper used by all domains. No deletes.
**Acceptance:**
- [ ] Attempting an UPDATE/DELETE on `audit_events` is blocked (trigger/permission).
- [ ] A discount, cancel, price change, and reversal each leave an audit trail.

### Step 8.2 — Evidence linking
**Codex prompt:**
> Provide helpers to attach source `event_id`s to alerts (`alert_evidence_events`)
> so every alert is traceable to raw, immutable events by `server_seq`.
**Acceptance:**
- [ ] An alert created in tests links to the exact events that triggered it.

**M8 DoD:** audit immutability enforced; evidence linkage available to M9/M12.

---

# M9 — Rules Engine (Leakage Detection)

**Goal:** port the proven detector logic to Go as **five named, hardcoded rules**
with explicit baselines, absolute floors, cold-start guards, and precision
tracking. Reference: `reference/legacy-node/.../detectors.js`.

### Step 9.1 — Baseline computation job
**Codex prompt:**
> Implement a scheduled worker job that computes per-staff, per-shift-type rolling
> 30-day `mean`/`stddev`/`sample_size` for: cancellation count, discount rate,
> void rate, cash share — writing to `baselines`. Compare like-with-like (same
> role/shift type/outlet).
**Acceptance:**
- [ ] Seeded history yields expected baseline stats; sample_size respected.

### Step 9.2 — Rule framework + the five rules
**Codex prompt:**
> Define a `Rule` interface `Evaluate(ctx, window) []Finding` where `Finding`
> carries `rule_key, staff_id, counts, baseline, evidence_event_ids, severity`.
> Implement exactly five rules:
> 1. `post_payment_edit` (absolute; any occurrence).
> 2. `cancellation_spike` (per-staff/shift; `> mean+2σ` AND `≥3` absolute).
> 3. `discount_exception` (per-staff vs policy + peer median).
> 4. `void_after_served` (per-staff; void after item fired).
> 5. `cash_skew` (per-staff/shift; cash% ≫ peer median).
> Each must apply the **absolute floor** and a **cold-start guard** (no
> statistical firing below min sample_size).
**Acceptance:**
- [ ] Port-parity tests: feed the legacy seed scenarios; the Go rules flag the
      same staff/shifts the legacy detectors did.
- [ ] Cold-start: a brand-new staff with 1 shift is never statistically flagged
      (only absolute rules can fire).

### Step 9.3 — Alert generation from signals
**Codex prompt:**
> A worker consumes outbox signals (`post_payment_edit`, `cash_variance`, etc.)
> and the rule outputs, deduplicates, and creates `alerts` with linked evidence
> and a templated `summary_text` (AI enrichment added in M11).
**Acceptance:**
- [ ] Signals → exactly one alert per logical incident (no duplicates), with
      evidence links.

### Step 9.4 — Precision tracking & auto-suppression
**Codex prompt:**
> Track per-rule precision (`USEFUL / total reviewed`). A nightly job flags rules
> below ~50% precision (configurable) as `low_precision` and reduces their
> severity/visibility, logging the decision. Never auto-delete data.
**Acceptance:**
- [ ] Seeded review history below threshold marks the rule low-precision.

**M9 DoD:** five rules port-parity-tested; baselines + precision loop working.

---

# M10 — Inventory & Stock Variance (Analog-Hole Defense)

### Step 10.1 — Stock event ingestion
**Codex prompt:**
> Commands/events for `PURCHASE_IN`, `WASTAGE`, `MANUAL_ADJUST`, `STOCKTAKE`
> writing `stock_events`. `RECIPE_CONSUMED` is derived from paid bills × recipes.
**Acceptance:**
- [ ] Paid bills generate `RECIPE_CONSUMED` quantities matching recipe math.

### Step 10.2 — Nightly variance job
**Codex prompt:**
> Scheduled job: per ingredient/outlet, `expected = Σ recipe consumption`,
> `actual = opening + purchases − closing stocktake`; if `|variance| >
> threshold%`, create a `stock_gap` alert ("possible off-book sales") with
> evidence (the bills/purchases/stocktake involved).
**Acceptance:**
- [ ] A seeded shortfall (sold-but-not-billed) produces a `stock_gap` alert even
      with **zero** suspicious billing events — proving analog-hole coverage.

**M10 DoD:** stock variance detects off-book leakage with evidence.

---

# M11 — AI Summary Gateway (Narrate, Never Conclude)

### Step 11.1 — Provider interface + offline fake
**Codex prompt:**
> In `internal/ai`, define `Narrator` interface. Implement an Anthropic Claude
> provider (model from config, default Haiku) and a deterministic `FakeNarrator`
> for tests. Provider is selected by config; tests never call the network.
**Acceptance:**
- [ ] With `FakeNarrator`, narration is deterministic and offline.

### Step 11.2 — Constrained narration + validation
**Codex prompt:**
> Narration input is the structured `Finding` (numbers only). The prompt forbids
> verdicts/accusations; output must only restate provided numbers in plain
> language. Implement a **validator** that checks every number in the AI output
> exists in the source `Finding`; on mismatch or any banned word
> (theft/fraud/steal/guilty), discard AI text and use the deterministic template.
**Acceptance:**
- [ ] An injected hallucinated number/banned word triggers template fallback.
- [ ] Valid narration passes and is attached to the alert.

### Step 11.3 — Narration worker
**Codex prompt:**
> A worker enriches new alerts with validated `summary_text`. Failures degrade to
> template, never block the alert.
**Acceptance:**
- [ ] AI-down (provider returns error) still yields a usable templated alert.

**M11 DoD:** AI restates only; validator + fallback proven; offline tests green.

---

# M12 — Alerts & Owner Cockpit API

### Step 12.1 — Alert list & detail
**Codex prompt:**
> Owner endpoints: `GET /v1/alerts` (filter by outlet/date/rule/status, ranked by
> severity), `GET /v1/alerts/{id}` with `summary_text`, numbers, and the linked
> raw evidence events (click-through to source by `server_seq`).
**Acceptance:**
- [ ] E2E: alert detail returns evidence event ids resolvable to real events.

### Step 12.2 — Review feedback loop
**Codex prompt:**
> `POST /v1/alerts/{id}/review` with `useful|false_alarm|resolved|needs_followup`
> (+ optional note). Updates status, stamps reviewer, feeds M9.4 precision. If
> `needs_followup`, allow creating a task (M13).
**Acceptance:**
- [ ] Review updates status and is reflected in precision metrics.

### Step 12.3 — Daily digest
**Codex prompt:**
> `GET /v1/digest?date=` builds the owner digest (net sales, payment mix,
> discounts/cancellations, ranked alerts) — port `reference/legacy-node/.../
> digest.js` structure. Also a scheduled job that snapshots the daily digest for
> delivery (M14).
**Acceptance:**
- [ ] Digest matches legacy field structure on equivalent seed data.

**M12 DoD:** cockpit API complete: alerts, evidence, review, digest.

---

# M13 — Manager Tasks

### Step 13.1 — Task lifecycle
**Codex prompt:**
> Endpoints: create task (from alert or standalone), `GET /v1/tasks` (manager-
> scoped to outlet), complete/cancel, optional attachment via MinIO presigned URL.
> Tasks link back to the originating alert.
**Acceptance:**
- [ ] E2E: alert→task→complete; manager sees only their outlet's tasks (RLS+scope).

**M13 DoD:** follow-up loop closes from alert to resolved task.

---

# M14 — Notifications (Tiered by Cost)

### Step 14.1 — Channel interface + ntfy (free default)
**Codex prompt:**
> `internal/notifications` with a `Channel` interface. Implement self-hosted
> **ntfy** push (default for all alerts) and SMTP email (digest) using MailHog in
> dev. Delivery is a worker job with retry; record delivery status.
**Acceptance:**
- [ ] Alert → ntfy message sent (captured in test ntfy/mock); digest → email in
      MailHog.

### Step 14.2 — WhatsApp (paid, opt-in, critical only)
**Codex prompt:**
> Add a WhatsApp Business API channel behind a feature flag + per-org opt-in,
> used only for `severity=critical` alerts. Cost guardrail: rate/volume cap per
> org. Stub the provider in tests.
**Acceptance:**
- [ ] Non-critical alerts never route to WhatsApp; critical + opt-in does (mocked).

**M14 DoD:** free-first delivery; paid channel gated and capped.

---

# M15 — Worker Platform Hardening

### Step 15.1 — Scheduler
**Codex prompt:**
> Add an in-worker cron (e.g. `robfig/cron`) that enqueues scheduled jobs:
> baseline recompute (M9.1), nightly variance (M10.2), precision review (M9.4),
> daily digest (M12.3), partition pre-creation (M1.2), backup trigger (M24).
> Scheduling is idempotent (no duplicate runs across worker restarts).
**Acceptance:**
- [ ] A scheduled job fires once per window even with two worker instances.

### Step 15.2 — Outbox publisher reliability
**Codex prompt:**
> Ensure the outbox→consumer path is at-least-once with idempotent consumers and
> a poison-message path to `DEAD` with alerting. Document why no NATS/Redis is
> needed yet (link ADR; add a "promote to NATS when X" trigger note).
**Acceptance:**
- [ ] Kill the worker mid-batch → on restart, no event is lost or double-applied
      (consumers idempotent).

**M15 DoD:** scheduled + outbox processing reliable and idempotent.

---

# M16 — Purchasing & Vendor Price

### Step 16.1 — Purchases & vendor prices
**Codex prompt:**
> Endpoints/events for purchase entry (vendor, ingredient, qty, price, invoice
> photo to MinIO). Track per-vendor price history.
**Acceptance:**
- [ ] Purchase recorded with image; price history accrues.

### Step 16.2 — Price-drift alert
**Codex prompt:**
> Rule: vendor price increase beyond threshold vs rolling average → alert with
> evidence (the purchase events). Reuse M9 alert pipeline.
**Acceptance:**
- [ ] Seeded price spike produces a price-drift alert.

**M16 DoD:** purchasing captured; vendor price-drift detection live.

---

# M17 — Flutter Foundation (Offline-First)

### Step 17.1 — App scaffold & architecture
**Codex prompt:**
> Create a Flutter app in `mobile/` (Riverpod for state, go_router, Dio for HTTP).
> Set up flavors for `dev`/`prod` pointing at API base URLs. Add CI step to
> `flutter analyze` + `flutter test`.
**Acceptance:**
- [ ] `flutter analyze` clean; app boots to a placeholder home on simulator.

### Step 17.2 — Local store (Drift/SQLite) + outbox
**Codex prompt:**
> Define Drift tables mirroring the device's needs: local bills/lines/payments,
> shift sessions, and an **outbox** table of pending events with a monotonic
> `local_seq` per device. All POS writes go to local store first.
**Acceptance:**
- [ ] Widget/integration test: a bill is created fully offline (airplane mode) and
      persists across app restart.

### Step 17.3 — Sync engine (retry-forever, idempotent)
**Codex prompt:**
> Implement a background sync service: send outbox events in `local_seq` order to
> `/v1/sync/push`, ack by `event_id`, retry with backoff forever, handle
> `FORCE_UPGRADE` (block sync, show update prompt) and `WIPE_LOCAL` (clear local
> data on revocation). Pull catch-up from `/v1/sync/pull`. Device generates a
> keypair on first run and pairs via code (M3.4).
**Acceptance:**
- [ ] Integration test against a running API: offline bills sync when network
      returns; replays are idempotent (no dupes server-side).

**M17 DoD:** offline create + reliable sync + pairing/revocation handling proven.

---

# M18 — Flutter Staff POS

### Step 18.1 — Pairing & clock-in screens
**Codex prompt:**
> Build device pairing screen (enter code) and staff clock-in (pick staff + PIN)
> using M3 endpoints. Persist device token securely (flutter_secure_storage).
**Acceptance:**
- [ ] E2E on device/sim: pair → clock-in → ready to bill.

### Step 18.2 — Billing screen (offline)
**Codex prompt:**
> Touch-first billing: category-filtered item grid, cart with qty +/−, live
> totals incl. GST, discount entry with reason (inline role-permission error from
> local rules mirroring server), payment buttons (Cash/UPI/Card/Split), cancel
> with reason, new bill. All actions write events to the local outbox.
**Acceptance:**
- [ ] E2E: ring up 3 bills offline, apply an allowed discount, get blocked on an
      over-limit waiter discount, cancel one — all persisted and later synced.

### Step 18.3 — Post-payment edit & reversal UX
**Codex prompt:**
> Allow editing/reversing a paid bill (manager PIN gate); locally produce the
> correct compensating events so the server flags it as evidence (M4.5/M5.3).
**Acceptance:**
- [ ] E2E: post-payment edit on device → after sync, server alert fires.

**M18 DoD:** complete offline POS producing correct event stream.

---

# M19 — Flutter Owner Cockpit

### Step 19.1 — Digest & alert feed
**Codex prompt:**
> Owner home: daily digest (sales, mix, discounts/cancellations) + ranked alert
> cards with `summary_text`. Pull-to-refresh; outlet switcher.
**Acceptance:**
- [ ] E2E against seeded API: digest + alerts render; outlet switch re-scopes data.

### Step 19.2 — Evidence drill-down & review
**Codex prompt:**
> Alert detail shows numbers + linked raw events (bill timeline). Review buttons
> (`useful/false_alarm/resolved/needs_followup`) call M12.2; "needs follow-up"
> creates a task.
**Acceptance:**
- [ ] E2E: review an alert; status updates; follow-up creates a manager task.

**M19 DoD:** owner can inspect evidence and act, end-to-end.

---

# M20 — Flutter Manager App (View)

### Step 20.1 — Task list
**Codex prompt:**
> Manager view (same app, role-gated): outlet-scoped task list, complete/cancel,
> attach photo (MinIO presigned). Links back to source alert.
**Acceptance:**
- [ ] E2E: manager completes a task; owner sees it resolved.

**M20 DoD:** manager follow-up loop usable on device.

---

# M21 — GST E-Invoicing

### Step 21.1 — GSP integration (async IRN)
**Codex prompt:**
> Integrate a GST Suvidha Provider (config-driven; stub provider for tests). On
> paid bills above the configured turnover threshold, enqueue a worker job to
> obtain IRN + signed QR; store on the bill; set `irn_status`. Retry on failure;
> bill remains valid/printable meanwhile.
**Acceptance:**
- [ ] Stub GSP: a qualifying bill gets `irn_status=GENERATED` with IRN/QR; a
      failing call retries then `FAILED` without blocking the sale.

### Step 21.2 — GST reports
**Codex prompt:**
> Generate GSTR-1 / GSTR-3B summary exports (CSV/JSON to MinIO) for an outlet and
> month.
**Acceptance:**
- [ ] Export totals reconcile with the period's bills.

**M21 DoD:** compliant invoices with async IRN; period GST exports.

---

# M22 — SaaS Subscription Billing

### Step 22.1 — Platform billing (separate from tenant data)
**Codex prompt:**
> Create `platform_subscriptions` (NOT under tenant RLS; platform-scoped):
> per-outlet plan, status, current period. Integrate **Razorpay Subscriptions**
> (UPI autopay; stub in tests). Webhook handling for payment success/failure.
**Acceptance:**
- [ ] Stub webhook drives a subscription active→past_due→active transition.

### Step 22.2 — Dunning & graceful degradation
**Codex prompt:**
> On non-payment: grace period, then lock the **owner cockpit** to read-only —
> **never** block the POS counter (billing must keep working). Restore on payment.
**Acceptance:**
- [ ] Past-due org: POS sync still works; cockpit goes read-only; paying restores.

**M22 DoD:** subscriptions + dunning that never harms the counter.

---

# M23 — Observability

### Step 23.1 — Logs & dashboards
**Codex prompt:**
> Add Loki + Grafana to a `deploy/docker-compose.observability.yml`. Ship app
> JSON logs to Loki; provision a starter Grafana dashboard (request rate, errors,
> job queue depth, sync lag). Add GlitchTip for error capture.
**Acceptance:**
- [ ] Logs appear in Loki; dashboard renders; an induced error reaches GlitchTip.

### Step 23.2 — Sync-health monitor (also a leakage signal)
**Codex prompt:**
> Job: if a device's `last_seen_at` exceeds threshold during outlet open hours,
> notify owner + ops ("Outlet X stopped syncing during dinner") and raise a soft
> leakage flag. Add Uptime Kuma config for external uptime checks.
**Acceptance:**
- [ ] A device gone silent in open hours triggers the notification + soft flag.

**M23 DoD:** logs/metrics/uptime in place; sync silence surfaced.

---

# M24 — Backups & Disaster Recovery (BLOCKS LAUNCH)

### Step 24.1 — Automated backups
**Codex prompt:**
> Add pgBackRest (or wal-g) container: nightly full + continuous WAL archiving to
> **MinIO** and an **off-server** target (Backblaze B2 / Cloudflare R2; config-
> driven). MinIO bucket replication for object data. Alert if no successful
> backup in 24h.
**Acceptance:**
- [ ] A backup completes to both targets; the 24h-staleness alert fires when
      backups are paused.

### Step 24.2 — Tested restore (the part people skip)
**Codex prompt:**
> Add `make restore-test`: spin a throwaway Postgres, restore the latest backup,
> run a data-integrity check (row counts + a known bill reconciles). Schedule it
> weekly in the worker; record result.
**Acceptance:**
- [ ] `make restore-test` restores and passes integrity checks automatically.

**M24 DoD:** off-server backups + automated, passing restore test. Until this is
green, the system is **not** allowed to onboard a real customer (M27 gate).

---

# M25 — Security & DPDP Compliance

### Step 25.1 — Secrets & encryption
**Codex prompt:**
> Move all secrets to env/Docker secrets (no secrets in images or git). Document
> enabling encrypted data volumes (LUKS/provider) in `deploy/`. Add a secret-scan
> CI step (gitleaks).
**Acceptance:**
- [ ] gitleaks finds no secrets; `.env` git-ignored; `.env.example` complete.

### Step 25.2 — DPDP controls
**Codex prompt:**
> Implement: staff consent capture (`consent_given_at`), configurable PII
> retention with a job that anonymizes staff PII in cold partitions (keeping
> financial records intact), and an admin export/erase-PII endpoint. Reaffirm the
> AI never-accuse rule as a documented control.
**Acceptance:**
- [ ] Erase-PII anonymizes a staff member's personal fields while preserving the
      immutable financial events; retention job anonymizes aged cold data.

### Step 25.3 — Security review pass
**Codex prompt:**
> Run a self-review: authz on every endpoint (no missing role gate), RLS on every
> tenant table, rate limits on auth and sync, input validation, and dependency
> audit (`govulncheck`). Fix findings.
**Acceptance:**
- [ ] `govulncheck` clean; an automated test asserts every `/v1` route has an
      auth + role check (table-driven).

**M25 DoD:** secrets clean, DPDP controls working, security review green.

---

# M26 — Production Deployment

### Step 26.1 — Production compose + Caddy
**Codex prompt:**
> Create `deploy/docker-compose.prod.yml` overlaying: api, worker, postgres,
> minio, caddy (auto-HTTPS via domain in env), loki/grafana, backup, uptime-kuma.
> Caddy reverse-proxies api and serves TLS. Health-gated startup ordering.
**Acceptance:**
- [ ] On a clean VM (or local prod-sim), `docker compose -f …prod.yml up`
      yields HTTPS `/readyz` 200 through Caddy.

### Step 26.2 — One-command deploy & migrations on release
**Codex prompt:**
> Add `make deploy` (build images, push if registry configured, run migrations,
> rolling restart) and a release GitHub Action. Document Oracle Always-Free and
> Hetzner setup in `deploy/README.md` (firewall, domain, env).
**Acceptance:**
- [ ] `make deploy` against a target runs migrations and brings services healthy
      idempotently (safe to re-run).

### Step 26.3 — Seed & demo bootstrap
**Codex prompt:**
> `make seed-demo` creates a demo org/outlet/menu/staff and a day of realistic
> bills that light up alerts — for sales demos and smoke tests.
**Acceptance:**
- [ ] After seed, the cockpit shows a digest with alerts on a fresh deploy.

**M26 DoD:** reproducible one-command production deploy with TLS.

---

# M27 — End-to-End Acceptance & Pilot Readiness

### Step 27.1 — Full-loop E2E test
**Codex prompt:**
> Author an automated end-to-end test (script or test suite) that, against a
> running stack: pairs a device → clocks in staff → bills offline → syncs →
> triggers post-payment edit + cancellation spike + stock gap → confirms alerts
> with evidence → owner reviews → manager task created and completed → digest +
> notification delivered. Must run in CI against ephemeral services.
**Acceptance:**
- [ ] The full-loop test passes unattended in CI.

### Step 27.2 — Launch gate checklist
**Codex prompt:**
> Produce `docs/LAUNCH_CHECKLIST.md` verifying: M24 restore test green, RLS
> isolation tests green, AI validator/fallback green, backups off-server,
> secrets clean (gitleaks), GST IRN path working (stub), subscription dunning
> never blocks POS, observability + sync-health live. Cross-reference the pilot
> scorecard in `NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md`.
**Acceptance:**
- [ ] Every checklist item maps to a passing automated test or a documented
      runbook; no item is unverified.

**M27 DoD — PRODUCTION READY:** full-loop E2E green in CI; launch checklist fully
satisfied; `make deploy` reproducible; backups restore-tested. Ship.

---

## Appendix A — How Codex should run this autonomously

- Process strictly top-to-bottom. Treat each step's **Acceptance** as the gate;
  do not advance on red.
- Prefer extending the deterministic test suite over manual verification — the
  whole manual is designed so "done" is machine-checkable.
- If a step is genuinely blocked by a missing real-world credential (e.g. live
  GSP/Razorpay/WhatsApp keys), implement against the **stub/fake**, keep the
  interface, mark the step done via stub tests, and note the credential in
  `docs/EXTERNAL_CREDENTIALS.md` for later. Never block the build on a secret.
- Keep `PROGRESS.md` current; it is the resume point if interrupted.
- Never weaken a Global rule to make a test pass. If a rule and a step conflict,
  the Global rule wins and you write an ADR.

## Appendix B — Dependency order (why this sequence)
M0→M1 first because schema is the most expensive thing to retrofit. M2–M4 build
the spine (server, auth/RLS, sync) every domain depends on. M5–M8 are the money
domains. M9–M11 are the product's intelligence. M12–M14 expose and deliver it.
M15–M16 harden workers and add purchasing. M17–M20 are the apps (server-first so
they integrate against real endpoints). M21–M22 add compliance and revenue.
M23–M26 make it operable and deployable. M27 proves the whole loop. Backups
(M24) and isolation (M1.5/M3.2) are launch-blocking by design.
```
