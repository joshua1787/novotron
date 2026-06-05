// Sample restaurant data for the Novotron AI Stage 1 spark.
//
// This stands in for ONE real outlet's operating data (bills, staff, shifts,
// discounts, cancellations, payments). Swap this out for your real restaurant's
// data once you can export it. The detectors only need these zero-setup fields —
// no recipes, no inventory, no vendor setup required yet.
//
// Amounts are in INR. For the spark we treat `gross` and `net` simply
// (net = gross - discount); taxes are ignored until they matter.

export const outlet = {
  id: 'outlet_1',
  name: 'Spice Junction',
  business_date: '2026-06-04',
};

export const staff = [
  { id: 'stf_ravi', name: 'Ravi', role: 'waiter' },
  { id: 'stf_priya', name: 'Priya', role: 'cashier' },
  { id: 'stf_sana', name: 'Sana', role: 'waiter' },
  { id: 'stf_amit', name: 'Amit', role: 'manager' },
];

export const shifts = [
  { id: 'shf_morning', name: 'Morning (11am-4pm)' },
  { id: 'shf_evening', name: 'Evening (6pm-11pm)' },
];

// A normal-looking day with three leak patterns hidden inside it:
//   1. Ravi gives far more discount than the outlet norm.
//   2. The evening shift has an unusual spike in cancelled-bill value.
//   3. One paid bill was edited downward AFTER payment was marked.
export const bills = [
  // --- Morning shift: mostly clean ---
  {
    id: 'bill_1001', bill_number: '1001', outlet_id: 'outlet_1',
    staff_id: 'stf_priya', shift_id: 'shf_morning',
    gross: 900, discount: 0, discount_reason: null, net: 900,
    payment_mode: 'upi', status: 'paid', paid_at: '2026-06-04T11:40:00+05:30',
    cancel_reason: null, edited_after_payment: false,
    value_before: 900, value_after: 900, created_at: '2026-06-04T11:30:00+05:30',
  },
  {
    id: 'bill_1002', bill_number: '1002', outlet_id: 'outlet_1',
    staff_id: 'stf_sana', shift_id: 'shf_morning',
    gross: 1200, discount: 60, discount_reason: 'regular_customer', net: 1140,
    payment_mode: 'cash', status: 'paid', paid_at: '2026-06-04T12:15:00+05:30',
    cancel_reason: null, edited_after_payment: false,
    value_before: 1200, value_after: 1200, created_at: '2026-06-04T12:05:00+05:30',
  },
  {
    id: 'bill_1003', bill_number: '1003', outlet_id: 'outlet_1',
    staff_id: 'stf_priya', shift_id: 'shf_morning',
    gross: 700, discount: 0, discount_reason: null, net: 700,
    payment_mode: 'card', status: 'paid', paid_at: '2026-06-04T13:05:00+05:30',
    cancel_reason: null, edited_after_payment: false,
    value_before: 700, value_after: 700, created_at: '2026-06-04T12:55:00+05:30',
  },
  {
    id: 'bill_1004', bill_number: '1004', outlet_id: 'outlet_1',
    staff_id: 'stf_sana', shift_id: 'shf_morning',
    gross: 200, discount: 0, discount_reason: null, net: 0,
    payment_mode: null, status: 'cancelled', paid_at: null,
    cancel_reason: 'customer_left', edited_after_payment: false,
    value_before: 200, value_after: 0, created_at: '2026-06-04T13:40:00+05:30',
  },

  // --- Ravi's bills: heavy discounting ---
  {
    id: 'bill_1010', bill_number: '1010', outlet_id: 'outlet_1',
    staff_id: 'stf_ravi', shift_id: 'shf_evening',
    gross: 1000, discount: 250, discount_reason: 'manual', net: 750,
    payment_mode: 'upi', status: 'paid', paid_at: '2026-06-04T19:10:00+05:30',
    cancel_reason: null, edited_after_payment: false,
    value_before: 1000, value_after: 1000, created_at: '2026-06-04T19:00:00+05:30',
  },
  {
    id: 'bill_1011', bill_number: '1011', outlet_id: 'outlet_1',
    staff_id: 'stf_ravi', shift_id: 'shf_evening',
    gross: 1400, discount: 350, discount_reason: 'manual', net: 1050,
    payment_mode: 'cash', status: 'paid', paid_at: '2026-06-04T19:45:00+05:30',
    cancel_reason: null, edited_after_payment: false,
    value_before: 1400, value_after: 1400, created_at: '2026-06-04T19:35:00+05:30',
  },
  {
    id: 'bill_1012', bill_number: '1012', outlet_id: 'outlet_1',
    staff_id: 'stf_ravi', shift_id: 'shf_evening',
    gross: 1100, discount: 300, discount_reason: 'manual', net: 800,
    payment_mode: 'upi', status: 'paid', paid_at: '2026-06-04T20:20:00+05:30',
    cancel_reason: null, edited_after_payment: false,
    value_before: 1100, value_after: 1100, created_at: '2026-06-04T20:10:00+05:30',
  },
  {
    id: 'bill_1013', bill_number: '1013', outlet_id: 'outlet_1',
    staff_id: 'stf_ravi', shift_id: 'shf_evening',
    gross: 800, discount: 180, discount_reason: 'manual', net: 620,
    payment_mode: 'cash', status: 'paid', paid_at: '2026-06-04T21:05:00+05:30',
    cancel_reason: null, edited_after_payment: false,
    value_before: 800, value_after: 800, created_at: '2026-06-04T20:55:00+05:30',
  },

  // --- Evening shift: cancellation spike near closing ---
  {
    id: 'bill_1020', bill_number: '1020', outlet_id: 'outlet_1',
    staff_id: 'stf_sana', shift_id: 'shf_evening',
    gross: 1500, discount: 0, discount_reason: null, net: 0,
    payment_mode: null, status: 'cancelled', paid_at: null,
    cancel_reason: 'order_error', edited_after_payment: false,
    value_before: 1500, value_after: 0, created_at: '2026-06-04T22:30:00+05:30',
  },
  {
    id: 'bill_1021', bill_number: '1021', outlet_id: 'outlet_1',
    staff_id: 'stf_sana', shift_id: 'shf_evening',
    gross: 1200, discount: 0, discount_reason: null, net: 0,
    payment_mode: null, status: 'cancelled', paid_at: null,
    cancel_reason: 'order_error', edited_after_payment: false,
    value_before: 1200, value_after: 0, created_at: '2026-06-04T22:50:00+05:30',
  },

  // --- Post-payment edit: bill changed downward after UPI was marked paid ---
  {
    id: 'bill_1030', bill_number: '1030', outlet_id: 'outlet_1',
    staff_id: 'stf_priya', shift_id: 'shf_evening',
    gross: 1800, discount: 0, discount_reason: null, net: 1200,
    payment_mode: 'upi', status: 'paid', paid_at: '2026-06-04T21:30:00+05:30',
    cancel_reason: null, edited_after_payment: true,
    value_before: 1800, value_after: 1200,
    edited_at: '2026-06-04T21:48:00+05:30', edit_reason: 'item_removed',
    created_at: '2026-06-04T21:20:00+05:30',
  },

  // --- A couple more clean evening bills for realistic totals ---
  {
    id: 'bill_1031', bill_number: '1031', outlet_id: 'outlet_1',
    staff_id: 'stf_priya', shift_id: 'shf_evening',
    gross: 950, discount: 50, discount_reason: 'regular_customer', net: 900,
    payment_mode: 'card', status: 'paid', paid_at: '2026-06-04T20:05:00+05:30',
    cancel_reason: null, edited_after_payment: false,
    value_before: 950, value_after: 950, created_at: '2026-06-04T19:55:00+05:30',
  },
  {
    id: 'bill_1032', bill_number: '1032', outlet_id: 'outlet_1',
    staff_id: 'stf_sana', shift_id: 'shf_evening',
    gross: 1300, discount: 0, discount_reason: null, net: 1300,
    payment_mode: 'upi', status: 'paid', paid_at: '2026-06-04T20:40:00+05:30',
    cancel_reason: null, edited_after_payment: false,
    value_before: 1300, value_after: 1300, created_at: '2026-06-04T20:30:00+05:30',
  },
];

export const data = { outlet, staff, shifts, bills };
export default data;
