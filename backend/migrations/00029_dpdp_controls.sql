-- +goose Up
-- +goose StatementBegin
ALTER TABLE staff
    ADD COLUMN pii_erased_at timestamptz,
    ADD COLUMN pii_erasure_reason text;

CREATE INDEX staff_dpdp_retention_candidates_idx
    ON staff(org_id, status, pii_erased_at, created_at);

CREATE OR REPLACE FUNCTION enqueue_due_dpdp_jobs_for_org(reference_ts timestamptz DEFAULT now(), target_org_id uuid DEFAULT NULL)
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
    day_start timestamptz := date_trunc('day', COALESCE(reference_ts, now()) AT TIME ZONE 'UTC') AT TIME ZONE 'UTC';
    previous_day_start timestamptz := (date_trunc('day', COALESCE(reference_ts, now()) AT TIME ZONE 'UTC') AT TIME ZONE 'UTC') - INTERVAL '1 day';
    org_record record;
    scheduled_id bigint;
BEGIN
    FOR org_record IN
        SELECT id
        FROM organizations
        WHERE target_org_id IS NULL
           OR id = target_org_id
        ORDER BY id
    LOOP
        scheduled_id := enqueue_scheduled_job_run(
            'dpdp.retention_anonymize.daily',
            'org:' || org_record.id::text,
            previous_day_start,
            day_start,
            org_record.id,
            NULL,
            'dpdp.retention_anonymize',
            jsonb_build_object(
                'org_id', org_record.id::text,
                'reference_ts', reference_utc
            ),
            reference_utc
        );
        IF scheduled_id IS NOT NULL THEN
            job_key := 'dpdp.retention_anonymize.daily';
            scope_key := 'org:' || org_record.id::text;
            window_start := previous_day_start;
            job_kind := 'dpdp.retention_anonymize';
            job_id := scheduled_id;
            RETURN NEXT;
        END IF;
    END LOOP;
END;
$$;

CREATE OR REPLACE FUNCTION enqueue_due_dpdp_jobs(reference_ts timestamptz DEFAULT now())
RETURNS TABLE (
    job_key text,
    scope_key text,
    window_start timestamptz,
    job_kind text,
    job_id bigint
)
LANGUAGE sql
SECURITY DEFINER
SET search_path = public
AS $$
    SELECT job_key, scope_key, window_start, job_kind, job_id
    FROM enqueue_due_dpdp_jobs_for_org(reference_ts, NULL)
$$;

REVOKE ALL ON FUNCTION enqueue_due_dpdp_jobs_for_org(timestamptz, uuid) FROM PUBLIC;
REVOKE ALL ON FUNCTION enqueue_due_dpdp_jobs(timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION enqueue_due_dpdp_jobs_for_org(timestamptz, uuid) TO novotron_worker;
GRANT EXECUTE ON FUNCTION enqueue_due_dpdp_jobs(timestamptz) TO novotron_worker;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
REVOKE EXECUTE ON FUNCTION enqueue_due_dpdp_jobs(timestamptz) FROM novotron_worker;
DROP FUNCTION IF EXISTS enqueue_due_dpdp_jobs(timestamptz);

REVOKE EXECUTE ON FUNCTION enqueue_due_dpdp_jobs_for_org(timestamptz, uuid) FROM novotron_worker;
DROP FUNCTION IF EXISTS enqueue_due_dpdp_jobs_for_org(timestamptz, uuid);

DROP INDEX IF EXISTS staff_dpdp_retention_candidates_idx;

ALTER TABLE staff
    DROP COLUMN IF EXISTS pii_erasure_reason,
    DROP COLUMN IF EXISTS pii_erased_at;
-- +goose StatementEnd
