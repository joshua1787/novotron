-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'novotron_worker') THEN
        CREATE ROLE novotron_worker
            LOGIN
            PASSWORD 'change-me-dev-worker'
            NOSUPERUSER
            NOCREATEDB
            NOCREATEROLE
            NOREPLICATION
            NOBYPASSRLS;
    ELSE
        ALTER ROLE novotron_worker
            WITH PASSWORD 'change-me-dev-worker'
            NOSUPERUSER
            NOCREATEDB
            NOCREATEROLE
            NOREPLICATION
            NOBYPASSRLS;
    END IF;
END;
$$;

GRANT USAGE ON SCHEMA public TO novotron_worker;
GRANT SELECT, UPDATE ON jobs TO novotron_worker;

DROP POLICY IF EXISTS worker_jobs_queue ON jobs;
CREATE POLICY worker_jobs_queue ON jobs
    TO novotron_worker
    USING (true)
    WITH CHECK (true);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP POLICY IF EXISTS worker_jobs_queue ON jobs;

REVOKE SELECT, UPDATE ON jobs FROM novotron_worker;
REVOKE USAGE ON SCHEMA public FROM novotron_worker;

DROP ROLE IF EXISTS novotron_worker;
-- +goose StatementEnd
