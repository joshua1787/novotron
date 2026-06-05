// Alert narrator — the ONLY place AI touches an alert.
//
// The detectors already computed every number. The AI's single job here is to
// turn those facts into one calm, owner-readable sentence or two. It must never
// invent a number, never accuse a person of fraud, and always frame money as
// "estimated value at risk to review" — not guaranteed savings. These are the
// trust rules straight from the Stage 1 PRD.
//
// If the Anthropic SDK isn't installed or no API key is set, we fall back to a
// deterministic template so the product still runs end-to-end for free.

// Default to the most capable model. This is cost-sensitive pilot work, so you
// can switch to the cheap/fast model by setting NOVOTRON_MODEL=claude-haiku-4-5
// in your environment — that's your call, and it costs a fraction as much.
const MODEL = process.env.NOVOTRON_MODEL || 'claude-opus-4-8';

const SYSTEM_PROMPT = `You write daily alerts for restaurant OWNERS in a leakage-intelligence app.
You are given an alert object whose numbers were already computed by deterministic rules.

Rules you must follow:
- Write 1-2 short, plain sentences a busy owner can read in seconds.
- Use ONLY the numbers and names provided. Never invent or change a number.
- Never call anyone a thief or say "fraud". Use neutral, factual wording.
- Frame money as value to REVIEW, never as guaranteed savings or proven loss.
- End by telling the owner exactly what to check (which bills / shift / staff).
- No preamble, no markdown, no bullet points. Just the sentences.`;

function fallbackSummary(alert) {
  const f = alert.facts || {};
  switch (alert.alert_type) {
    case 'discount_exception':
      return `${f.staff} gave INR ${f.staff_discount_total} in discounts today — ` +
        `${f.staff_discount_rate_pct}% of their sales, about ${f.times_above_norm}x the outlet average. ` +
        `Review bills ${(f.bill_numbers || []).join(', ')} to confirm the discounts were approved.`;
    case 'cancellation_spike':
      return `Cancelled bills in the ${f.shift} totalled INR ${f.cancelled_value}, ` +
        `about ${f.times_above_norm}x the other shift(s). ` +
        `Check bills ${(f.bill_numbers || []).join(', ')} and their cancellation reasons.`;
    case 'post_payment_edit':
      return `Bill ${f.bill_number} was marked paid at INR ${f.paid_amount} (${f.payment_mode}), ` +
        `then edited down to INR ${f.edited_amount} — a drop of INR ${f.drop}. ` +
        `Check whether this edit was approved.`;
    default:
      return alert.title;
  }
}

let cachedClient; // created lazily, reused across alerts
async function getClient() {
  if (cachedClient !== undefined) return cachedClient;
  if (!process.env.ANTHROPIC_API_KEY) { cachedClient = null; return null; }
  try {
    const { default: Anthropic } = await import('@anthropic-ai/sdk');
    cachedClient = new Anthropic();
  } catch {
    cachedClient = null; // SDK not installed yet — that's fine
  }
  return cachedClient;
}

export async function narrateAlert(alert) {
  const client = await getClient();
  if (!client) return fallbackSummary(alert);

  try {
    const resp = await client.messages.create({
      model: MODEL,
      max_tokens: 300,
      system: SYSTEM_PROMPT,
      messages: [{
        role: 'user',
        content: `Write the owner alert for this:\n${JSON.stringify({
          alert_type: alert.alert_type,
          severity: alert.severity,
          estimated_value_at_risk: alert.estimated_value_at_risk,
          baseline_value: alert.baseline_value,
          observed_value: alert.observed_value,
          anomaly_strength: alert.anomaly_strength,
          facts: alert.facts,
        }, null, 2)}`,
      }],
    });
    const text = resp.content
      .filter((b) => b.type === 'text')
      .map((b) => b.text)
      .join('')
      .trim();
    return text || fallbackSummary(alert);
  } catch {
    return fallbackSummary(alert); // never let a wording call break the digest
  }
}

export async function narrateAll(alerts) {
  return Promise.all(alerts.map(async (a) => ({ ...a, summary: await narrateAlert(a) })));
}

export function usingAI() {
  return Boolean(process.env.ANTHROPIC_API_KEY);
}
