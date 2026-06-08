# Session Handoff — Novotron AI

_Last updated: 2026-06-08_

This file is the resume point. For the active work order, read
**`CODEX_NEXT_TODO.md`** in the repo root (untracked by design). This handoff
records true current state.

---

## Where we are

Build phase is **complete** (84 milestones, M1 → M27.2). Launch-readiness work
(M27.3 → M27.7) is now also done. HEAD is on `main`.

Recent commits:
- `M27.3` pass launch gate
- `M27.4` Reconfirm live smoke
- `M27.5` Refresh launch gate evidence
- `M27.6` Verify mobile CI
- `M27.7` Refresh session handoff and drain dev queue (this commit)

### Verified working (live, not just unit tests)

| Step | Result |
|------|--------|
| Infra (Postgres, MinIO, MailHog, ntfy) via `make up` | ✅ healthy |
| DB migrations (`make migrate`) | ✅ at v29 |
| Demo seed (`make seed-demo`) | ✅ idempotent |
| API (`:8090`) `healthz`/`readyz`/`metrics` | ✅ 200 / ready / present |
| Worker | ✅ running with retry/backoff |
| **Read loop** | ✅ owner login → `/v1/alerts` → `/v1/digest` (real tenant data) |
| **Write loop (POS)** | ✅ device pair → staff clock-in → `/v1/sync/push` 3-event batch → bill projected <1s → `GET /v1/bills/{id}` with GST lines → counted in digest |
| **Launch gate** (`make ci`, all 11 gates) | ✅ green; evidence in `docs/LAUNCH_CHECKLIST.md` |
| **Mobile CI** (`make mobile-ci`) | ✅ analysis + tests + debug APK build pass |

### Key mechanic
Bills are created through **`/v1/sync` event envelopes**, NOT `POST /v1/bills`
(read-only list/get). Any event whose payload carries `bill_id` enqueues a
`billing.project_writepath` worker job. Device token → `Authorization: Bearer`;
staff session → `X-Staff-Session-Token`. Reference driver: `/tmp/drive_bill.sh`.

---

## Dev-queue cleanup (M27.7)

Active stale dev jobs were drained (set to DONE) before idle validation:
- `billing.project_writepath`: 62 pending → drained
- `notifications.deliver`: 10,390 pending → drained

Fresh-bill proof after drain succeeded: bill `WP-142900`
(`c9c26c94-ab54-40dc-b8bc-574c755e721a`), projection time **0.135s**, push ACKs
seq 1/2/3, jobs `291745` (project_writepath) + `291746/291747` (deliver) all DONE.

**Nuance:** the restore/demo seed enqueues a large block of *future-scheduled*
jobs with `run_after = 2035-06-15`. After worker start these show as "pending"
(~1,802 project_writepath, ~5,406 deliver) but are **not active** — they will not
run until 2035. Do not treat them as a backlog. New bills still project in ~0.1s.

The previously-noted ntfy `429` noise was a symptom of the now-drained
notification backlog hitting the local ntfy rate limit (config is correct,
points at `http://localhost:8092`).

---

## What is NOT done / open gaps
- **No desktop billing app** — Flutter targets Android + iOS only.
- **No web dashboard** — owner cockpit is mobile-only.
- These are intentional. Do **not** build them without explicit owner sign-off
  (see `docs/PILOT_GO_DECISION.md`).

---

## Next step (resume here)

Tasks 1–5 are DONE. Continue at **Phase 2 of `CODEX_NEXT_TODO.md`** (Tasks 6–9:
pilot setup & provisioning). Summary:

- The app runs end-to-end with **zero paid keys** — every external integration
  has a fake/stub/local fallback. Going "live" = **provisioning real
  credentials**, not missing code. The only AI key is `ANTHROPIC_API_KEY` for
  alert narration (alerts work without it, just template wording).
- **Minimum for a real pilot:** real `JWT_SECRET`, real DB password, a reachable
  server (domain+TLS or same Wi-Fi). Add Anthropic + SMTP/ntfy to polish. GST,
  Razorpay, WhatsApp stay stubbed until the pilot proves trust.
- Task 6 build `deploy/.env` (never commit it) → Task 7 `make prod-up` +
  monitoring → **Task 8 on-device dry run** (one real bill on a physical phone
  vs prod — the only untested path) → Task 9 onboard one pilot outlet.

The pilot go decision is in `docs/PILOT_GO_DECISION.md`: **proceed with a mobile
pilot as-is**; do NOT build desktop/web without owner sign-off.

---

## How to reboot the stack

```bash
cd "/Users/joshuav/Downloads/Novotron AI"
make up
set -a && . ./deploy/.env.example && set +a
make migrate
make seed-demo
make run-api      # serves :8090
make run-worker   # separate terminal
make down         # tear down infra
```

## Demo credentials (from seed)
- Owner: `owner@demo.novotron.ai` / `ChangeMe!Demo-Owner-2026`
- Staff PINs: manager `1357`, cashier `2468`, peer `8642`
- Org ID: `92000000-0000-4000-8000-000000000001`
- Outlet ID: `92000000-0000-4000-8000-000000000002`

## Quick smoke test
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
