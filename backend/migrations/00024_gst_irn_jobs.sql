-- +goose Up
-- +goose StatementBegin
ALTER TABLE bills
    ADD COLUMN irn_requested_at timestamptz,
    ADD COLUMN irn_generated_at timestamptz,
    ADD COLUMN irn_failed_at timestamptz,
    ADD COLUMN irn_last_error text;

CREATE UNIQUE INDEX jobs_gst_generate_irn_bill_active_idx
    ON jobs(org_id, kind, (payload->>'bill_id'))
    WHERE kind = 'gst.generate_irn'
      AND status IN ('PENDING', 'DONE');
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS jobs_gst_generate_irn_bill_active_idx;

ALTER TABLE bills
    DROP COLUMN IF EXISTS irn_last_error,
    DROP COLUMN IF EXISTS irn_failed_at,
    DROP COLUMN IF EXISTS irn_generated_at,
    DROP COLUMN IF EXISTS irn_requested_at;
-- +goose StatementEnd
