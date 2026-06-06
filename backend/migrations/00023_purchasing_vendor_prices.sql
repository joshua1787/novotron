-- +goose Up
-- +goose StatementBegin
CREATE TABLE vendors (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    name text NOT NULL CHECK (name <> ''),
    gstin text,
    phone text,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'INACTIVE')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    UNIQUE (org_id, name)
);

CREATE TABLE purchases (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    vendor_id uuid NOT NULL,
    invoice_number text,
    invoice_object_key text,
    invoice_filename text,
    invoice_content_type text,
    total_minor bigint NOT NULL DEFAULT 0 CHECK (total_minor >= 0),
    purchased_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    CONSTRAINT purchases_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT purchases_vendor_fk
        FOREIGN KEY (org_id, vendor_id)
        REFERENCES vendors(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT purchases_invoice_fields_chk
        CHECK (
            invoice_object_key IS NULL
            OR (invoice_filename IS NOT NULL AND invoice_content_type IS NOT NULL)
        )
);

CREATE TABLE purchase_lines (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    purchase_id uuid NOT NULL,
    ingredient_id uuid NOT NULL,
    qty numeric(14, 4) NOT NULL CHECK (qty > 0),
    unit_price_minor bigint NOT NULL CHECK (unit_price_minor >= 0),
    line_total_minor bigint NOT NULL CHECK (line_total_minor >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    CONSTRAINT purchase_lines_purchase_fk
        FOREIGN KEY (org_id, purchase_id)
        REFERENCES purchases(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT purchase_lines_ingredient_fk
        FOREIGN KEY (org_id, ingredient_id)
        REFERENCES ingredients(org_id, id)
        ON DELETE RESTRICT
);

CREATE TABLE vendor_price_history (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    vendor_id uuid NOT NULL,
    ingredient_id uuid NOT NULL,
    purchase_id uuid NOT NULL,
    purchase_line_id uuid NOT NULL,
    qty numeric(14, 4) NOT NULL CHECK (qty > 0),
    unit_price_minor bigint NOT NULL CHECK (unit_price_minor >= 0),
    observed_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    UNIQUE (org_id, purchase_line_id),
    CONSTRAINT vendor_price_history_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT vendor_price_history_vendor_fk
        FOREIGN KEY (org_id, vendor_id)
        REFERENCES vendors(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT vendor_price_history_ingredient_fk
        FOREIGN KEY (org_id, ingredient_id)
        REFERENCES ingredients(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT vendor_price_history_purchase_fk
        FOREIGN KEY (org_id, purchase_id)
        REFERENCES purchases(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT vendor_price_history_line_fk
        FOREIGN KEY (org_id, purchase_line_id)
        REFERENCES purchase_lines(org_id, id)
        ON DELETE RESTRICT
);

CREATE INDEX vendors_org_status_name_idx ON vendors(org_id, status, name);
CREATE INDEX purchases_org_outlet_purchased_idx ON purchases(org_id, outlet_id, purchased_at DESC);
CREATE INDEX purchases_org_vendor_purchased_idx ON purchases(org_id, vendor_id, purchased_at DESC);
CREATE INDEX purchase_lines_org_purchase_idx ON purchase_lines(org_id, purchase_id);
CREATE INDEX purchase_lines_org_ingredient_idx ON purchase_lines(org_id, ingredient_id);
CREATE INDEX vendor_price_history_lookup_idx
    ON vendor_price_history(org_id, outlet_id, vendor_id, ingredient_id, observed_at DESC);

GRANT SELECT, INSERT, UPDATE, DELETE ON
    vendors,
    purchases,
    purchase_lines,
    vendor_price_history
TO novotron_app;

DO $$
DECLARE
    tenant_table text;
    tenant_tables text[] := ARRAY[
        'vendors',
        'purchases',
        'purchase_lines',
        'vendor_price_history'
    ];
BEGIN
    FOREACH tenant_table IN ARRAY tenant_tables LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', tenant_table);
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', tenant_table);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I USING (org_id = current_setting(''app.current_org'', true)::uuid) WITH CHECK (org_id = current_setting(''app.current_org'', true)::uuid)',
            tenant_table
        );
    END LOOP;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    tenant_table text;
    tenant_tables text[] := ARRAY[
        'vendors',
        'purchases',
        'purchase_lines',
        'vendor_price_history'
    ];
BEGIN
    FOREACH tenant_table IN ARRAY tenant_tables LOOP
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', tenant_table);
        EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', tenant_table);
    END LOOP;
END;
$$;

REVOKE SELECT, INSERT, UPDATE, DELETE ON
    vendors,
    purchases,
    purchase_lines,
    vendor_price_history
FROM novotron_app;

DROP TABLE IF EXISTS vendor_price_history;
DROP TABLE IF EXISTS purchase_lines;
DROP TABLE IF EXISTS purchases;
DROP TABLE IF EXISTS vendors;
-- +goose StatementEnd
