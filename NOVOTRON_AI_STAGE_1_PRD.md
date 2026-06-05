# Novotron AI Stage 1 PRD

## Product Area

Leakage evidence layer, owner daily control room, alert review, and manager follow-up workflow.

## Stage 1 Goal

Prove that restaurant owners trust Novotron AI alerts enough to investigate them at least 4 days per week. Trust comes from evidence, conservative wording, and a feedback loop that lets owners mark each alert as useful, false alarm, resolved, or needs follow-up.

## Non-Goals

- Full ERP.
- Full CRM or loyalty.
- Autonomous procurement.
- Mandatory invoice OCR.
- Voice billing.
- Computer vision.
- Advanced predictive AI that cannot explain its evidence.
- Multi-outlet cockpit beyond basic outlet identifiers in the data model.

## Primary Users

Owner:

- Reads the daily control room.
- Reviews high-priority alerts.
- Drills into evidence.
- Sends follow-up tasks to managers.

Manager:

- Receives follow-up tasks.
- Adds explanations and resolution notes.
- Closes operational issues.

Staff:

- Uses POS, KOT, payments, discounts, cancellations, and stock actions.
- Does not need to understand AI.

Support/implementation operator:

- Configures pilot-mode defaults.
- Sets up menu, staff roles, payment modes, cancellation reasons, and top recipes.

## Core User Stories

1. As an owner, I want every alert to show the exact bills, staff, shift, payment mode, stock movement, and before/after values behind it, so I can decide whether to act.
2. As an owner, I want to mark an alert as useful, false alarm, resolved, or needs follow-up, so Novotron learns what matters.
3. As an owner, I want a daily mobile digest with sales, payment mix, voids, discounts, stock variance, purchase exceptions, and 3-7 alerts, so I can control the outlet without opening multiple reports.
4. As an owner, I want to ask the manager about an alert in one tap, so investigation becomes a task instead of a WhatsApp memory.
5. As a manager, I want a clear task with evidence and due date, so I know what to check and how to close it.
6. As a support operator, I want pilot-mode defaults and setup checklists, so a restaurant can start with POS first and add intelligence in stages.

## Alert Object

Every alert must store these fields:

| Field | Requirement |
|---|---|
| alert_id | Unique immutable ID. |
| outlet_id | Required. |
| alert_type | Cancellation spike, discount exception, post-payment edit, stock variance, purchase anomaly, payment mismatch, wastage risk, or custom rule. |
| severity | Low, medium, high, critical. |
| confidence | Low, medium, high. |
| title | Owner-readable short title. |
| summary | Plain-language explanation with conservative wording. |
| estimated_value_at_risk | Money or stock value involved. Do not present as guaranteed savings. |
| detection_window | Time range used for detection. |
| baseline_window | Comparison range. |
| baseline_value | Expected or recent normal value. |
| observed_value | Actual detected value. |
| anomaly_strength | Ratio, delta, z-score, or rule breach. |
| evidence_links | References to bills, payments, shifts, stock movements, purchases, staff, and devices. |
| owner_review_status | Unreviewed, useful, false_alarm, resolved, needs_follow_up. |
| owner_review_comment | Optional. |
| follow_up_task_id | Optional. |
| generated_at | Timestamp. |
| resolved_at | Optional timestamp. |

## Evidence Link Types

| Evidence Type | Required Fields |
|---|---|
| Bill | bill_id, bill_number, value_before, value_after, order_mode, table_id, timestamp. |
| Bill line item | bill_line_id, menu_item_id, quantity, rate, discount, cancellation_state. |
| Payment | payment_id, payment_mode, amount, reference_note, paid_state, timestamp. |
| Staff action | staff_id, role, action_type, timestamp, device_id. |
| Shift | shift_id, staff_id, opened_at, closed_at, cash_handover_amount. |
| Stock movement | stock_movement_id, ingredient_id, movement_type, quantity, unit, before_quantity, after_quantity, reason. |
| Purchase | purchase_id, vendor_id, ingredient_id, quantity, unit, rate, invoice_reference, attached_photo_state. |
| Wastage | wastage_id, ingredient_id or menu_item_id, quantity, reason, staff_id, timestamp. |

## Owner Review Flow

Initial state:

- `unreviewed`

Owner can mark:

- `useful` - alert was worth seeing, even if no immediate action is needed.
- `false_alarm` - alert was incorrect, expected, or not useful.
- `resolved` - owner or manager has acted and the issue is closed.
- `needs_follow_up` - owner wants a manager response.

Rules:

- A review action records reviewer, timestamp, previous status, new status, and optional comment.
- `needs_follow_up` can create a manager task from the alert.
- `resolved` requires either an owner comment, manager resolution note, or linked follow-up task.
- `false_alarm` must collect a reason tag where possible: expected event, incorrect baseline, setup issue, duplicate alert, incomplete data, or other.
- Review history is append-only.

## Ask Manager Task Flow

Task creation:

- Triggered from an alert.
- Owner selects manager, due date, priority, and optional note.
- Task inherits alert title, evidence links, estimated value at risk, and detection window.

Manager response:

- Add explanation.
- Attach optional photo or document.
- Mark as fixed, accepted exception, needs owner decision, or not an issue.

Owner close:

- Owner marks task closed or reopens it.
- Closing the task can mark the alert resolved.

Task fields:

- task_id, alert_id, outlet_id, assigned_to, created_by, due_at, status, priority, owner_note, manager_response, resolution_code, created_at, updated_at, closed_at.

## Leakage Score V1

Purpose:

- Rank risk and trend by outlet, staff member, shift, and category.
- Guide owner attention without accusing staff or promising savings.

Score range:

- 0-100.

Suggested components:

| Component | Weight | Description |
|---|---:|---|
| Value at risk | 35 | Normalized money or stock value in reviewed period. |
| Anomaly strength | 25 | How unusual the behavior is compared with baseline. |
| Evidence completeness | 20 | Whether alert has bill, payment, staff, shift, and stock/purchase links. |
| Recurrence | 15 | Repeated pattern across days, shifts, or staff. |
| Owner feedback | 5 | Useful/resolved alerts increase confidence; false alarms reduce it. |

Display:

- Use "Leakage risk score" or "Review priority score".
- Do not use language that labels a person as fraudulent.
- Show trend up/down and top contributing alert types.

## Stage 1 Alert Types

### Cancellation Spike

Trigger:

- Cancellation value by shift, staff, or hour exceeds baseline by configured threshold.

Evidence:

- Cancelled bills, staff action, shift, payment state, reason code, before/after bill value.

Owner copy:

- "Cancellation value was higher than usual in this shift. Review these bills and reason codes."

### Discount Exception

Trigger:

- Discount amount or percentage exceeds role permission, outlet norm, item norm, or staff baseline.

Evidence:

- Discounted bills, discount reason, staff member, role, shift, payment mode, item lines.

Owner copy:

- "Discounts from this staff member were above the recent outlet pattern."

### Post-Payment Bill Edit

Trigger:

- Bill edited after paid state or payment reference was marked.

Evidence:

- Bill edit history, payment state, staff action, before/after value, reason.

Owner copy:

- "A paid bill was changed after payment was marked. Check whether the edit was approved."

### Payment Mismatch

Trigger:

- Bill total differs from recorded cash, UPI, card, wallet, credit, or split tender totals after close.

Evidence:

- Bill, payment entries, shift closing, cash handover, reference notes.

Owner copy:

- "Payment entries do not fully match closed bill totals for this shift."

### Stock Variance

Trigger:

- Actual closing stock differs from expected recipe consumption beyond tolerance.

Evidence:

- Opening stock, purchases, recipe expected consumption, wastage entries, closing stock, sales items.

Owner copy:

- "Stock used appears higher than expected from sales and recorded wastage."

### Purchase Without Stock Entry

Trigger:

- Purchase entry exists but no matching stock movement within expected time.

Evidence:

- Purchase, vendor, ingredient, rate, quantity, stock movement state.

Owner copy:

- "A purchase was entered but matching stock was not added yet."

### Purchase Rate Change

Trigger:

- Ingredient rate from vendor exceeds recent baseline or another vendor's recent rate.

Evidence:

- Purchase records, vendor history, ingredient rate trend.

Owner copy:

- "Ingredient purchase rate changed from the recent pattern. Check vendor price or invoice."

## Daily Owner Control Room

The daily control room should be readable in under 90 seconds.

Sections:

1. Net sales and comparable-day change.
2. Payment mix.
3. Cancellations, voids, refunds, discounts, and post-payment edits.
4. Stock variance and wastage highlights.
5. Purchase exceptions.
6. Staff and shift exceptions.
7. Top changes.
8. Prioritized alerts.

Each alert card:

- Severity.
- Estimated value at risk.
- One-sentence explanation.
- Evidence count.
- Primary evidence link.
- Review buttons.
- Ask manager button.

## WhatsApp-Ready Digest Payload

Digest content should be generated as structured data, then rendered to WhatsApp, push, email, or in-app UI.

Required fields:

- outlet_name.
- business_date.
- net_sales.
- sales_change_vs_comparable_days.
- payment_mix.
- cancellation_value.
- discount_value.
- stock_variance_value.
- purchase_exception_count.
- top_positive_change.
- top_negative_change.
- alerts array with alert_id, title, severity, value_at_risk, short_reason, deep_link.

## Weekly Owner Report

Sections:

- Weekly sales and payment mix.
- Recurring alert patterns.
- Staff and shift exceptions.
- Stock and wastage trends.
- Purchase price changes.
- Slow items and margin risk.
- Alert review summary.
- Open manager tasks.

## Data Capture Requirements

Every sensitive event must include:

- outlet_id.
- device_id.
- staff_id.
- role_id.
- shift_id when available.
- timestamp.
- action_type.
- reason_code when relevant.
- before_value.
- after_value.
- sync_state.

Sensitive event types:

- bill_created.
- bill_edited.
- bill_cancelled.
- bill_voided.
- discount_applied.
- payment_marked.
- payment_refunded.
- shift_opened.
- shift_closed.
- stock_adjusted.
- purchase_created.
- wastage_recorded.
- owner_review_recorded.
- manager_task_created.
- manager_task_closed.

## Setup Dependencies

Minimum setup for Stage 1 pilot:

- Outlet profile.
- Staff list and roles.
- Discount permissions.
- Payment modes.
- Cancellation and void reason codes.
- Menu and categories.
- Top ingredients.
- Recipes for top-selling and high-cost items.
- Opening stock for key ingredients.
- Owner notification destination.

Pilot-mode defaults:

- Allow POS and audit alerts before full inventory setup.
- Mark recipe coverage percentage in owner view.
- Label stock variance alerts as "partial coverage" until recipe setup improves.

## Acceptance Criteria

Functional:

- Every high-priority alert opens an evidence view.
- Owner can mark each alert useful, false alarm, resolved, or needs follow-up.
- Owner can create a manager task from an alert.
- Manager can respond to and close a task.
- Daily digest can be generated for one outlet from real operating data.
- Alert review history is immutable.
- Alerts show estimated value at risk, not guaranteed savings.

Data quality:

- At least 95 percent of cancellation, discount, payment edit, and stock adjustment events include staff, device, timestamp, and reason where required.
- Alert evidence links resolve to existing records.
- Incomplete evidence is visible as incomplete rather than hidden.

Pilot success:

- Owner reads daily digest at least 4 days per week.
- Owner reviews at least 50 percent of high-priority alerts.
- At least 60 percent of reviewed high-priority alerts are useful or resolved by the end of pilot week two.
- Each pilot finds 3-5 meaningful leakage or wastage signals within 30 days.

## Analytics Events

Track:

- daily_digest_generated.
- daily_digest_opened.
- alert_card_viewed.
- alert_evidence_opened.
- alert_review_submitted.
- alert_marked_false_alarm.
- manager_task_created.
- manager_task_closed.
- weekly_report_opened.
- setup_checklist_completed.

## Risks

| Risk | Mitigation |
|---|---|
| Alert noise damages trust. | Start conservative, require evidence completeness, and use owner feedback to tune thresholds. |
| Recipe setup is incomplete. | Start with top-selling and high-cost items; label low-coverage variance alerts clearly. |
| Staff resist audit controls. | Keep staff UI fast and frame reason capture as normal operating procedure. |
| Owners interpret estimated value as promised savings. | Use "estimated value at risk" and "requires review" language everywhere. |
| Manager tasks become ignored. | Add due dates, open task count, weekly report summary, and owner close/reopen flow. |

## Open Questions

- Which launch city language should follow English and Hindi first?
- Should the first manager task notification be WhatsApp, in-app, SMS, or a combination?
- What minimum recipe coverage percentage is needed before stock variance alerts can be high severity?
- Which alert thresholds should be configurable by support versus owner?
- What data export format should be offered to accountants in the first paid MVP?
