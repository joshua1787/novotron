-- +goose Up
-- +goose StatementBegin
CREATE TABLE daily_digests (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    business_date date NOT NULL,
    digest jsonb NOT NULL CHECK (jsonb_typeof(digest) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    UNIQUE (org_id, outlet_id, business_date),
    CONSTRAINT daily_digests_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT
);

CREATE INDEX daily_digests_org_date_idx ON daily_digests(org_id, business_date);

GRANT SELECT, INSERT, UPDATE, DELETE ON daily_digests TO novotron_app;

ALTER TABLE daily_digests ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON daily_digests;
CREATE POLICY tenant_isolation ON daily_digests
    USING (org_id = current_setting('app.current_org', true)::uuid)
    WITH CHECK (org_id = current_setting('app.current_org', true)::uuid);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP POLICY IF EXISTS tenant_isolation ON daily_digests;
ALTER TABLE daily_digests DISABLE ROW LEVEL SECURITY;

REVOKE SELECT, INSERT, UPDATE, DELETE ON daily_digests FROM novotron_app;

DROP TABLE IF EXISTS daily_digests;
-- +goose StatementEnd
