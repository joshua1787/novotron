-- +goose Up
-- +goose StatementBegin
-- Application transactions must set the tenant before touching tenant tables:
--   BEGIN;
--   SET LOCAL app.current_org = '<organization uuid>';
--   ...tenant reads/writes...
--   COMMIT;
--
-- novotron_admin is reserved for migrations. novotron_app is the runtime role
-- and must never be granted BYPASSRLS.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_admin') THEN
        CREATE ROLE novotron_admin LOGIN;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_app') THEN
        CREATE ROLE novotron_app
            LOGIN
            PASSWORD 'change-me-dev-app'
            NOSUPERUSER
            NOCREATEDB
            NOCREATEROLE
            NOREPLICATION
            NOBYPASSRLS;
    ELSE
        ALTER ROLE novotron_app
            NOSUPERUSER
            NOCREATEDB
            NOCREATEROLE
            NOREPLICATION
            NOBYPASSRLS;
    END IF;
END;
$$;

GRANT USAGE ON SCHEMA public TO novotron_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON
    outlets,
    users,
    staff,
    staff_outlet_history,
    devices,
    events,
    event_idempotency_keys,
    outbox,
    jobs,
    bills,
    bill_lines,
    payments
TO novotron_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO novotron_app;

DO $$
DECLARE
    tenant_table text;
    tenant_tables text[] := ARRAY[
        'outlets',
        'users',
        'staff',
        'staff_outlet_history',
        'devices',
        'events',
        'event_idempotency_keys',
        'outbox',
        'jobs',
        'bills',
        'bill_lines',
        'payments'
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
        'outlets',
        'users',
        'staff',
        'staff_outlet_history',
        'devices',
        'events',
        'event_idempotency_keys',
        'outbox',
        'jobs',
        'bills',
        'bill_lines',
        'payments'
    ];
BEGIN
    FOREACH tenant_table IN ARRAY tenant_tables LOOP
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', tenant_table);
        EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', tenant_table);
    END LOOP;
END;
$$;

REVOKE USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public FROM novotron_app;
REVOKE SELECT, INSERT, UPDATE, DELETE ON
    outlets,
    users,
    staff,
    staff_outlet_history,
    devices,
    events,
    event_idempotency_keys,
    outbox,
    jobs,
    bills,
    bill_lines,
    payments
FROM novotron_app;
REVOKE USAGE ON SCHEMA public FROM novotron_app;
DROP ROLE IF EXISTS novotron_app;
-- +goose StatementEnd
