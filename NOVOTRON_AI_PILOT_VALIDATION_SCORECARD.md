# Novotron AI Pilot Validation Scorecard

Prepared: May 2026

## Pilot Goal

Run 5-10 restaurant pilots across Tier 1 and Tier 2 cities and prove that owners trust evidence-backed leakage alerts, read the daily control room, and find 3-5 meaningful leakage or wastage signals within 30 days.

## Pilot Mix

Target mix:

- 2 independent restaurants.
- 2 cafes or bakeries.
- 2 QSR or food court counters.
- 1-2 cloud kitchens.
- 1 small chain with 2-3 outlets if available.

## Pre-Pilot Baseline

Capture before go-live:

| Metric | Baseline Value | Source | Notes |
|---|---:|---|---|
| Monthly sales |  | Owner/POS/accountant |  |
| Average daily bills |  | POS/manual |  |
| Cash percentage |  | POS/manual |  |
| UPI percentage |  | POS/manual |  |
| Cancellation value per week |  | POS/manual |  |
| Discount value per week |  | POS/manual |  |
| Wastage estimate per week |  | Owner estimate |  |
| Top 20 menu items |  | POS/manual |  |
| Key ingredients |  | Owner/chef |  |
| Current purchase price concerns |  | Owner |  |
| Current staff/shift concerns |  | Owner |  |
| Current software/support pain |  | Owner |  |

## Setup Checklist

Complete before live billing:

| Area | Required Setup | Done | Notes |
|---|---|---|---|
| Outlet | Outlet name, address, GST/tax settings, bill format |  |  |
| Devices | Register, printer, KOT printer, sync status |  |  |
| Menu | Categories, menu items, rates, taxes, modifiers |  |  |
| Staff | Users, roles, PIN/login, discount permission |  |  |
| Shifts | Shift open/close routine, cash handover |  |  |
| Payments | Cash, UPI, card, wallet, credit, mixed tender |  |  |
| Reasons | Cancellation, void, refund, stock adjustment reasons |  |  |
| Inventory | Top ingredients, units, opening stock |  |  |
| Recipes | Top-selling and high-cost items first |  |  |
| Purchases | Vendors, ingredient purchase entry process |  |  |
| Notifications | Owner mobile, WhatsApp-ready digest destination |  |  |
| Training | Staff billing/KOT, manager stock/purchase, owner alerts |  |  |

## Daily Tracking

Use for each pilot day:

| Date | Net Sales | Bills | Digest Sent | Digest Opened | Alerts Generated | Alerts Reviewed | Useful | False Alarm | Resolved | Follow-Up Tasks | Owner Notes |
|---|---:|---:|---|---|---:|---:|---:|---:|---:|---:|---|
| Day 1 |  |  |  |  |  |  |  |  |  |  |  |
| Day 2 |  |  |  |  |  |  |  |  |  |  |  |
| Day 3 |  |  |  |  |  |  |  |  |  |  |  |
| Day 4 |  |  |  |  |  |  |  |  |  |  |  |
| Day 5 |  |  |  |  |  |  |  |  |  |  |  |
| Day 6 |  |  |  |  |  |  |  |  |  |  |  |
| Day 7 |  |  |  |  |  |  |  |  |  |  |  |

Repeat weekly for the 30-day pilot.

## Alert Review Tracker

Use for significant alerts:

| Alert ID | Date | Alert Type | Severity | Estimated Value at Risk | Evidence Complete | Owner Review | Follow-Up Created | Outcome | Notes |
|---|---|---|---|---:|---|---|---|---|---|
|  |  | Cancellation spike |  |  |  |  |  |  |  |
|  |  | Discount exception |  |  |  |  |  |  |  |
|  |  | Post-payment edit |  |  |  |  |  |  |  |
|  |  | Payment mismatch |  |  |  |  |  |  |  |
|  |  | Stock variance |  |  |  |  |  |  |  |
|  |  | Purchase anomaly |  |  |  |  |  |  |  |
|  |  | Wastage risk |  |  |  |  |  |  |  |

## Weekly Owner Interview

Ask weekly:

1. Which alert caused you to take action this week?
2. Which alert was noisy or not worth seeing?
3. Did the evidence make the alert believable?
4. Was the estimated value at risk directionally useful?
5. Did you ask a manager to follow up? What happened?
6. Did the daily digest replace any manual report or WhatsApp message?
7. What setup gap made the alerts weaker?
8. What would make you pay for this after the pilot?

## Success Metrics

Trust:

| Metric | Target |
|---|---:|
| Owner reads daily digest | At least 4 days per week |
| High-priority alert review rate | At least 50 percent |
| Useful or resolved share of reviewed high-priority alerts | At least 60 percent |
| High-priority alerts with complete evidence | At least 90 percent |
| False alarm rate by week 4 | Declining versus week 1 |

Money value:

| Metric | Target |
|---|---:|
| Meaningful leakage or wastage signals found | 3-5 within 30 days |
| Owner actions from alerts | At least 1 per week |
| Discount, void, cancellation, stock, or purchase issue identified | At least 2 categories per pilot |
| Purchase price or quantity exception found | At least 1 where purchase data is entered |

Repeatability:

| Metric | Target |
|---|---:|
| Staff training time | Less than 1 shift |
| Go-live setup time | 1-2 days after Stage 3 tooling |
| Support tickets | Declining by week |
| Recipe coverage for sales value | 60-80 percent for pilot intelligence |
| Pilot-to-paid conversion | 50-70 percent target after first cohort |

## 30-Day Decision Gate

Continue and convert if:

- Staff can run billing/KOT without daily founder intervention.
- Owner reads the digest consistently.
- Alert evidence is trusted, even when the owner disagrees with the conclusion.
- At least 3 meaningful issues are found.
- Support workload is manageable.
- Owner agrees the product is worth paying for.

Pause or reset if:

- Billing reliability is not trusted.
- Alerts cannot show evidence.
- Recipe or inventory setup is too incomplete for stock claims.
- Owner ignores the daily control room.
- Staff workflow slows down service.

## Pilot Report Template

Use this after 30 days:

| Section | Summary |
|---|---|
| Outlet profile |  |
| Setup time |  |
| Staff training result |  |
| Daily digest read rate |  |
| Alerts generated |  |
| Alerts reviewed |  |
| Useful alerts |  |
| False alarms |  |
| Resolved issues |  |
| Follow-up tasks created |  |
| Top cancellation signal |  |
| Top discount signal |  |
| Top stock/wastage signal |  |
| Top purchase signal |  |
| Estimated value at risk reviewed |  |
| Owner quote |  |
| Paid conversion decision |  |
| Product changes needed |  |

## Alert Quality Rules

- If an alert cannot show evidence, reduce severity or suppress it.
- If an owner marks the same alert type false alarm repeatedly, review setup and baseline.
- If a stock alert has partial recipe coverage, label it clearly.
- If an alert names a staff member, use neutral language and show facts.
- Do not present estimated value at risk as guaranteed savings.
