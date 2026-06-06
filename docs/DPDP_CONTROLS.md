# DPDP Controls

Novotron treats staff privacy as an operational control, not a delete button. Staff rows keep stable IDs so bills, events, audit rows, GST exports, and fraud-review evidence remain explainable, while personal fields can be exported, anonymized, and retained on a configured schedule.

## Data Subject Scope

Staff PII currently covered by DPDP workflows:

- `staff.display_name`
- `staff.pin_hash`
- `staff.current_outlet_id`
- `staff.consent_given_at`
- outlet assignment history in `staff_outlet_history`

Operational evidence intentionally remains linked by stable `staff.id`:

- bill records and tax evidence
- append-only sync events
- audit events
- generated alerts, reviews, tasks, stock movement, and accounting outputs

## Consent

Staff creation captures `consent_given_at`. The owner workflow must collect consent before issuing a PIN, and the timestamp is exported with the staff PII bundle.

Consent withdrawal does not remove statutory or fraud-review evidence. It triggers the erasure workflow below, which anonymizes personal fields while preserving stable references.

## Export

Owners can export a tenant-scoped staff PII bundle through:

- `GET /v1/staff/{id}/dpdp-export`

The response includes the staff profile fields and outlet assignment history visible inside the owner's tenant. Cross-tenant access remains blocked by Postgres RLS and route-level owner authentication.

## Erasure

Owners can anonymize staff PII through:

- `POST /v1/staff/{id}/erase-pii`

The erasure workflow:

- keeps `staff.id` unchanged;
- sets `display_name` to `Anonymized Staff <first 8 hex chars>`;
- replaces `pin_hash` with a non-login placeholder;
- clears `current_outlet_id`;
- sets `status` to `INACTIVE`;
- sets `pii_erased_at` and `pii_erasure_reason`;
- closes any open outlet assignment history row;
- writes an audit event with action `dpdp.staff_pii_erased`.

This is intentionally anonymization-in-place. Deleting the staff row would break bill, event, and audit foreign keys and would weaken evidence integrity.

## Retention

`DPDP_PII_RETENTION_DAYS` controls scheduled anonymization for inactive staff. The default is `365`.

The worker schedules `dpdp.retention_anonymize` daily per organization. The job anonymizes inactive staff whose last closed outlet assignment, or `staff.created_at` when no closed assignment exists, is older than the retention window.

Retention erasure writes audit action `dpdp.retention_staff_pii_erased` with request id `dpdp-retention-job`.

## AI Narration Limit

DPDP controls reinforce the product safety rule that AI must never accuse a person. Narration can describe evidence, uncertainty, and recommended review steps, but it must not label a staff member as guilty or dishonest. Human owners and managers make the final judgment.

## Deployment Notes

- Run migrations before enabling the DPDP routes in production.
- Keep `DPDP_PII_RETENTION_DAYS` positive and documented in the deployment environment.
- Do not run Novotron services on local ports `8080` or `8081`. The API default is `8090`; production traffic should enter through Caddy on `80` and `443`.
