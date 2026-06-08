# Novotron AI — Pilot Go/No-Go Decision

_Decision date: 2026-06-08 · HEAD: M27.7 line · Branch: `main`_

This memo closes out the launch-readiness work order (`CODEX_NEXT_TODO.md`,
Task 5). It answers three questions — is the gate green, does the mobile app
build, and what is the recommended next move — and is the artifact the owner
signs off against before onboarding the first pilot outlet.

References: [`docs/LAUNCH_CHECKLIST.md`](./LAUNCH_CHECKLIST.md),
[`NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md`](../NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md),
[`NOVOTRON_AI_EXPANSION_ROADMAP.md`](../NOVOTRON_AI_EXPANSION_ROADMAP.md).

---

## 1. Is the launch gate green?

**Yes.** `make ci` passes and all launch gates in `docs/LAUNCH_CHECKLIST.md`
have fresh passing evidence from this release candidate.

| Evidence | Result |
|---|---|
| `make ci` (gitleaks, govulncheck, fmt-check, lint, sqlc-verify, test, e2e, mobile-ci) | ✅ PASS |
| Full pilot loop (`make e2e`, `TestSeededDemoFullLoopE2E`) | ✅ PASS |
| Restore-tested DR (`db-restore-smoke`, `dr-backup`, `dr-restore-sandbox`) | ✅ PASS |
| Off-server backup drill (`offsite-drill`) | ✅ PASS |
| Migration down/up (`db_migrate_down_up`) | ✅ PASS |
| Production compose local (`docker-prod-local`) | ✅ PASS |
| Worker listener smoke (`worker-listener-smoke`) | ✅ PASS |
| API contract (`api-swagger-diff`, `api-schemas-validate`, `api-breaking`, `lint-openapi`) | ✅ PASS |
| Encrypted e2e (`e2e-encrypted-local`) | ✅ PASS |
| Integration + smoke | ✅ PASS |

A real defect was found and fixed en route: `scripts/ci/validate_launch_checklist.sh`
still expected obsolete `bootstrap-*` gate IDs while the checklist had moved to
M27 gate IDs. The validator and checklist are now consistent.

---

## 2. Does the mobile app build and run the core loop?

**Yes — builds and tests green.** `make mobile-ci` passes, which runs Flutter
analysis, the widget/dart tests, **and** a debug APK build.

```
00:07 +4: All tests passed!
```

One real fix was required: `mobile/test/device_pairing_screen_test.dart` — the
pairing screen now calls `listDevices()` after a successful pair, but the mock
client didn't implement it. Fixed.

**Caveat:** mobile is **Android + iOS only** (28 Dart files, one screen per
role). CI proves it compiles and its tests pass; it has not yet been driven on a
physical device against a live backend by a human operator. That is part of
pilot setup, not a code gate.

---

## 3. Live-loop proof (this release candidate)

- Read loop: owner login → `/v1/alerts` → `/v1/digest` returns real tenant data.
- Write loop: device pair → staff clock-in → `/v1/sync/push` 3-event batch →
  bill `WP-142900` projected in **0.135s** → visible via `GET /v1/bills/{id}`
  with GST lines → counted in the digest. Push ACKs seq 1/2/3.

---

## 4. Recommendation

**Proceed with a mobile pilot as-is (Option A).** Do not build a desktop or web
surface before the pilot.

Rationale: the roadmap's first proof is **trust, not surface area**
(`NOVOTRON_AI_EXPANSION_ROADMAP.md`, Stage 1 "Prove Trust"). The smallest
complete operating loop — staff bill on mobile → events captured → leakage
alerts with evidence → owner review → manager task → digest — is built, gated,
and proven live. Adding a desktop or web client now spends weeks before learning
whether owners trust the alerts, which is the only thing the pilot is meant to
measure.

### Options considered

| Option | What it buys | Cost / risk | Verdict |
|---|---|---|---|
| **A. Pilot on mobile as-is** | Fastest path to the trust signal; validates alerts, digest, and POS loop with real owners | Mobile-only billing UX; needs on-device + live-backend dry run during setup | **Recommended** |
| B. Build desktop billing target first | Counter-style billing some outlets expect | New Flutter desktop targets (`windows/`/`macos/`/`linux/`), weeks of work, no trust signal yet | Defer |
| C. Build web owner dashboard first | Owner cockpit on a browser | New web surface + auth/session work, weeks, no trust signal yet | Defer |

### Conditions before go-live (pilot setup, not code gates)
1. Run the mobile app on a physical Android device against a staging backend and
   drive one real bill end-to-end (on-device dry run).
2. Complete the **Pre-Pilot Baseline** and **Setup Checklist** in
   `NOVOTRON_AI_PILOT_VALIDATION_SCORECARD.md` for each outlet.
3. Stand up production via `make prod-up` / `make deploy`, point Uptime Kuma
   monitors at it, and confirm an off-server backup object exists.

---

## 5. Open gaps (state plainly; do not silently build)

- **No desktop billing app** — Flutter is Android/iOS only.
- **No web dashboard** — owner cockpit is mobile-only.

These are deliberate scope choices. **Do not start desktop or web work without
explicit owner sign-off.** Revisit after the pilot produces a trust signal.
