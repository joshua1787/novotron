-- +goose Up
-- +goose StatementBegin
ALTER TABLE alerts
    ADD COLUMN visibility text NOT NULL DEFAULT 'normal'
        CHECK (visibility IN ('normal', 'low_precision'));

CREATE TABLE rule_precision (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    rule_key text NOT NULL CHECK (rule_key <> ''),
    reviewed_count integer NOT NULL CHECK (reviewed_count >= 0),
    useful_count integer NOT NULL CHECK (useful_count >= 0),
    precision numeric(7, 6) NOT NULL CHECK (precision >= 0 AND precision <= 1),
    threshold numeric(7, 6) NOT NULL CHECK (threshold >= 0 AND threshold <= 1),
    low_precision boolean NOT NULL DEFAULT false,
    computed_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    UNIQUE (org_id, rule_key),
    CONSTRAINT rule_precision_counts_chk CHECK (useful_count <= reviewed_count)
);

CREATE TABLE rule_precision_decisions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    rule_key text NOT NULL CHECK (rule_key <> ''),
    decision text NOT NULL CHECK (decision IN ('LOW_PRECISION', 'RESTORED')),
    reviewed_count integer NOT NULL CHECK (reviewed_count >= 0),
    useful_count integer NOT NULL CHECK (useful_count >= 0),
    precision numeric(7, 6) NOT NULL CHECK (precision >= 0 AND precision <= 1),
    threshold numeric(7, 6) NOT NULL CHECK (threshold >= 0 AND threshold <= 1),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    CONSTRAINT rule_precision_decision_counts_chk CHECK (useful_count <= reviewed_count)
);

CREATE INDEX rule_precision_low_precision_idx
    ON rule_precision(org_id, low_precision, computed_at);
CREATE INDEX rule_precision_decisions_rule_created_idx
    ON rule_precision_decisions(org_id, rule_key, created_at);
CREATE INDEX alerts_low_precision_visibility_idx
    ON alerts(org_id, rule_key, visibility, status);

GRANT SELECT, INSERT, UPDATE, DELETE ON
    rule_precision,
    rule_precision_decisions
TO novotron_app;

DO $$
DECLARE
    tenant_table text;
    tenant_tables text[] := ARRAY[
        'rule_precision',
        'rule_precision_decisions'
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
        'rule_precision',
        'rule_precision_decisions'
    ];
BEGIN
    FOREACH tenant_table IN ARRAY tenant_tables LOOP
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', tenant_table);
        EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', tenant_table);
    END LOOP;
END;
$$;

REVOKE SELECT, INSERT, UPDATE, DELETE ON
    rule_precision,
    rule_precision_decisions
FROM novotron_app;

DROP TABLE IF EXISTS rule_precision_decisions;
DROP TABLE IF EXISTS rule_precision;

DROP INDEX IF EXISTS alerts_low_precision_visibility_idx;

ALTER TABLE alerts
    DROP COLUMN IF EXISTS visibility;
-- +goose StatementEnd
