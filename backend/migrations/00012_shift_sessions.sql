-- +goose Up
-- +goose StatementBegin
CREATE TABLE shift_sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    staff_id uuid NOT NULL,
    opened_at timestamptz NOT NULL,
    closed_at timestamptz,
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'CLOSED')),
    counted_cash_minor bigint CHECK (counted_cash_minor IS NULL OR counted_cash_minor >= 0),
    expected_cash_minor bigint CHECK (expected_cash_minor IS NULL OR expected_cash_minor >= 0),
    cash_variance_minor bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    CONSTRAINT shift_sessions_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT shift_sessions_staff_fk
        FOREIGN KEY (org_id, staff_id)
        REFERENCES staff(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT shift_sessions_status_closed_chk
        CHECK (
            (status = 'OPEN' AND closed_at IS NULL)
            OR (status = 'CLOSED' AND closed_at IS NOT NULL)
        )
);

CREATE UNIQUE INDEX shift_sessions_one_open_staff_idx
    ON shift_sessions(org_id, outlet_id, staff_id)
    WHERE status = 'OPEN';
CREATE INDEX shift_sessions_outlet_opened_idx ON shift_sessions(org_id, outlet_id, opened_at);
CREATE INDEX shift_sessions_staff_opened_idx ON shift_sessions(org_id, staff_id, opened_at);

ALTER TABLE bills
    ADD CONSTRAINT bills_shift_session_fk
    FOREIGN KEY (org_id, shift_session_id)
    REFERENCES shift_sessions(org_id, id)
    ON DELETE RESTRICT;

GRANT SELECT, INSERT, UPDATE, DELETE ON shift_sessions TO novotron_app;

ALTER TABLE shift_sessions ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON shift_sessions;
CREATE POLICY tenant_isolation ON shift_sessions
    USING (org_id = current_setting('app.current_org', true)::uuid)
    WITH CHECK (org_id = current_setting('app.current_org', true)::uuid);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE bills DROP CONSTRAINT IF EXISTS bills_shift_session_fk;

DROP POLICY IF EXISTS tenant_isolation ON shift_sessions;
ALTER TABLE shift_sessions DISABLE ROW LEVEL SECURITY;
REVOKE SELECT, INSERT, UPDATE, DELETE ON shift_sessions FROM novotron_app;
DROP TABLE IF EXISTS shift_sessions;
-- +goose StatementEnd
