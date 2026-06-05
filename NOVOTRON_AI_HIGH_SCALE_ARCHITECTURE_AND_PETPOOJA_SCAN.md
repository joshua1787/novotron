# Novotron AI High-Scale Architecture and Petpooja Scan

Prepared: May 2026

## Purpose

This document adds two topics to the Novotron AI execution pack:

1. How to code Novotron AI so it can scale from one pilot outlet to many restaurants without rewriting the core.
2. What can be learned from a public scan of Petpooja without overclaiming their private internal architecture.

The direction remains unchanged:

> Simple POS for staff. AI business cockpit for owners.

Novotron AI should not become a broad ERP too early. The first scalable advantage is evidence-backed leakage intelligence that owners can trust.

## Petpooja Public Scan

### What Public Sources Show

Petpooja is a mature restaurant POS and management platform. Public product pages show billing, KOT, inventory, online orders, menu, reports, customer tools, third-party integrations, and support for many restaurant formats.

Public pages also show these scale and ecosystem signals:

- Restaurant POS with billing, KOT, payments, discounts, inventory, reports, online ordering, CRM, and integrations.
- Inventory workflows such as item-wise stock deduction, low-stock alerts, recipe management, purchase orders, supplier handling, and central kitchen support.
- Third-party aggregator and payment integrations.
- Multi-outlet and large-chain use cases.
- Mobile merchant app and cloud dashboard signals.
- Public claims around large restaurant/customer footprint, daily invoices, API calls, and integrations.

### Public Stack Signals

Petpooja's exact production backend architecture is not publicly confirmed. The safest public-stack reading is:

| Area | Public Signal | Confidence |
|---|---|---|
| Backend languages | Node.js, Python, PHP mentioned in public company profile; Java/Python/Node/PHP appear in job listings. | Medium |
| Web frontend | ReactJS, Angular, Vue, jQuery, HTML/CSS appear in job and company profiles. | Medium |
| Databases | MySQL, MongoDB, PostgreSQL, and SQLite appear across public profiles and job listings. Some public profiles spell SQLite as "SqlLight". | Medium |
| Infrastructure | AWS or other cloud environments appear in job listings; AWS also appears in public stack listings. | Low to medium |
| Web server/site stack | Apache, PHP, WordPress, jQuery, Bootstrap, Ubuntu, Google Fonts appear in public web-stack listings. | Low for core product, higher for marketing website |
| Device/runtime strategy | Public sources describe OS-independent/browser-independent product positioning, desktop POS, Android merchant app, and offline/cloud operation. | Medium |
| Integration layer | Public sources show third-party integrations, aggregator links, API references, order sync, and ERP integrations. | Medium |
| AI/ML | Public company profile mentions machine learning from POS data. Exact models and architecture are not public. | Low |

Important: marketing-site technology does not prove the product backend stack. Job posts and company profiles are useful signals, but they may describe different teams, old systems, or broad hiring requirements.

### What Novotron Should Learn

Petpooja's public footprint suggests that restaurant POS at scale is not only about billing screens. The hard parts are:

- Reliable outlet billing during internet issues.
- Fast KOT and order workflows under rush-hour load.
- Clean sync between outlet device, cloud dashboard, and owner reports.
- Inventory deduction and stock visibility that does not slow billing.
- Integrations with ordering platforms, payments, accounting, and delivery tools.
- Support, training, and operational reliability.
- Multi-outlet control for owners and chains.

For Novotron AI, the opportunity is not to copy Petpooja feature breadth immediately. The opportunity is to start narrower and sharper: simple POS plus evidence-backed leakage intelligence.

## What Not To Copy

- Do not copy broad module count before proving owner trust.
- Do not start with a full ERP, full CRM, loyalty engine, voice billing, OCR dependency, or advanced predictive AI.
- Do not spend early money on heavy infrastructure before live pilot load exists.
- Do not build AI alerts that cannot show bills, staff, shifts, payments, stock movements, and before/after values.
- Do not make the staff POS complex just because the owner cockpit is intelligent.

## High-Scale Coding Principles For Novotron AI

### 1. Outlet-First, Offline-Tolerant POS

Billing, KOT, payment capture, cancellations, discounts, and shift close must work even when the outlet internet is unstable. The cloud can be delayed; billing cannot stop.

Rules:

- Every outlet device keeps a local operation log.
- Every local bill/action has a globally unique ID.
- Sync APIs must be idempotent, so retries do not duplicate bills or payments.
- Conflict handling must be explicit: server accepts, server rejects, server marks needs review, or server merges safe fields.
- Owner reports should show sync delay status when data is stale.

### 2. Append-Only Audit Event Layer

The leakage product depends on trust. Every sensitive action must create an immutable audit event.

Audit events must exist for:

- Bill created, edited, cancelled, reopened, split, merged, or settled.
- Discount added, changed, removed, or overridden.
- Payment added, edited, voided, refunded, or mismatched.
- KOT printed, reprinted, cancelled, delayed, or rerouted.
- Stock received, adjusted, wasted, transferred, consumed, or counted.
- Purchase created, edited, received, or rate-changed.
- Staff login, role override, shift open, shift close, and cash handover.
- Alert generated, reviewed, resolved, marked false alarm, or sent to manager.

Never delete financial or audit records. Reverse them with new events.

### 3. Evidence Before AI

AI should explain, summarize, prioritize, and draft owner messages. AI should not be the source of truth for financial facts.

Correct flow:

```text
POS action -> audit event -> baseline/rule engine -> evidence alert -> AI summary -> owner review -> manager task
```

Wrong flow:

```text
Raw data -> AI guess -> owner accusation
```

Every alert must show:

- What changed.
- Who did it.
- When it happened.
- Which bill, shift, payment, stock, purchase, or staff action supports it.
- What the baseline was.
- What the observed value was.
- What value is at risk, stated as estimated value at risk, not guaranteed savings.

### 4. Multi-Tenant Data Model From Day One

Even if the first build is single outlet, the IDs must support future chains.

Minimum tenant hierarchy:

```text
organization -> outlet -> device
organization -> user -> role -> permission
outlet -> menu -> menu item -> recipe
outlet -> staff -> shift
outlet -> bill -> bill line -> payment
outlet -> stock item -> stock movement
outlet -> vendor -> purchase -> purchase line
outlet -> alert -> evidence link -> owner review -> manager task
```

Do not hard-code one restaurant, one currency, one tax, one device, or one payment mode into the core schema.

### 5. Separate Staff Speed From Owner Intelligence

Staff screens should be fast, simple, and hard to misuse. Owner screens should be analytical, evidence-rich, and mobile-friendly.

Code boundary:

- `staff_pos`: billing, KOT, payment, shift, quick stock actions.
- `owner_cockpit`: control room, alerts, leakage score, reports, reviews, tasks.
- `setup`: menu import, taxes, roles, printers, payment modes, reasons, inventory.
- `intelligence`: rules, baselines, alert generation, digest generation, AI summaries.
- `sync`: device sync, retry handling, conflict handling, sync status.

### 6. Event-Driven Intelligence

Do not generate leakage alerts only by querying the latest database state. Alerts should be generated from event streams and summarized into alert records.

Why:

- Cancellations and edits need history.
- Before/after values matter.
- Owner evidence needs exact action sequence.
- Rules can be replayed when alert logic improves.
- Future AI models can use clean event history without reworking POS tables.

### 7. Conservative Alert Language

Novotron should never accuse staff or promise savings.

Use:

- "higher than usual"
- "needs review"
- "estimated value at risk"
- "possible variance"
- "requires manager explanation"

Avoid:

- "fraud detected"
- "guaranteed savings"
- "staff theft"
- "AI confirmed"

### 8. Production-Ready Basics From The Start

Even when building alone, keep these from day one:

- Role-based access control.
- Immutable IDs.
- Created/updated timestamps.
- Device IDs.
- Outlet IDs.
- Organization IDs.
- Request IDs.
- Idempotency keys.
- Append-only audit records.
- Error logs.
- Backup/export path.
- Basic data retention policy.

These are cheaper to add now than after pilots have real billing data.

## Recommended Novotron Stack

### Solo-Founder MVP Stack

Use the smallest stack that can still grow:

| Layer | Recommendation | Reason |
|---|---|---|
| Frontend | React or Next.js with TypeScript | Fast UI development, good ecosystem, PWA path for owner cockpit. |
| POS device app | Web/PWA first, later Electron or Android wrapper if needed | Cheapest way to validate workflows before native investment. |
| Backend | Node.js with TypeScript | One language across app, API, jobs, and sync logic. |
| Database | PostgreSQL for production; SQLite only for local/device prototype | PostgreSQL gives transactions, reporting, JSON fields, indexes, and future scale. |
| Local/offline store | SQLite or IndexedDB depending on app shell | Needed for outlet-first billing and retry sync. |
| Jobs/queue | Start with database-backed jobs; later Redis/BullMQ | Avoid early infrastructure cost, but keep job boundaries clear. |
| Object storage | Local files in prototype; S3-compatible storage later | Needed for invoice photos, exports, logs, attachments. |
| AI layer | Start with rule/template summaries; add OpenAI/Gemini/Claude through an AI gateway later | Keeps early cost near zero and prevents AI from becoming a dependency before evidence works. |
| Hosting | Low-cost VPS or managed app platform for pilots | Enough for first pilots if database backups and logs are handled. |

### Scale Stack Later

Add only after pilot load proves the need:

- Managed PostgreSQL with backups.
- Read replicas for heavy reporting.
- Redis for queues, locks, rate limits, and digest jobs.
- Object storage for photos and exports.
- CDN for static assets.
- Observability: logs, metrics, traces, error tracking.
- Separate worker process for alert generation and daily digests.
- Separate sync service only if device sync load becomes a bottleneck.
- Data warehouse only after reporting queries hurt transactional performance.

Do not start with microservices. Start with a modular monolith:

```text
apps/
  staff-pos/
  owner-cockpit/
  admin-setup/
services/
  api/
  worker/
packages/
  domain/
  database/
  sync/
  audit/
  intelligence/
  ui/
```

## Core Data Tables

Stage 1 should be coded around these core tables:

- `organizations`
- `outlets`
- `devices`
- `users`
- `roles`
- `permissions`
- `staff_profiles`
- `shifts`
- `menu_categories`
- `menu_items`
- `bills`
- `bill_lines`
- `payments`
- `discounts`
- `cancellation_reasons`
- `stock_items`
- `stock_movements`
- `vendors`
- `purchases`
- `purchase_lines`
- `audit_events`
- `alerts`
- `alert_evidence_links`
- `alert_reviews`
- `manager_tasks`
- `daily_digests`
- `sync_batches`
- `sync_conflicts`

## API Design Rules

Every write API should follow this shape:

```json
{
  "request_id": "req_...",
  "idempotency_key": "idem_...",
  "organization_id": "org_...",
  "outlet_id": "outlet_...",
  "device_id": "device_...",
  "actor_user_id": "user_...",
  "occurred_at": "2026-05-29T10:30:00Z",
  "payload": {}
}
```

Rules:

- Reject missing outlet, actor, device, or idempotency key for sensitive writes.
- Return the same result for the same idempotency key.
- Log every rejected sensitive action.
- Store before/after values for edits.
- Keep alert generation asynchronous so billing stays fast.

## AI Usage Plan

Stage 1 should not depend on expensive AI calls.

### Phase A: No Paid AI Required

Use deterministic rules and templates:

- Cancellation spike.
- Discount exception.
- Post-payment edit.
- Payment mismatch.
- Stock variance.
- Purchase rate jump.
- Purchase without stock entry.
- Unusual wastage.

AI-like output can be template-based:

```text
Cancellation value was higher than usual in the evening shift. Review 6 cancelled bills worth Rs 3,240. Three cancellations happened after payment was marked.
```

### Phase B: AI Summary Layer

After evidence alerts work, add an AI gateway for:

- Daily owner digest wording.
- Weekly report summary.
- Alert explanation in simple language.
- Manager follow-up draft.
- Owner question answering over evidence.

The AI must only summarize approved evidence. It should not invent numbers or create alerts without evidence records.

### Phase C: AI Assistant

Later, add owner chat:

```text
Owner: Why did yesterday's leakage score increase?
Novotron: It increased mainly because evening cancellations were 2.4x the normal baseline and purchase rate for paneer increased by 11 percent. Here are the linked bills and purchase entries.
```

The assistant should answer from database evidence and cite internal records.

## First Build Order

1. Build local Stage 1 prototype with staff POS and owner cockpit routes.
2. Add billing, bill lines, payments, discounts, cancellations, and shift close.
3. Add append-only audit events for every sensitive action.
4. Add idempotent sync shape even if sync is local at first.
5. Add rule-based alerts with evidence links.
6. Add alert review: useful, false alarm, resolved, needs follow-up.
7. Add manager task flow from alert.
8. Add daily control room and digest payload.
9. Add basic stock movement and purchase entries.
10. Add purchase and stock variance alerts.
11. Move to production database and auth before real restaurant billing data.
12. Add AI summary layer after evidence alerts are working.

## High-Scale Risks

| Risk | Why It Hurts | Prevention |
|---|---|---|
| No offline plan | Outlet billing stops during internet issues. | Local event log and retry sync. |
| No audit events | Alerts cannot be proven. | Append-only audit from day one. |
| AI before evidence | Owners lose trust quickly. | Rules and evidence first, AI summary second. |
| Broad ERP too early | Solo founder loses speed. | Leakage wedge first. |
| Weak setup flow | Restaurants fail before using intelligence. | Pilot-mode defaults and checklist. |
| Hard-coded single outlet | Multi-outlet rebuild later. | Org/outlet/device IDs from day one. |
| No idempotency | Duplicate bills/payments during sync retries. | Idempotency key on every write. |
| Reporting on live tables only | Slow dashboard and fragile reports. | Summary tables and background jobs. |

## Source Notes For Petpooja Scan

Sources checked in May 2026:

- Petpooja Restaurant POS and Management System: https://www.petpooja.com/poss
- Petpooja Restaurant Billing Software: https://www.petpooja.com/poss/restaurant-billing-software
- Petpooja Inventory Management Software: https://www.petpooja.com/poss/restaurant-inventory-management-software
- Petpooja About Us: https://www.petpooja.com/about-us
- Petpooja Careers: https://www.petpooja.com/careers
- Petpooja Merchant App on Google Play: https://play.google.com/store/apps/details?id=com.petpooja.billing
- Built In company profile for Petpooja: https://builtin.com/company/petpooja
- Cutshort Petpooja software engineer listing: https://cutshort.io/job/Software-Engineer-Ahmedabad-Petpooja-EaspWiEU
- StackShare Petpooja stack page: https://stackshare.io/petpooja/petpooja
- JungleWorks Petpooja integration documentation: https://docs.jungleworks.com/yelo/yelo-petpooja-doc
- GreyCube Petpooja ERPNext integration case study: https://greycube.in/blog/integration/pos-to-erp-connecting-the-dots-with-pet-pooja-and-erpnext

Use these as external signals, not as proof of Petpooja's private internal architecture.
