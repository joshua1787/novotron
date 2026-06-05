-- +goose Up
-- +goose StatementBegin
CREATE TABLE audit_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    actor_user_id uuid,
    action text NOT NULL CHECK (action <> ''),
    target_type text NOT NULL CHECK (target_type <> ''),
    target_id uuid NOT NULL,
    before jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(before) = 'object'),
    after jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(after) = 'object'),
    request_id text NOT NULL CHECK (request_id <> ''),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    CONSTRAINT audit_events_actor_user_fk
        FOREIGN KEY (org_id, actor_user_id)
        REFERENCES users(org_id, id)
        ON DELETE RESTRICT
);

CREATE INDEX audit_events_org_created_idx ON audit_events(org_id, created_at);
CREATE INDEX audit_events_target_idx ON audit_events(org_id, target_type, target_id, created_at);

GRANT SELECT, INSERT ON audit_events TO novotron_app;

ALTER TABLE audit_events ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON audit_events;
CREATE POLICY tenant_isolation ON audit_events
    USING (org_id = current_setting('app.current_org', true)::uuid)
    WITH CHECK (org_id = current_setting('app.current_org', true)::uuid);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP POLICY IF EXISTS tenant_isolation ON audit_events;
ALTER TABLE audit_events DISABLE ROW LEVEL SECURITY;
REVOKE SELECT, INSERT ON audit_events FROM novotron_app;
DROP TABLE IF EXISTS audit_events;
-- +goose StatementEnd
