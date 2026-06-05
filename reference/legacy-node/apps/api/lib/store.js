// Data access layer for the spark.
//
// Right now this just reads the in-memory seed module. The whole product is
// "ingest operating events -> detect anomalies -> store alerts with evidence",
// so this is the one place to swap later: point loadData() at SQLite/Postgres
// or at a connector pulling from a real POS, and nothing downstream changes.

import seed from '../data/seed-data.js';

export function loadData() {
  return seed;
}

export function indexBy(rows, key = 'id') {
  const map = new Map();
  for (const row of rows) map.set(row[key], row);
  return map;
}

// Convenience lookups used by detectors and the narrator.
export function lookups(data = loadData()) {
  return {
    staffById: indexBy(data.staff),
    shiftById: indexBy(data.shifts),
    billById: indexBy(data.bills),
  };
}
