-- +goose Up
-- +goose StatementBegin
CREATE TABLE gst_report_exports (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    report_type text NOT NULL CHECK (report_type IN ('GSTR1', 'GSTR3B')),
    period_month date NOT NULL CHECK (EXTRACT(DAY FROM period_month) = 1),
    json_object_key text NOT NULL CHECK (json_object_key <> ''),
    csv_object_key text NOT NULL CHECK (csv_object_key <> ''),
    bill_count integer NOT NULL CHECK (bill_count >= 0),
    taxable_minor bigint NOT NULL CHECK (taxable_minor >= 0),
    cgst_minor bigint NOT NULL CHECK (cgst_minor >= 0),
    sgst_minor bigint NOT NULL CHECK (sgst_minor >= 0),
    igst_minor bigint NOT NULL CHECK (igst_minor >= 0),
    tax_minor bigint NOT NULL CHECK (tax_minor = cgst_minor + sgst_minor + igst_minor),
    gross_minor bigint NOT NULL CHECK (gross_minor >= 0),
    discount_minor bigint NOT NULL CHECK (discount_minor >= 0),
    net_minor bigint NOT NULL CHECK (net_minor >= 0),
    line_total_minor bigint NOT NULL CHECK (line_total_minor >= 0),
    gross_line_delta_minor bigint NOT NULL,
    net_discount_delta_minor bigint NOT NULL,
    generated_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT gst_report_exports_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT
);

CREATE INDEX gst_report_exports_org_outlet_period_idx
    ON gst_report_exports(org_id, outlet_id, period_month, report_type, generated_at DESC);

GRANT SELECT, INSERT ON gst_report_exports TO novotron_app;

ALTER TABLE gst_report_exports ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON gst_report_exports
    USING (org_id = current_setting('app.current_org', true)::uuid)
    WITH CHECK (org_id = current_setting('app.current_org', true)::uuid);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP POLICY IF EXISTS tenant_isolation ON gst_report_exports;
ALTER TABLE gst_report_exports DISABLE ROW LEVEL SECURITY;
REVOKE SELECT, INSERT ON gst_report_exports FROM novotron_app;
DROP TABLE IF EXISTS gst_report_exports;
-- +goose StatementEnd
