-- +goose Up
-- +goose StatementBegin
CREATE UNIQUE INDEX users_email_unique_idx
    ON users (lower(email))
    WHERE email IS NOT NULL;

CREATE TABLE auth_login_buckets (
    identifier_hash text PRIMARY KEY,
    tokens integer NOT NULL CHECK (tokens >= 0),
    last_refill_at timestamptz NOT NULL,
    failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    locked_until timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE auth_refresh_tokens (
    id text PRIMARY KEY,
    org_id uuid NOT NULL,
    user_id uuid NOT NULL,
    role text NOT NULL CHECK (role <> ''),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT auth_refresh_tokens_user_fk
        FOREIGN KEY (org_id, user_id)
        REFERENCES users(org_id, id)
        ON DELETE CASCADE
);

CREATE INDEX auth_refresh_tokens_org_user_idx
    ON auth_refresh_tokens(org_id, user_id, expires_at);
CREATE INDEX auth_refresh_tokens_active_idx
    ON auth_refresh_tokens(org_id, expires_at)
    WHERE revoked_at IS NULL;

CREATE FUNCTION auth_lookup_user_by_email(login_email text)
RETURNS TABLE (
    user_id uuid,
    org_id uuid,
    role text,
    password_hash text,
    status text
)
LANGUAGE sql
SECURITY DEFINER
SET search_path = public
AS $$
    SELECT id, org_id, role, password_hash, status
    FROM users
    WHERE email IS NOT NULL
      AND lower(email) = lower(btrim(login_email))
    LIMIT 1;
$$;

REVOKE ALL ON FUNCTION auth_lookup_user_by_email(text) FROM PUBLIC;

GRANT SELECT, INSERT, UPDATE, DELETE ON
    auth_login_buckets,
    auth_refresh_tokens
TO novotron_app;
GRANT EXECUTE ON FUNCTION auth_lookup_user_by_email(text) TO novotron_app;

ALTER TABLE auth_refresh_tokens ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON auth_refresh_tokens;
CREATE POLICY tenant_isolation ON auth_refresh_tokens
    USING (org_id = current_setting('app.current_org', true)::uuid)
    WITH CHECK (org_id = current_setting('app.current_org', true)::uuid);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP POLICY IF EXISTS tenant_isolation ON auth_refresh_tokens;
ALTER TABLE auth_refresh_tokens DISABLE ROW LEVEL SECURITY;

REVOKE EXECUTE ON FUNCTION auth_lookup_user_by_email(text) FROM novotron_app;
REVOKE SELECT, INSERT, UPDATE, DELETE ON
    auth_login_buckets,
    auth_refresh_tokens
FROM novotron_app;

DROP FUNCTION IF EXISTS auth_lookup_user_by_email(text);
DROP TABLE IF EXISTS auth_refresh_tokens;
DROP TABLE IF EXISTS auth_login_buckets;
DROP INDEX IF EXISTS users_email_unique_idx;
-- +goose StatementEnd
