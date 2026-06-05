# Novotron AI Expansion Roadmap

Prepared: May 2026

## Executive Direction

Novotron AI should evolve from a simple restaurant POS with AI leakage intelligence into an owner control system. The product should deepen the money-saving wedge before expanding into multi-outlet management, vendor intelligence, and automation.

The first proof is trust: owners must believe the alerts because every alert links back to bills, staff actions, shifts, payments, stock movements, and before/after values. The second proof is value: pilots should find meaningful leakage, wastage, discount, purchase, or stock signals within the first 30 days.

## Product Principle

Build the smallest complete operating loop:

1. Staff bill, collect payment, cancel, discount, adjust stock, and close shifts.
2. Novotron captures every sensitive action as an auditable event.
3. The system detects exceptions with clear evidence and conservative wording.
4. The owner reviews the alert and marks it useful, false alarm, resolved, or needs follow-up.
5. Follow-ups become manager tasks.
6. Owner feedback improves alert quality and reduces noise.

## Expansion Themes

### 1. Leakage Evidence Layer

Goal: make every alert provable.

Core capabilities:

- Link every alert to bills, bill line items, staff, shifts, payment mode, device, stock movement, purchase entry, and before/after values where relevant.
- Store the detection reason, baseline comparison, anomaly strength, estimated value at risk, and confidence label.
- Add an owner review flow with four review outcomes: useful, false alarm, resolved, needs follow-up.
- Capture owner comments and follow-up tasks from the alert.
- Create leakage scores for outlet, staff member, shift, and category.
- Avoid guaranteed savings claims. Use "estimated value at risk" and "requires review".

Stage 1 deliverables:

- Alert evidence schema.
- Alert detail view.
- Owner review statuses.
- Follow-up task creation.
- Leakage score v1.
- Alert feedback reporting.

### 2. Owner Daily Control Room

Goal: create a stronger owner habit than a normal dashboard.

Daily digest sections:

- Sales summary and comparable-day change.
- Payment mix with cash, UPI, card, wallet, credit, and mixed tender.
- Voids, cancellations, refunds, discounts, and post-payment edits.
- Stock variance and wastage highlights.
- Purchase rate or quantity exceptions.
- Top positive and negative changes.
- Three to seven prioritized alerts.
- One-tap drilldown to evidence.
- "Ask manager" action for any alert.

Weekly owner report sections:

- Margin signals by item and category.
- Recurring leakage patterns by staff, shift, outlet, and action type.
- Slow items and dead stock.
- Staff exceptions and manager follow-up completion.
- Purchase price changes by ingredient and vendor.
- Alert usefulness summary.

Stage 1 deliverables:

- Daily mobile control-room view.
- Daily WhatsApp-ready digest payload.
- Weekly report template.
- Deep links from digest to alert evidence.
- Manager follow-up task flow.

### 3. Setup and Onboarding Engine

Goal: reduce the hardest part of restaurant software adoption.

Core capabilities:

- Menu import from spreadsheet, photo-assisted manual entry, and guided manual setup.
- Recipe setup only for top-selling and high-cost items first.
- Checklist for taxes, staff roles, printers, KOT stations, payment modes, discounts, cancellation reasons, inventory, and owner notifications.
- Pilot-mode defaults so restaurants can start with POS first and add intelligence in stages.
- Setup progress score with blockers and owner-visible readiness.

Stage 3 deliverables:

- Setup checklist.
- Menu import template.
- Recipe starter template.
- Printer and KOT setup checklist.
- Pilot-mode configuration.
- Installer/support playbook.

### 4. Purchase and Vendor Intelligence

Goal: add procurement controls after the first POS and inventory loop works.

Core capabilities:

- Vendor-wise purchase history.
- Ingredient price trend alerts.
- Purchase without stock entry flag.
- Unusual quantity or rate flag.
- Vendor comparison for common ingredients.
- Optional invoice photo attachment.
- No mandatory OCR dependency in early versions.

Stage 2 deliverables:

- Vendor and purchase ledger.
- Ingredient price baseline.
- Purchase-to-stock reconciliation.
- Price trend alert.
- Vendor comparison view.

### 5. Multi-Outlet Owner Cockpit

Goal: unlock owner-level accountability for 2-10 outlet chains after single-outlet reliability is proven.

Core capabilities:

- Branch comparison by sales, cancellation rate, discount rate, stock variance, wastage, and alert volume.
- Same-item performance across outlets.
- Manager exception leaderboard.
- Central menu and recipe templates.
- Owner-level daily summary across all outlets.
- Branch-level leakage score and trend.

Stage 4 deliverables:

- Central owner dashboard.
- Outlet comparison scorecards.
- Manager exception report.
- Central menu and recipe template management.
- Multi-outlet digest.

### 6. Restaurant Growth Intelligence

Goal: add growth insights only after leakage intelligence is trusted.

Core capabilities:

- Fast and slow item recommendations.
- Peak-hour staffing suggestions.
- Menu profitability using recipe cost.
- Dead stock and perishable risk alerts.
- Delivery versus dine-in performance comparison.
- Simple campaign suggestions.

Deferred:

- Full CRM.
- Loyalty engine.
- Advanced predictive AI with weak explainability.
- Autonomous procurement.

## Staged Roadmap

### Stage 1: Prove Trust

Focus:

- Leakage evidence layer.
- Daily owner summary.
- Alert audit trail.
- Owner review feedback.
- Manager follow-up task from alert.

Success target:

- Owners investigate alerts at least 4 days per week.
- At least 60 percent of reviewed high-priority alerts are marked useful or resolved.
- Every high-priority alert has a bill, stock, purchase, payment, staff, or shift evidence link.

Decision gate:

- Do not expand broad modules if owners cannot explain why an alert was raised.

### Stage 2: Prove Money Value

Focus:

- Stock variance.
- Recipe consumption.
- Purchase leakage.
- Discount and void controls.
- Vendor price drift.

Success target:

- Each pilot finds 3-5 meaningful leakage or wastage signals within 30 days.
- Purchase, stock, discount, void, and cancellation alerts produce at least one owner action per week in active pilots.

Decision gate:

- Do not add CRM, loyalty, or growth automation until the leakage loop produces evidence-backed actions.

### Stage 3: Prove Repeatability

Focus:

- Onboarding checklist.
- Setup templates.
- Menu and recipe import flow.
- Support playbook.
- City partner installer process.

Success target:

- A new restaurant can go live in 1-2 days without founder-heavy setup.
- Staff billing and KOT training completes within one shift.
- Recipe setup for top-selling and high-cost items completes within one day.

Decision gate:

- Do not scale city coverage until onboarding support time is predictable.

### Stage 4: Prove Multi-Outlet Value

Focus:

- Branch comparison.
- Central owner dashboard.
- Manager accountability.
- Central menu and recipe templates.
- Outlet-level leakage scores.

Success target:

- Two to ten outlet chains see clear branch-level differences.
- Multi-outlet customers pay more than single outlets.
- Owner uses branch comparison weekly.

Decision gate:

- Do not build enterprise approval workflows until 2-10 outlet operators repeatedly request them.

### Stage 5: Add Automation Carefully

Focus:

- Manager tasks.
- Owner follow-ups.
- Smart reminders.
- Purchase variance workflows.
- Alert feedback loops.

Success target:

- Novotron AI becomes part of the daily operating routine.
- Follow-up tasks are created, assigned, and closed without founder intervention.
- Alert noise declines as review feedback accumulates.

Decision gate:

- Automation should assist accountability, not hide uncertainty.

## 90-Day Execution Sequence

### Days 1-30

- Finalize alert evidence schema.
- Build cancellation, discount, post-payment edit, and payment mismatch alerts.
- Build alert detail page with linked evidence.
- Add owner review statuses.
- Create daily owner digest v1.
- Add manager follow-up task creation.

### Days 31-60

- Add stock variance and wastage alerts.
- Add purchase without stock entry alert.
- Add recipe coverage indicator for top items.
- Add leakage score v1 for outlet, staff, shift, and category.
- Add weekly owner report v1.
- Start pilot feedback loop.

### Days 61-90

- Tune alert thresholds from pilot feedback.
- Build setup checklist.
- Add menu import template.
- Add recipe setup prioritization.
- Add vendor price trend baseline.
- Create city onboarding playbook.

## What To Defer

- Voice billing.
- Computer vision.
- Full ERP.
- Retail modules.
- Advanced predictive AI.
- Full CRM and loyalty.
- Mandatory invoice OCR.
- Autonomous procurement.
- Broad marketplace features.

## Validation Metrics

Product trust:

- Alert review rate.
- Percent of high-priority alerts with complete evidence.
- False alarm rate by alert type.
- Owner usefulness score.
- Drilldown rate from digest to evidence.

Money value:

- Cancellation value detected.
- Discount value detected.
- Stock variance value detected.
- Wastage value detected.
- Purchase price change detected.
- Owner actions taken from alerts.

Repeatability:

- Setup time.
- Support tickets per outlet per week.
- Staff training time.
- Recipe coverage for top items.
- Pilot-to-paid conversion.

Multi-outlet readiness:

- Branch scorecard usage.
- Manager follow-up completion.
- Same-item variance across outlets.
- Outlet-level leakage score trend.

## Positioning Guardrails

Use:

- "Simple POS for staff, daily AI control room for owners."
- "Find hidden leakage in bills, discounts, stock, purchases, and staff actions."
- "Evidence-backed alerts for restaurant owners."

Avoid:

- "Guaranteed savings."
- "AI ERP."
- "Autonomous restaurant management."
- "Generic business dashboard."
- "Replace your accountant."
