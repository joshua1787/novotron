-- +goose Up
-- +goose StatementBegin
CREATE TABLE backup_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    run_type text NOT NULL CHECK (run_type IN ('BACKUP', 'RESTORE_TEST')),
    status text NOT NULL CHECK (status IN ('STARTED', 'SUCCEEDED', 'FAILED')),
    target_primary text,
    target_offsite text,
    started_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object'),
    error text,
    CONSTRAINT backup_runs_completed_status_chk
        CHECK (
            (status = 'STARTED' AND completed_at IS NULL)
            OR (status IN ('SUCCEEDED', 'FAILED') AND completed_at IS NOT NULL)
        )
);

CREATE INDEX backup_runs_latest_success_idx
    ON backup_runs(run_type, completed_at DESC)
    WHERE status = 'SUCCEEDED';

GRANT SELECT, INSERT, UPDATE ON backup_runs TO novotron_app;

CREATE OR REPLACE FUNCTION backup_alert_targets()
RETURNS TABLE (
    org_id uuid,
    outlet_id uuid,
    outlet_name text
)
LANGUAGE sql
SECURITY DEFINER
SET search_path = public
AS $$
    SELECT DISTINCT ON (o.org_id)
        o.org_id,
        o.id AS outlet_id,
        o.name AS outlet_name
    FROM outlets o
    JOIN organizations org
      ON org.id = o.org_id
    ORDER BY o.org_id, o.created_at ASC, o.id ASC
$$;

REVOKE ALL ON FUNCTION backup_alert_targets() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION backup_alert_targets() TO novotron_app;

CREATE OR REPLACE FUNCTION enqueue_due_backup_jobs(reference_ts timestamptz DEFAULT now())
RETURNS TABLE (
    job_key text,
    scope_key text,
    window_start timestamptz,
    job_kind text,
    job_id bigint
)
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public
AS $$
DECLARE
    reference_utc timestamptz := COALESCE(reference_ts, now());
    reference_utc_ts timestamp := COALESCE(reference_ts, now()) AT TIME ZONE 'UTC';
    day_start timestamptz := date_trunc('day', COALESCE(reference_ts, now()) AT TIME ZONE 'UTC') AT TIME ZONE 'UTC';
    previous_day_start timestamptz := (date_trunc('day', COALESCE(reference_ts, now()) AT TIME ZONE 'UTC') AT TIME ZONE 'UTC') - INTERVAL '1 day';
    week_start timestamptz := date_trunc('week', reference_utc_ts) AT TIME ZONE 'UTC';
    scheduled_id bigint;
BEGIN
    scheduled_id := enqueue_scheduled_job_run(
        'backup.check.daily',
        'global',
        previous_day_start,
        day_start,
        NULL,
        NULL,
        'backup.check',
        jsonb_build_object('reference_ts', reference_utc),
        reference_utc
    );
    IF scheduled_id IS NOT NULL THEN
        job_key := 'backup.check.daily';
        scope_key := 'global';
        window_start := previous_day_start;
        job_kind := 'backup.check';
        job_id := scheduled_id;
        RETURN NEXT;
    END IF;

    scheduled_id := enqueue_scheduled_job_run(
        'backup.restore_test.weekly',
        'global',
        week_start,
        week_start + INTERVAL '7 days',
        NULL,
        NULL,
        'backup.restore_test',
        jsonb_build_object('week_start', week_start::date::text),
        reference_utc
    );
    IF scheduled_id IS NOT NULL THEN
        job_key := 'backup.restore_test.weekly';
        scope_key := 'global';
        window_start := week_start;
        job_kind := 'backup.restore_test';
        job_id := scheduled_id;
        RETURN NEXT;
    END IF;
END;
$$;

REVOKE ALL ON FUNCTION enqueue_due_backup_jobs(timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION enqueue_due_backup_jobs(timestamptz) TO novotron_worker;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
REVOKE EXECUTE ON FUNCTION enqueue_due_backup_jobs(timestamptz) FROM novotron_worker;
DROP FUNCTION IF EXISTS enqueue_due_backup_jobs(timestamptz);

REVOKE EXECUTE ON FUNCTION backup_alert_targets() FROM novotron_app;
DROP FUNCTION IF EXISTS backup_alert_targets();

REVOKE SELECT, INSERT, UPDATE ON backup_runs FROM novotron_app;
DROP TABLE IF EXISTS backup_runs;
-- +goose StatementEnd
