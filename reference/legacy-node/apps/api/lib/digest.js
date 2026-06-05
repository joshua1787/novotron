// Daily owner digest — the habit-forming surface.
//
// Produces a structured payload (the PRD's "WhatsApp-ready digest") and a plain
// text rendering. The owner should be able to read this in under 90 seconds and
// know yesterday by 9am: sales, payment mix, and the 3-7 things worth a look.

const INR = (n) => `INR ${Math.round(n).toLocaleString('en-IN')}`;

export function buildDigest(data, alerts) {
  const paid = data.bills.filter((b) => b.status === 'paid');
  const cancelled = data.bills.filter((b) => b.status === 'cancelled');

  const netSales = paid.reduce((s, b) => s + b.net, 0);
  const discountValue = paid.reduce((s, b) => s + b.discount, 0);
  const cancellationValue = cancelled.reduce((s, b) => s + b.value_before, 0);

  const paymentMix = {};
  for (const b of paid) {
    const mode = b.payment_mode || 'other';
    paymentMix[mode] = (paymentMix[mode] || 0) + b.net;
  }

  const valueAtRisk = alerts.reduce((s, a) => s + a.estimated_value_at_risk, 0);

  return {
    outlet_name: data.outlet.name,
    business_date: data.outlet.business_date,
    net_sales: Math.round(netSales),
    bills_count: paid.length,
    payment_mix: paymentMix,
    discount_value: Math.round(discountValue),
    cancellation_value: Math.round(cancellationValue),
    post_payment_edits: data.bills.filter((b) => b.edited_after_payment).length,
    total_value_at_risk: Math.round(valueAtRisk),
    alerts: alerts.map((a) => ({
      alert_id: a.alert_id,
      title: a.title,
      severity: a.severity,
      value_at_risk: a.estimated_value_at_risk,
      short_reason: a.summary,
      deep_link: `/alerts/${a.alert_id}`,
    })),
  };
}

export function renderDigestText(digest) {
  const lines = [];
  lines.push(`🧾 *${digest.outlet_name}* — ${digest.business_date}`);
  lines.push('');
  lines.push(`Net sales: ${INR(digest.net_sales)}  (${digest.bills_count} bills)`);
  const mix = Object.entries(digest.payment_mix)
    .map(([m, v]) => `${m.toUpperCase()} ${INR(v)}`)
    .join('  ·  ');
  lines.push(`Payments: ${mix}`);
  lines.push(`Discounts: ${INR(digest.discount_value)}  ·  Cancelled: ${INR(digest.cancellation_value)}  ·  Post-pay edits: ${digest.post_payment_edits}`);
  lines.push('');

  if (digest.alerts.length === 0) {
    lines.push('✅ No leakage signals worth a look today.');
  } else {
    lines.push(`⚠️ ${digest.alerts.length} thing(s) to review — about ${INR(digest.total_value_at_risk)} at risk:`);
    lines.push('');
    const icon = { critical: '🔴', high: '🟠', medium: '🟡', low: '⚪' };
    digest.alerts.forEach((a, i) => {
      lines.push(`${i + 1}. ${icon[a.severity] || '•'} ${a.title}  (~${INR(a.value_at_risk)})`);
      lines.push(`   ${a.short_reason}`);
      lines.push('');
    });
  }
  lines.push('Reply with a bill number to investigate, or tap an alert to see the evidence.');
  return lines.join('\n');
}
