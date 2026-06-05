# Novotron AI Complete Block Diagram

Prepared: May 2026

This version uses plain text block diagrams only. No Mermaid is required, so it can be viewed in any normal text editor, Notes app, Google Docs, or Markdown viewer.

## Simple Explanation

Novotron AI has two main sides:

- Staff side: POS billing, KOT, payment, cancellation, discount, stock, and shift work.
- Owner side: daily control room, leakage alerts, proof/evidence, manager follow-up, and AI summary.

Core idea:

```text
Staff actions create data.
Audit events preserve proof.
Rules detect leakage.
AI explains it.
Owner reviews it.
Manager acts on it.
```

## 1. Full System Block Diagram

```text
                         NOVOTRON AI COMPLETE SYSTEM

+------------------------------+          +------------------------------+
|      RESTAURANT OUTLET       |          |        OWNER / MANAGER       |
|------------------------------|          |------------------------------|
|                              |          |                              |
|  +------------------------+  |          |  +------------------------+  |
|  | Staff POS              |  |          |  | Owner Cockpit          |  |
|  | - Billing              |  |          |  | - Sales summary        |  |
|  | - KOT                  |  |          |  | - Alerts               |  |
|  | - Payment              |  |          |  | - Leakage score        |  |
|  | - Discount             |  |          |  | - Evidence view        |  |
|  | - Cancellation         |  |          |  +-----------+------------+  |
|  +-----------+------------+  |                      |                 |
|              |               |                      v                 |
|              v               |          |  +------------------------+  |
|  +------------------------+  |          |  | Owner Review           |  |
|  | Local Offline Store    |  |          |  | - Useful               |  |
|  | SQLite / IndexedDB     |  |          |  | - False alarm          |  |
|  +-----------+------------+  |          |  | - Resolved             |  |
|              |               |          |  | - Needs follow-up      |  |
|              v               |          |  +-----------+------------+  |
|  +------------------------+  |          |              |               |
|  | Sync Queue             |  |          |              v               |
|  | Retry until synced     |  |          |  +------------------------+  |
|  +-----------+------------+  |          |  | Manager Tasks          |  |
|              |               |          |  | - Ask manager          |  |
+--------------|---------------+          |  | - Response             |  |
               |                          |  | - Close / reopen       |  |
               |                          |  +------------------------+  |
               |                          |                              |
               |                          +------------------------------+
               |
               v
+---------------------------------------------------------------+
|                        NOVOTRON CLOUD                         |
|---------------------------------------------------------------|
|                                                               |
|  +-------------------+        +-----------------------------+  |
|  | API Server        |------->| Main Database               |  |
|  | - Auth            |        | PostgreSQL                  |  |
|  | - Validation      |        | - Bills                     |  |
|  | - Sync            |        | - Payments                  |  |
|  | - Idempotency     |        | - Staff                     |  |
|  +---------+---------+        | - Shifts                    |  |
|            |                  | - Stock                     |  |
|            |                  | - Purchases                 |  |
|            |                  +--------------+--------------+  |
|            |                                 |                 |
|            v                                 v                 |
|  +-------------------+        +-----------------------------+  |
|  | Audit Event Store |------->| Rules + Baseline Engine     |  |
|  | Append-only proof |        | - Cancellation spike        |  |
|  | No delete         |        | - Discount exception        |  |
|  +---------+---------+        | - Payment mismatch          |  |
|            |                  | - Stock variance            |  |
|            |                  | - Purchase anomaly          |  |
|            |                  +--------------+--------------+  |
|            |                                 |                 |
|            v                                 v                 |
|  +-------------------+        +-----------------------------+  |
|  | File Storage      |        | Alert Evidence Layer        |  |
|  | - Invoice photos  |        | - Bills linked              |  |
|  | - Exports         |        | - Staff linked              |  |
|  | - Attachments     |        | - Shift linked              |  |
|  +-------------------+        | - Payment linked            |  |
|                               | - Stock/purchase linked     |  |
|                               +--------------+--------------+  |
|                                              |                 |
|                                              v                 |
|                               +-----------------------------+  |
|                               | AI Summary Layer            |  |
|                               | - Plain explanation         |  |
|                               | - Daily digest wording      |  |
|                               | - Weekly report summary     |  |
|                               +--------------+--------------+  |
|                                              |                 |
|                                              v                 |
|                               +-----------------------------+  |
|                               | Background Jobs             |  |
|                               | - Daily owner digest        |  |
|                               | - Weekly report             |  |
|                               | - Alert generation          |  |
|                               +-----------------------------+  |
|                                                               |
+---------------------------------------------------------------+
```

## 2. Main Data Flow

```text
+--------------+
| Staff Action |
| Bill/Payment |
| Cancel/Stock |
+------+-------+
       |
       v
+--------------+
| Save Locally |
| Offline-safe |
+------+-------+
       |
       v
+--------------+
| Sync to Cloud|
| Idempotent   |
+------+-------+
       |
       v
+--------------+
| Database     |
| Real records |
+------+-------+
       |
       v
+--------------+
| Audit Event  |
| Proof record |
+------+-------+
       |
       v
+--------------+
| Rule Engine  |
| Detect issue |
+------+-------+
       |
       v
+--------------+
| Evidence     |
| Link proof   |
+------+-------+
       |
       v
+--------------+
| AI Summary   |
| Explain only |
+------+-------+
       |
       v
+--------------+
| Owner Review |
| Decide action|
+------+-------+
       |
       v
+--------------+
| Manager Task |
| Follow-up    |
+--------------+
```

Short version:

```text
Staff action -> local save -> sync -> database -> audit event
-> rule detection -> evidence alert -> AI explanation
-> owner review -> manager task
```

## 3. Staff POS Block Diagram

```text
                         STAFF POS FLOW

+-------------+     +-------------+     +-------------+
| Staff Login |---->| Open Shift  |---->| Create Order|
+-------------+     +-------------+     +------+------+ 
                                                |
                                                v
                                         +------+------+
                                         | Send KOT    |
                                         | Kitchen     |
                                         +------+------+
                                                |
                                                v
                                         +------+------+
                                         | Generate    |
                                         | Bill        |
                                         +------+------+
                                                |
                                                v
                                         +------+------+
                                         | Collect     |
                                         | Payment     |
                                         +------+------+
                                                |
                                                v
                                         +------+------+
                                         | Close Bill  |
                                         +------+------+
                                                |
                                                v
                                         +------+------+
                                         | Shift Close |
                                         +-------------+

Sensitive actions that must create audit events:

+----------------+   +----------------+   +----------------+
| Cancel item    |   | Apply discount |   | Edit paid bill |
| or bill        |   | or override    |   | or payment     |
+-------+--------+   +-------+--------+   +-------+--------+
        |                    |                    |
        +--------------------+--------------------+
                             |
                             v
                    +--------+---------+
                    | Audit Event      |
                    | before/after     |
                    | staff, shift     |
                    | device, reason   |
                    +------------------+
```

POS rules:

- Billing must be fast.
- Billing must work during internet problems.
- Staff should not see complex AI screens.
- All money-changing actions must create proof.

## 4. Leakage Alert Block Diagram

```text
                    LEAKAGE INTELLIGENCE FLOW

+--------------------+
| Audit Events       |
| - Bills            |
| - Payments         |
| - Staff actions    |
| - Shifts           |
| - Stock movement   |
| - Purchases        |
+---------+----------+
          |
          v
+--------------------+
| Baseline Engine    |
| What is normal?    |
| by outlet, staff,  |
| shift, item, day   |
+---------+----------+
          |
          v
+--------------------+
| Rule Engine        |
| What is unusual?   |
| - cancellation     |
| - discount         |
| - payment mismatch |
| - stock variance   |
| - purchase anomaly |
+---------+----------+
          |
          v
+--------------------+
| Evidence Builder   |
| Attach proof:      |
| bills, staff,      |
| shifts, payments,  |
| stock, purchases,  |
| before/after value |
+---------+----------+
          |
          v
+--------------------+
| Leakage Alert      |
| estimated value    |
| at risk            |
+---------+----------+
          |
          v
+--------------------+
| AI Summary         |
| Simple owner text  |
+---------+----------+
          |
          v
+--------------------+
| Owner Review       |
+----+----+----+------+
     |    |    |
     |    |    +--------------------+
     |    |                         |
     v    v                         v
+---------+  +-------------+  +----------------+
| Useful  |  | False Alarm |  | Needs Follow-up|
+---------+  +-------------+  +-------+--------+
                                      |
                                      v
                              +-------+--------+
                              | Manager Task   |
                              | explain/fix    |
                              +----------------+
```

Alert types:

- Cancellation spike.
- Discount exception.
- Post-payment bill edit.
- Payment mismatch.
- Stock variance.
- Purchase rate jump.
- Purchase without stock entry.
- Unusual wastage.

## 5. Owner Daily Control Room Block Diagram

```text
                  OWNER DAILY CONTROL ROOM

+-------------+     +--------------------+
| Sales Data  |---->|                    |
+-------------+     |                    |
                    |                    |
+-------------+     |                    |
| Payment Mix |---->|                    |
+-------------+     |                    |
                    |                    |
+-------------+     |                    |
| Voids /     |---->| Daily Digest       |
| Cancel      |     | Builder            |
+-------------+     |                    |
                    |                    |
+-------------+     |                    |
| Discounts   |---->|                    |
+-------------+     |                    |
                    |                    |
+-------------+     |                    |
| Stock       |---->|                    |
| Variance    |     |                    |
+-------------+     +---------+----------+
                              |
+-------------+               |
| Top Alerts  |---------------+
+-------------+               |
                              v
                   +----------+-----------+
                   | Owner Summary        |
                   | WhatsApp / Mobile    |
                   +----------+-----------+
                              |
                              v
                   +----------+-----------+
                   | One-tap Drilldown    |
                   | View proof/evidence  |
                   +----------+-----------+
                              |
                              v
                   +----------+-----------+
                   | Review or Ask Manager|
                   +----------------------+
```

Owner should see:

- Today's sales.
- Payment mix: cash, UPI, card, wallet, credit.
- Voids, cancellations, refunds, discounts.
- Stock variance and wastage.
- Purchase price changes.
- Top 3-7 alerts.
- Follow-up task status.

## 6. Offline Sync Block Diagram

```text
                      OFFLINE-FIRST SYNC

+--------------------+
| POS Action         |
| bill/payment/etc.  |
+---------+----------+
          |
          v
+--------------------+
| Write Locally      |
| do not wait for    |
| internet           |
+---------+----------+
          |
          v
+--------------------+
| Local Sync Queue   |
| pending actions    |
+---------+----------+
          |
          v
+--------------------+
| Retry Sync         |
| when internet works|
+---------+----------+
          |
          v
+--------------------+
| Cloud Sync API     |
+---------+----------+
          |
          v
+--------------------+
| Idempotency Check  |
| already received?  |
+----+----------+----+
     |          |
     |          |
     v          v
+---------+  +----------------+
| Accepted|  | Duplicate Retry|
| Save DB |  | Return old     |
+----+----+  | result         |
     |       +-------+--------+
     |               |
     v               v
+----------------------------+
| Mark local action synced   |
+----------------------------+

Conflict path:

+--------------------+
| Conflict detected  |
+---------+----------+
          |
          v
+--------------------+
| Mark needs review  |
| do not silently    |
| change money data  |
+--------------------+
```

Rules:

- Save locally first.
- Every action has a unique ID.
- Every sync request has an idempotency key.
- Retry must not duplicate bills or payments.
- Conflicts must be visible.

## 7. AI Block Diagram

```text
                         AI EXPLANATION LAYER

+------------------------+
| Verified Evidence      |
| - bill IDs             |
| - staff IDs            |
| - shift IDs            |
| - payment records      |
| - stock movement       |
| - purchase records     |
| - before/after values  |
+-----------+------------+
            |
            v
+------------------------+
| Safe AI Prompt         |
| only approved facts    |
+-----------+------------+
            |
            v
+------------------------+
| AI Model               |
| OpenAI / Gemini /      |
| Claude later           |
+-----------+------------+
            |
            v
+------------------------+
| Draft Summary          |
| simple owner language  |
+-----------+------------+
            |
            v
+------------------------+
| Validation Guard       |
| no invented numbers    |
+-----------+------------+
            |
            v
+------------------------+
| Owner Explanation      |
| shown in cockpit       |
+------------------------+
```

Use AI for:

- Daily digest wording.
- Weekly report summary.
- Alert explanation.
- Manager follow-up draft.
- Owner question answering over evidence.

Do not use AI for:

- Creating financial numbers.
- Accusing staff.
- Deciding fraud.
- Updating bills or stock directly.

## 8. Required Modules Block Diagram

```text
                         NOVOTRON AI MODULES

                         +----------------+
                         | Novotron Core  |
                         +-------+--------+
                                 |
       +-------------------------+-------------------------+
       |                         |                         |
       v                         v                         v
+-------------+           +-------------+           +-------------+
| Staff POS   |           | Owner       |           | Setup /     |
| billing     |           | Cockpit     |           | Onboarding  |
+-------------+           +-------------+           +-------------+

+-------------+           +-------------+           +-------------+
| KOT /       |           | Leakage     |           | Inventory   |
| Kitchen     |           | Alerts      |           | Stock       |
+-------------+           +-------------+           +-------------+

+-------------+           +-------------+           +-------------+
| Payments    |           | Manager     |           | Purchases / |
| and shifts  |           | Tasks       |           | Vendors     |
+-------------+           +-------------+           +-------------+

+-------------+           +-------------+           +-------------+
| Audit       |           | Reports /   |           | Offline     |
| Events      |           | Digests     |           | Sync        |
+-------------+           +-------------+           +-------------+

                         +-------------+
                         | AI Summary  |
                         | Layer       |
                         +-------------+
```

Stage 1 must include:

- Staff POS.
- Billing.
- Payments.
- Discounts.
- Cancellations.
- Shift close.
- Audit events.
- Alert evidence.
- Owner review.
- Manager follow-up.
- Daily control room.

Stage 2 can add:

- Stock variance.
- Recipe consumption.
- Vendor purchase history.
- Purchase rate alerts.
- Purchase without stock entry alerts.

Stage 3 can add:

- Menu import.
- Setup checklist.
- Pilot-mode defaults.
- Printer/KOT setup.
- Installer/support playbook.

Stage 4 can add:

- Multi-outlet dashboard.
- Branch comparison.
- Manager exception leaderboard.
- Central menu and recipe templates.

## 9. Database Block Diagram

```text
                         MAIN DATABASE BLOCKS

+----------------+       +----------------+       +----------------+
| Organization   |------>| Outlet         |------>| Device         |
+----------------+       +-------+--------+       +----------------+
                                  |
                                  |
          +-----------------------+-----------------------+
          |                       |                       |
          v                       v                       v
+----------------+       +----------------+       +----------------+
| Users / Roles  |       | Staff          |       | Menu Items     |
| Permissions    |       | Shifts         |       | Recipes        |
+----------------+       +----------------+       +----------------+
                                  |
                                  v
                         +----------------+
                         | Bills          |
                         | Bill Lines     |
                         | Payments       |
                         | Discounts      |
                         +-------+--------+
                                 |
                                 v
                         +----------------+
                         | Audit Events   |
                         | append-only    |
                         +-------+--------+
                                 |
                                 v
                         +----------------+
                         | Alerts         |
                         | Evidence Links |
                         | Reviews        |
                         | Manager Tasks  |
                         +----------------+

Inventory and purchase side:

+----------------+       +----------------+       +----------------+
| Stock Items    |------>| Stock Movement |------>| Stock Variance |
+----------------+       +----------------+       +----------------+

+----------------+       +----------------+       +----------------+
| Vendors        |------>| Purchases      |------>| Purchase Lines |
+----------------+       +----------------+       +----------------+
```

## 10. Build Priority Block Diagram

```text
                          BUILD ORDER

+------------------+
| 1. POS Billing   |
+--------+---------+
         |
         v
+------------------+
| 2. Payments +    |
| Shift Close      |
+--------+---------+
         |
         v
+------------------+
| 3. Audit Events  |
+--------+---------+
         |
         v
+------------------+
| 4. Rule Alerts   |
+--------+---------+
         |
         v
+------------------+
| 5. Evidence View |
+--------+---------+
         |
         v
+------------------+
| 6. Owner Review  |
+--------+---------+
         |
         v
+------------------+
| 7. Manager Tasks |
+--------+---------+
         |
         v
+------------------+
| 8. Daily Control |
| Room             |
+--------+---------+
         |
         v
+------------------+
| 9. Inventory +   |
| Purchases        |
+--------+---------+
         |
         v
+------------------+
| 10. AI Summary   |
| Layer            |
+--------+---------+
         |
         v
+------------------+
| 11. Multi-outlet |
| Cockpit          |
+------------------+
```

Do not start with AI chat or multi-outlet first. Start with billing plus audit proof.

## 11. Simple Mental Model

```text
POS            = creates restaurant truth
Audit          = preserves proof
Rules          = detect unusual things
Evidence       = makes alert believable
AI             = explains in simple language
Owner review   = improves signal quality
Manager task   = turns alert into action
```

If this chain is strong, Novotron AI becomes a daily owner control system instead of just another POS.
