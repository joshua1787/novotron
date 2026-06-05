-- +goose Up
-- +goose StatementBegin
CREATE TABLE user_outlet_access (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL,
    outlet_id uuid NOT NULL,
    role text NOT NULL DEFAULT 'MANAGER' CHECK (role IN ('MANAGER', 'OWNER', 'ADMIN')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    UNIQUE (org_id, user_id, outlet_id),
    CONSTRAINT user_outlet_access_user_fk
        FOREIGN KEY (org_id, user_id)
        REFERENCES users(org_id, id)
        ON DELETE CASCADE,
    CONSTRAINT user_outlet_access_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE CASCADE
);

ALTER TABLE tasks
    ADD COLUMN attachment_object_key text,
    ADD COLUMN attachment_filename text,
    ADD COLUMN attachment_content_type text,
    ADD CONSTRAINT tasks_attachment_key_not_empty
        CHECK (attachment_object_key IS NULL OR attachment_object_key <> ''),
    ADD CONSTRAINT tasks_attachment_filename_not_empty
        CHECK (attachment_filename IS NULL OR attachment_filename <> ''),
    ADD CONSTRAINT tasks_attachment_content_type_not_empty
        CHECK (attachment_content_type IS NULL OR attachment_content_type <> '');

CREATE INDEX user_outlet_access_user_idx ON user_outlet_access(org_id, user_id, outlet_id);
CREATE INDEX user_outlet_access_outlet_idx ON user_outlet_access(org_id, outlet_id);
CREATE UNIQUE INDEX tasks_attachment_object_key_idx
    ON tasks(org_id, attachment_object_key)
    WHERE attachment_object_key IS NOT NULL;

GRANT SELECT, INSERT, UPDATE, DELETE ON user_outlet_access TO novotron_app;

ALTER TABLE user_outlet_access ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON user_outlet_access;
CREATE POLICY tenant_isolation ON user_outlet_access
    USING (org_id = current_setting('app.current_org', true)::uuid)
    WITH CHECK (org_id = current_setting('app.current_org', true)::uuid);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP POLICY IF EXISTS tenant_isolation ON user_outlet_access;
ALTER TABLE user_outlet_access DISABLE ROW LEVEL SECURITY;
REVOKE SELECT, INSERT, UPDATE, DELETE ON user_outlet_access FROM novotron_app;

DROP INDEX IF EXISTS tasks_attachment_object_key_idx;
DROP INDEX IF EXISTS user_outlet_access_outlet_idx;
DROP INDEX IF EXISTS user_outlet_access_user_idx;

ALTER TABLE tasks
    DROP CONSTRAINT IF EXISTS tasks_attachment_content_type_not_empty,
    DROP CONSTRAINT IF EXISTS tasks_attachment_filename_not_empty,
    DROP CONSTRAINT IF EXISTS tasks_attachment_key_not_empty,
    DROP COLUMN IF EXISTS attachment_content_type,
    DROP COLUMN IF EXISTS attachment_filename,
    DROP COLUMN IF EXISTS attachment_object_key;

DROP TABLE IF EXISTS user_outlet_access;
-- +goose StatementEnd
