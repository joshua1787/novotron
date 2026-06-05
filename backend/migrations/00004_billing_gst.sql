-- +goose Up
-- +goose StatementBegin
CREATE TABLE bills (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    bill_number text NOT NULL CHECK (bill_number <> ''),
    staff_id uuid NOT NULL,
    shift_session_id uuid,
    status text NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT', 'PAID', 'CANCELLED')),
    payment_mode text,
    gross_minor bigint NOT NULL DEFAULT 0 CHECK (gross_minor >= 0),
    discount_minor bigint NOT NULL DEFAULT 0 CHECK (discount_minor >= 0),
    net_minor bigint NOT NULL DEFAULT 0 CHECK (net_minor >= 0),
    value_before_minor bigint NOT NULL DEFAULT 0 CHECK (value_before_minor >= 0),
    value_after_minor bigint NOT NULL DEFAULT 0 CHECK (value_after_minor >= 0),
    edited_after_payment boolean NOT NULL DEFAULT false,
    gstin_buyer text,
    place_of_supply text NOT NULL,
    irn text,
    irn_qr text,
    irn_status text NOT NULL DEFAULT 'NA' CHECK (irn_status IN ('NA', 'PENDING', 'GENERATED', 'FAILED')),
    created_at timestamptz NOT NULL DEFAULT now(),
    paid_at timestamptz,
    cancelled_at timestamptz,
    edited_at timestamptz,
    UNIQUE (org_id, id),
    UNIQUE (org_id, outlet_id, bill_number),
    CONSTRAINT bills_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT bills_staff_fk
        FOREIGN KEY (org_id, staff_id)
        REFERENCES staff(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT bills_net_reconciles_chk
        CHECK (net_minor = gross_minor - discount_minor)
);

CREATE TABLE bill_lines (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    bill_id uuid NOT NULL,
    org_id uuid NOT NULL,
    menu_item_id uuid NOT NULL,
    name text NOT NULL CHECK (name <> ''),
    qty numeric(12, 3) NOT NULL CHECK (qty > 0),
    rate_minor bigint NOT NULL CHECK (rate_minor >= 0),
    hsn_sac_code text NOT NULL CHECK (hsn_sac_code <> ''),
    taxable_minor bigint NOT NULL CHECK (taxable_minor >= 0),
    cgst_rate numeric(5, 2) NOT NULL DEFAULT 0 CHECK (cgst_rate >= 0),
    cgst_minor bigint NOT NULL DEFAULT 0 CHECK (cgst_minor >= 0),
    sgst_rate numeric(5, 2) NOT NULL DEFAULT 0 CHECK (sgst_rate >= 0),
    sgst_minor bigint NOT NULL DEFAULT 0 CHECK (sgst_minor >= 0),
    igst_rate numeric(5, 2) NOT NULL DEFAULT 0 CHECK (igst_rate >= 0),
    igst_minor bigint NOT NULL DEFAULT 0 CHECK (igst_minor >= 0),
    line_total_minor bigint NOT NULL CHECK (line_total_minor >= 0),
    CONSTRAINT bill_lines_bill_fk
        FOREIGN KEY (org_id, bill_id)
        REFERENCES bills(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT bill_lines_total_reconciles_chk
        CHECK (line_total_minor = taxable_minor + cgst_minor + sgst_minor + igst_minor)
);

CREATE TABLE payments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    bill_id uuid NOT NULL,
    org_id uuid NOT NULL,
    mode text NOT NULL CHECK (mode <> ''),
    amount_minor bigint NOT NULL CHECK (amount_minor >= 0),
    ref text,
    settled boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT payments_bill_fk
        FOREIGN KEY (org_id, bill_id)
        REFERENCES bills(org_id, id)
        ON DELETE RESTRICT
);

CREATE INDEX bills_org_outlet_created_idx ON bills(org_id, outlet_id, created_at);
CREATE INDEX bills_staff_created_idx ON bills(org_id, staff_id, created_at);
CREATE INDEX bill_lines_bill_idx ON bill_lines(org_id, bill_id);
CREATE INDEX payments_bill_idx ON payments(org_id, bill_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS payments;
DROP TABLE IF EXISTS bill_lines;
DROP TABLE IF EXISTS bills;
-- +goose StatementEnd
