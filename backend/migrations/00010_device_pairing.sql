-- +goose Up
-- +goose StatementBegin
CREATE TABLE device_pair_codes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL,
    outlet_id uuid NOT NULL,
    code_hash text NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    created_by uuid NOT NULL,
    device_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT device_pair_codes_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT device_pair_codes_created_by_fk
        FOREIGN KEY (org_id, created_by)
        REFERENCES users(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT device_pair_codes_device_fk
        FOREIGN KEY (org_id, device_id)
        REFERENCES devices(org_id, id)
        ON DELETE SET NULL (device_id)
);

CREATE UNIQUE INDEX device_pair_codes_unused_code_hash_uidx
    ON device_pair_codes(code_hash)
    WHERE used_at IS NULL;
CREATE INDEX device_pair_codes_org_outlet_idx
    ON device_pair_codes(org_id, outlet_id, expires_at);
CREATE INDEX device_pair_codes_unused_idx
    ON device_pair_codes(code_hash, expires_at)
    WHERE used_at IS NULL;

CREATE FUNCTION auth_lookup_device_pair_code(submitted_code_hash text)
RETURNS TABLE (
    pair_code_id uuid,
    org_id uuid,
    outlet_id uuid,
    expires_at timestamptz,
    used_at timestamptz
)
LANGUAGE sql
SECURITY DEFINER
SET search_path = public
AS $$
    SELECT dpc.id, dpc.org_id, dpc.outlet_id, dpc.expires_at, dpc.used_at
    FROM device_pair_codes AS dpc
    WHERE dpc.code_hash = submitted_code_hash
      AND dpc.used_at IS NULL
    ORDER BY dpc.expires_at DESC
    LIMIT 1
    FOR UPDATE;
$$;

CREATE FUNCTION auth_prune_expired_device_pair_codes(cutoff timestamptz)
RETURNS integer
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public
AS $$
DECLARE
    deleted_count integer;
BEGIN
    DELETE FROM device_pair_codes
    WHERE used_at IS NULL
      AND expires_at <= cutoff;

    GET DIAGNOSTICS deleted_count = ROW_COUNT;
    RETURN deleted_count;
END;
$$;

REVOKE ALL ON FUNCTION auth_lookup_device_pair_code(text) FROM PUBLIC;
REVOKE ALL ON FUNCTION auth_prune_expired_device_pair_codes(timestamptz) FROM PUBLIC;

GRANT SELECT, INSERT, UPDATE, DELETE ON device_pair_codes TO novotron_app;
GRANT EXECUTE ON FUNCTION auth_lookup_device_pair_code(text) TO novotron_app;
GRANT EXECUTE ON FUNCTION auth_prune_expired_device_pair_codes(timestamptz) TO novotron_app;

ALTER TABLE device_pair_codes ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON device_pair_codes;
CREATE POLICY tenant_isolation ON device_pair_codes
    USING (org_id = current_setting('app.current_org', true)::uuid)
    WITH CHECK (org_id = current_setting('app.current_org', true)::uuid);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP POLICY IF EXISTS tenant_isolation ON device_pair_codes;
ALTER TABLE device_pair_codes DISABLE ROW LEVEL SECURITY;

REVOKE EXECUTE ON FUNCTION auth_lookup_device_pair_code(text) FROM novotron_app;
REVOKE EXECUTE ON FUNCTION auth_prune_expired_device_pair_codes(timestamptz) FROM novotron_app;
REVOKE SELECT, INSERT, UPDATE, DELETE ON device_pair_codes FROM novotron_app;

DROP FUNCTION IF EXISTS auth_prune_expired_device_pair_codes(timestamptz);
DROP FUNCTION IF EXISTS auth_lookup_device_pair_code(text);
DROP TABLE IF EXISTS device_pair_codes;
-- +goose StatementEnd
