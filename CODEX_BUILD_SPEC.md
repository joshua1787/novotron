# Codex Build Spec — Novotron AI Billing Software (Stage 1)

> **Audience: a coding agent (Codex).** Implement exactly what's below. Do not
> redesign the architecture. Match the data contracts precisely — the leakage
> engine that consumes this data already exists and must keep working.

## Goal

Build a minimal but real **restaurant billing screen (POS)** that produces
event-rich bill records. Those records feed an existing leakage-detection engine,
so the whole loop works: staff ring up bills → owner sees a leakage digest.

Constraints:
- **No framework, no build step.** Node.js ≥ 22, ES modules (`"type":"module"`).
- Server: built-in `node:http` only. No Express, no extra runtime deps except the
  optional `@anthropic-ai/sdk` (already lazy-loaded by `lib/narrator.js`).
- UI: vanilla HTML/CSS/JS served as static files.
- Storage: a local JSON file (`apps/api/data/store.json`). No database.
- Everything must run with `node` and pass `node --test`.

## Existing files — DO NOT REWRITE (treat as fixed contracts)

- `apps/api/data/seed-data.js` — defines the canonical bill shape (below).
- `apps/api/lib/store.js` — `loadData()`, `lookups()`. Extend, don't break.
- `apps/api/lib/detectors.js` — `runAllDetectors(data)` returns alerts.
- `apps/api/lib/narrator.js` — `narrateAll(alerts)`, `usingAI()`.
- `apps/api/lib/digest.js` — `buildDigest(data, alerts)`, `renderDigestText(d)`.

### Canonical bill shape (every bill you create MUST match this)

```js
{
  id: 'bill_1700000000000',      // unique string id
  bill_number: '1042',           // human-facing sequential number (string)
  outlet_id: 'outlet_1',
  staff_id: 'stf_ravi',
  shift_id: 'shf_evening',
  gross: 1100,                   // sum of line items before discount (INR int)
  discount: 300,                 // INR int, >= 0
  discount_reason: 'manual',     // string | null
  net: 800,                      // gross - discount
  payment_mode: 'upi',           // 'cash'|'upi'|'card'|'wallet'|'credit'|'split'| null
  status: 'paid',                // 'draft' | 'paid' | 'cancelled'
  paid_at: '2026-06-04T20:20:00+05:30', // ISO string | null
  cancel_reason: null,           // string | null
  edited_after_payment: false,   // boolean
  value_before: 1100,            // bill total snapshot (see rules)
  value_after: 1100,             // current total after any edit/cancel
  edited_at: null,               // ISO string | null  (set on post-payment edit)
  edit_reason: null,             // string | null
  created_at: '2026-06-04T20:10:00+05:30',
  items: [ { menu_item_id, name, qty, rate, line_total } ]
}
```

Rules for `value_before` / `value_after`:
- On create/pay (no edit): both equal the bill total (`gross`).
- On **cancel**: `value_before` = total at cancel time, `value_after` = 0.
- On **post-payment edit**: `value_before` = amount that was paid,
  `value_after` = new total, `edited_after_payment = true`, set `edited_at`.

These three fields are how the detectors find leakage — get them right.

## Files to create / change

### 1. `apps/api/data/menu.js`
Export sample seed for the demo outlet:
- `menuItems`: array of `{ id, name, price, category }` (~15 items, 3-4 categories
  like Starters, Mains, Breads, Drinks).
- `staff`: reuse the same ids as `seed-data.js`
  (`stf_ravi` waiter, `stf_priya` cashier, `stf_sana` waiter, `stf_amit` manager).
- `shifts`: `shf_morning`, `shf_evening` (same ids as seed-data).
- `discountPermissions`: `{ waiter: { maxPercent: 10 }, cashier: { maxPercent: 15 },
  manager: { maxPercent: 100 } }`.

### 2. `apps/api/lib/store.js` (extend)
Add a mutable JSON store alongside the existing read-only seed helpers:
- `readStore()` → returns the store object. On first call, if
  `apps/api/data/store.json` does not exist, initialize it from `seed-data.js` +
  `menu.js` (outlet, staff, shifts, menuItems, bills:[], shiftSessions:[],
  billCounter) and write it.
- `writeStore(store)` → persists to `apps/api/data/store.json` (pretty JSON).
- Keep `loadData()` returning `{ outlet, staff, shifts, bills }` from the store so
  the detectors run on the live billed data.
- Keep existing `indexBy` / `lookups`.

### 3. `apps/api/lib/billing.js` (pure logic, throws on invalid input)
All functions read/mutate via `store.js`, return the updated bill, and stamp
`staff_id`, `shift_id`, timestamps, reasons, and before/after values.

- `openShift(staffId, shiftId)` → creates a shiftSession `{ id, shift_id, staff_id,
  opened_at, closed_at:null, cash_handover:null }`.
- `closeShift(shiftSessionId, cashHandover)` → sets `closed_at`, `cash_handover`.
- `createBill(staffId, shiftId)` → new bill, `status:'draft'`, `items:[]`,
  `gross:0`, `discount:0`, `net:0`, assigns next `bill_number` from `billCounter`.
- `addLineItem(billId, menuItemId, qty)` → push/merge line, recompute `gross`,
  `net`, and `value_before/after`. Only allowed on `draft`.
- `applyDiscount(billId, amount, reason, staffRole)` → **role check** against
  `discountPermissions`: if `amount/gross*100 > maxPercent` for that role, throw
  an error `DiscountNotPermitted` (UI surfaces it). Else set `discount`,
  `discount_reason`, recompute `net`. Only on `draft`.
- `markPayment(billId, paymentMode)` → `status:'paid'`, set `paid_at`,
  `value_before = value_after = net`. Only on `draft`.
- `cancelBill(billId, reason)` → `status:'cancelled'`, set `cancel_reason`,
  `value_before` = total at cancel, `value_after = 0`. Allowed on draft or paid.
- `editPaidBill(billId, newItems, reason)` → only on `paid`: recompute total,
  set `edited_after_payment:true`, `value_before` = previous paid amount,
  `value_after` = new total, `edited_at`, `edit_reason`.

### 4. `apps/api/server.js` (create) — `node:http`, no Express
- Serve static files from `apps/api/public/` (`/` → `index.html`). Set correct
  Content-Type for `.html/.css/.js`.
- Parse JSON request bodies. Return JSON, proper status codes, basic error body
  `{ error: message }`.
- Billing API:
  - `GET  /api/menu` → `{ menuItems, staff, shifts, discountPermissions }`
  - `POST /api/shifts/open` `{ staffId, shiftId }`
  - `POST /api/shifts/close` `{ shiftSessionId, cashHandover }`
  - `POST /api/bills` `{ staffId, shiftId }` → new draft bill
  - `POST /api/bills/:id/items` `{ menuItemId, qty }`
  - `POST /api/bills/:id/discount` `{ amount, reason, staffRole }`
  - `POST /api/bills/:id/pay` `{ paymentMode }`
  - `POST /api/bills/:id/cancel` `{ reason }`
  - `POST /api/bills/:id/edit` `{ items, reason }`
- Owner API (reuse existing libs):
  - `GET /api/alerts` → `await narrateAll(runAllDetectors(loadData()))`
  - `GET /api/digest` → `buildDigest(loadData(), <narrated alerts>)`
  - `GET /api/digest.txt` → `renderDigestText(<digest>)` as text/plain
- `GET /health` → `{ ok: true }`. Port = `process.env.PORT || 3000`. Log the URL.

### 5. `apps/api/public/index.html`, `app.js`, `styles.css`
Touch-friendly single screen, two tabs: **Billing** and **Owner**.
- Billing tab: staff picker + shift open/close; category-filtered item grid (big
  buttons); running cart with qty +/- and live totals; discount input with reason
  (show the permission error inline if rejected); payment buttons
  (Cash/UPI/Card/Split); cancel-with-reason; "new bill". Calls the API above.
- Owner tab: fetch `/api/digest` and render it like the WhatsApp digest — net
  sales, payment mix, discounts/cancellations, and the ranked alert cards with the
  AI/`fallback` `short_reason`.
- Large tap targets, fast, minimal text, mobile-first. No frameworks/CDNs.

### 6. `apps/api/scripts/detect.js`
CLI: `loadData()` → `runAllDetectors` → `narrateAll` → `buildDigest` →
print `renderDigestText`. Print one line noting AI vs free fallback (`usingAI()`).

### 7. `apps/api/tests/billing.test.js` and `detectors.test.js`
`node:test` + `node:assert`, offline (no AI/network):
- A bill built through `billing.js` (create → add items → pay) matches the
  canonical shape and is accepted by `runAllDetectors`.
- `applyDiscount` throws when a waiter exceeds `maxPercent`.
- `editPaidBill` sets `edited_after_payment:true` and correct before/after.
- Detectors: discount detector flags the heavy-discount staff; cancellation
  detector flags the spike shift; post-payment-edit detector flags the edited bill.

### 8. `package.json`
- Scripts: keep `dev` (`node apps/api/server.js`), `seed`
  (`node apps/api/scripts/seed.js`), `test` (`node --test apps/api/tests/*.test.js`);
  add `detect` (`node apps/api/scripts/detect.js`).
- Dependencies: `"@anthropic-ai/sdk": "^0.40.0"` (optional at runtime).
- Also create `apps/api/scripts/seed.js`: (re)initialize `store.json` and print a
  summary count.

## Verification (must pass)

1. `npm run dev` → open `http://localhost:3000`: open a shift, ring up 3-4 bills,
   apply a discount (and confirm an over-limit waiter discount is blocked), cancel
   one with a reason, edit a paid bill.
2. Owner tab (or `npm run detect`, or `curl localhost:3000/api/digest`): the digest
   shows leakage signals generated from the bills just entered.
3. `npm test` → all tests pass.
4. Optional AI: `npm install && export ANTHROPIC_API_KEY=...` → digest `short_reason`
   lines become AI-written. `NOVOTRON_MODEL=claude-haiku-4-5` to cut cost.

## Out of scope (do NOT build now)

KOT/table map, printer integration, true offline sync/conflict resolution, real
database, inventory/recipe/vendor detectors, multi-outlet, auth/security hardening,
WhatsApp delivery. Smallest real billing screen that produces trustworthy event
data and lights up the leakage digest — nothing more.
