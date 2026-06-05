// Leakage detectors — the heart of the wedge.
//
// Design rule (from the PRD): DETECTION IS DETERMINISTIC RULES, not AI.
// Every number an owner sees comes from these functions. The AI only puts the
// number into plain words later (see narrator.js). That keeps alerts trustworthy
// and explainable — the difference between a product owners trust and a noise
// machine they mute in week two.
//
// We start with the three leak types that need ZERO setup (no recipes, no
// inventory, no vendors): discount abuse, cancellation spike, post-payment edit.

import { lookups } from './store.js';

const INR = (n) => Math.round(n);

function severityFromRatio(ratio, value) {
  // Combine "how unusual" (ratio vs baseline) with "how much money".
  if (ratio >= 3 && value >= 1500) return 'critical';
  if (ratio >= 2.5 || value >= 2000) return 'high';
  if (ratio >= 1.8 || value >= 800) return 'medium';
  return 'low';
}

function makeAlert(fields) {
  return {
    alert_id: fields.alert_id,
    outlet_id: fields.outlet_id,
    alert_type: fields.alert_type,
    severity: fields.severity,
    confidence: fields.confidence,
    title: fields.title,
    summary: null, // filled in by the narrator (AI wording step)
    estimated_value_at_risk: INR(fields.estimated_value_at_risk),
    detection_window: fields.detection_window,
    baseline_window: fields.baseline_window,
    baseline_value: fields.baseline_value,
    observed_value: fields.observed_value,
    anomaly_strength: fields.anomaly_strength,
    evidence_links: fields.evidence_links,
    facts: fields.facts, // resolved, human-readable details for wording
    owner_review_status: 'unreviewed',
    generated_at: new Date().toISOString(),
  };
}

// 1) Discount exception: a staff member's discount rate is well above the
//    outlet norm. value_at_risk = the discount beyond what the norm predicts.
export function detectDiscountAbuse(data) {
  const { staffById } = lookups(data);
  const paid = data.bills.filter((b) => b.status === 'paid');

  const totalGross = paid.reduce((s, b) => s + b.gross, 0);
  const totalDiscount = paid.reduce((s, b) => s + b.discount, 0);
  const outletRate = totalGross ? totalDiscount / totalGross : 0;

  const byStaff = new Map();
  for (const b of paid) {
    const cur = byStaff.get(b.staff_id) || { gross: 0, discount: 0, bills: [] };
    cur.gross += b.gross;
    cur.discount += b.discount;
    if (b.discount > 0) cur.bills.push(b);
    byStaff.set(b.staff_id, cur);
  }

  const alerts = [];
  for (const [staffId, agg] of byStaff) {
    if (agg.gross < 1000) continue; // too little volume to judge
    const staffRate = agg.discount / agg.gross;
    const ratio = outletRate ? staffRate / outletRate : Infinity;

    const flagged = ratio >= 1.8 && staffRate >= 0.12 && agg.discount >= 300;
    if (!flagged) continue;

    const expectedDiscount = outletRate * agg.gross;
    const excess = agg.discount - expectedDiscount;
    const staffName = staffById.get(staffId)?.name ?? staffId;

    alerts.push(makeAlert({
      alert_id: `alert_disc_${staffId}`,
      outlet_id: data.outlet.id,
      alert_type: 'discount_exception',
      severity: severityFromRatio(ratio, excess),
      confidence: agg.bills.length >= 3 ? 'high' : 'medium',
      title: `Discounts by ${staffName} above outlet norm`,
      estimated_value_at_risk: excess,
      detection_window: data.outlet.business_date,
      baseline_window: 'same-day outlet average',
      baseline_value: `${(outletRate * 100).toFixed(1)}% of sales`,
      observed_value: `${(staffRate * 100).toFixed(1)}% of sales`,
      anomaly_strength: `${ratio.toFixed(1)}x outlet average`,
      evidence_links: agg.bills.map((b) => ({
        type: 'bill', bill_id: b.id, bill_number: b.bill_number,
        gross: b.gross, discount: b.discount, reason: b.discount_reason,
      })),
      facts: {
        staff: staffName,
        staff_discount_total: INR(agg.discount),
        staff_gross: INR(agg.gross),
        staff_discount_rate_pct: +(staffRate * 100).toFixed(1),
        outlet_discount_rate_pct: +(outletRate * 100).toFixed(1),
        times_above_norm: +ratio.toFixed(1),
        bill_count: agg.bills.length,
        bill_numbers: agg.bills.map((b) => b.bill_number),
      },
    }));
  }
  return alerts;
}

// 2) Cancellation spike: a shift's cancelled-bill value is well above the
//    value seen in other shifts that day.
export function detectCancellationSpike(data) {
  const { shiftById } = lookups(data);
  const cancelled = data.bills.filter((b) => b.status === 'cancelled');

  const byShift = new Map();
  for (const s of data.shifts) byShift.set(s.id, { value: 0, bills: [] });
  for (const b of cancelled) {
    const cur = byShift.get(b.shift_id) || { value: 0, bills: [] };
    cur.value += b.value_before;
    cur.bills.push(b);
    byShift.set(b.shift_id, cur);
  }

  const alerts = [];
  for (const [shiftId, agg] of byShift) {
    if (agg.value < 1000) continue;

    // Baseline = average cancelled value across the OTHER shifts.
    const others = [...byShift.entries()].filter(([id]) => id !== shiftId);
    const otherAvg = others.length
      ? others.reduce((s, [, v]) => s + v.value, 0) / others.length
      : 0;
    const baseline = Math.max(otherAvg, 1); // avoid divide-by-zero
    const ratio = agg.value / baseline;
    if (ratio < 1.5) continue;

    const excess = agg.value - otherAvg;
    const shiftName = shiftById.get(shiftId)?.name ?? shiftId;

    alerts.push(makeAlert({
      alert_id: `alert_cancel_${shiftId}`,
      outlet_id: data.outlet.id,
      alert_type: 'cancellation_spike',
      severity: severityFromRatio(ratio, agg.value),
      confidence: agg.bills.length >= 2 ? 'high' : 'medium',
      title: `Cancellations higher than usual in ${shiftName}`,
      estimated_value_at_risk: excess,
      detection_window: `${data.outlet.business_date} ${shiftName}`,
      baseline_window: 'other shifts, same day',
      baseline_value: `INR ${INR(otherAvg)}`,
      observed_value: `INR ${INR(agg.value)}`,
      anomaly_strength: `${ratio.toFixed(1)}x other shifts`,
      evidence_links: agg.bills.map((b) => ({
        type: 'bill', bill_id: b.id, bill_number: b.bill_number,
        value_before: b.value_before, cancel_reason: b.cancel_reason,
      })),
      facts: {
        shift: shiftName,
        cancelled_value: INR(agg.value),
        other_shift_avg: INR(otherAvg),
        times_above_norm: +ratio.toFixed(1),
        bill_count: agg.bills.length,
        bill_numbers: agg.bills.map((b) => b.bill_number),
        cancel_reasons: [...new Set(agg.bills.map((b) => b.cancel_reason))],
      },
    }));
  }
  return alerts;
}

// 3) Post-payment bill edit: a bill was changed after payment was marked.
//    One alert per offending bill. value_at_risk = how far it dropped.
export function detectPostPaymentEdits(data) {
  const { staffById } = lookups(data);
  const edited = data.bills.filter((b) => b.edited_after_payment);

  return edited.map((b) => {
    const drop = (b.value_before ?? 0) - (b.value_after ?? 0);
    const staffName = staffById.get(b.staff_id)?.name ?? b.staff_id;
    const ratio = b.value_before ? b.value_before / Math.max(b.value_after, 1) : 1;

    return makeAlert({
      alert_id: `alert_edit_${b.id}`,
      outlet_id: data.outlet.id,
      alert_type: 'post_payment_edit',
      severity: severityFromRatio(2, drop), // any post-payment edit is notable
      confidence: 'high',
      title: `Bill ${b.bill_number} changed after payment`,
      estimated_value_at_risk: drop,
      detection_window: data.outlet.business_date,
      baseline_window: 'n/a (rule breach)',
      baseline_value: `paid at INR ${INR(b.value_before)}`,
      observed_value: `edited to INR ${INR(b.value_after)}`,
      anomaly_strength: 'paid bill edited downward',
      evidence_links: [{
        type: 'bill', bill_id: b.id, bill_number: b.bill_number,
        value_before: b.value_before, value_after: b.value_after,
        paid_at: b.paid_at, edited_at: b.edited_at,
        payment_mode: b.payment_mode, edit_reason: b.edit_reason,
      }],
      facts: {
        staff: staffName,
        bill_number: b.bill_number,
        paid_amount: INR(b.value_before),
        edited_amount: INR(b.value_after),
        drop: INR(drop),
        payment_mode: b.payment_mode,
        edit_reason: b.edit_reason,
      },
    });
  });
}

const SEVERITY_RANK = { critical: 0, high: 1, medium: 2, low: 3 };

export function runAllDetectors(data) {
  const alerts = [
    ...detectPostPaymentEdits(data),
    ...detectDiscountAbuse(data),
    ...detectCancellationSpike(data),
  ];
  // Owner reads top-down: most severe / highest value first.
  return alerts.sort((a, b) =>
    SEVERITY_RANK[a.severity] - SEVERITY_RANK[b.severity] ||
    b.estimated_value_at_risk - a.estimated_value_at_risk);
}
