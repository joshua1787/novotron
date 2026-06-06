-- +goose Up
-- +goose StatementBegin
CREATE TABLE scheduled_job_runs (
    id bigserial PRIMARY KEY,
    job_key text NOT NULL CHECK (job_key <> ''),
    scope_key text NOT NULL CHECK (scope_key <> ''),
    window_start timestamptz NOT NULL,
    window_end timestamptz NOT NULL,
    org_id uuid REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid,
    job_kind text NOT NULL CHECK (job_kind <> ''),
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    job_id bigint REFERENCES jobs(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT scheduled_job_runs_window_order_chk CHECK (window_end > window_start),
    CONSTRAINT scheduled_job_runs_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT
);

CREATE UNIQUE INDEX scheduled_job_runs_once_idx
    ON scheduled_job_runs(job_key, scope_key, window_start);

CREATE INDEX scheduled_job_runs_job_idx
    ON scheduled_job_runs(job_id)
    WHERE job_id IS NOT NULL;

ALTER TABLE scheduled_job_runs ENABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS worker_scheduled_job_runs ON scheduled_job_runs;
CREATE POLICY worker_scheduled_job_runs ON scheduled_job_runs
    TO novotron_worker
    USING (true)
    WITH CHECK (true);

ALTER FUNCTION ensure_event_partition(date) SECURITY DEFINER;
REVOKE ALL ON FUNCTION ensure_event_partition(date) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION ensure_event_partition(date) TO novotron_app;

CREATE OR REPLACE FUNCTION enqueue_scheduled_job_run(
    p_job_key text,
    p_scope_key text,
    p_window_start timestamptz,
    p_window_end timestamptz,
    p_org_id uuid,
    p_outlet_id uuid,
    p_job_kind text,
    p_payload jsonb,
    p_run_after timestamptz DEFAULT now()
)
RETURNS bigint
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public
AS $$
DECLARE
    inserted_run_id bigint;
    new_job_id bigint;
BEGIN
    INSERT INTO scheduled_job_runs (
        job_key,
        scope_key,
        window_start,
        window_end,
        org_id,
        outlet_id,
        job_kind,
        payload
    )
    VALUES (
        p_job_key,
        p_scope_key,
        p_window_start,
        p_window_end,
        p_org_id,
        p_outlet_id,
        p_job_kind,
        p_payload
    )
    ON CONFLICT (job_key, scope_key, window_start) DO NOTHING
    RETURNING id INTO inserted_run_id;

    IF inserted_run_id IS NULL THEN
        RETURN NULL;
    END IF;

    INSERT INTO jobs (org_id, kind, payload, run_after)
    VALUES (p_org_id, p_job_kind, p_payload, p_run_after)
    RETURNING id INTO new_job_id;

    UPDATE scheduled_job_runs sjr
    SET job_id = new_job_id
    WHERE sjr.id = inserted_run_id;

    RETURN new_job_id;
END;
$$;

CREATE OR REPLACE FUNCTION enqueue_due_scheduled_jobs_for_org(reference_ts timestamptz DEFAULT now(), target_org_id uuid DEFAULT NULL)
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
    next_month_date date := (date_trunc('month', COALESCE(reference_ts, now()) AT TIME ZONE 'UTC') + INTERVAL '1 month')::date;
    next_month_start timestamptz := ((date_trunc('month', COALESCE(reference_ts, now()) AT TIME ZONE 'UTC') + INTERVAL '1 month')::timestamp AT TIME ZONE 'UTC');
    org_record record;
    outlet_record record;
    scheduled_id bigint;
BEGIN
    IF target_org_id IS NULL THEN
        scheduled_id := enqueue_scheduled_job_run(
            'maintenance.ensure_event_partition.monthly',
            'global',
            next_month_start,
            next_month_start + INTERVAL '1 month',
            NULL,
            NULL,
            'maintenance.ensure_event_partition',
            jsonb_build_object('month_start', next_month_date::text),
            reference_utc
        );
        IF scheduled_id IS NOT NULL THEN
            job_key := 'maintenance.ensure_event_partition.monthly';
            scope_key := 'global';
            window_start := next_month_start;
            job_kind := 'maintenance.ensure_event_partition';
            job_id := scheduled_id;
            RETURN NEXT;
        END IF;

        scheduled_id := enqueue_scheduled_job_run(
            'backup.trigger.daily',
            'global',
            previous_day_start,
            day_start,
            NULL,
            NULL,
            'backup.trigger',
            jsonb_build_object('date', previous_day_start::date::text),
            reference_utc
        );
        IF scheduled_id IS NOT NULL THEN
            job_key := 'backup.trigger.daily';
            scope_key := 'global';
            window_start := previous_day_start;
            job_kind := 'backup.trigger';
            job_id := scheduled_id;
            RETURN NEXT;
        END IF;
    END IF;

    FOR org_record IN
        SELECT id
        FROM organizations
        WHERE target_org_id IS NULL
           OR id = target_org_id
        ORDER BY id
    LOOP
        scheduled_id := enqueue_scheduled_job_run(
            'rules.compute_baselines.daily',
            'org:' || org_record.id::text,
            previous_day_start,
            day_start,
            org_record.id,
            NULL,
            'rules.compute_baselines',
            jsonb_build_object('org_id', org_record.id::text, 'as_of', day_start),
            reference_utc
        );
        IF scheduled_id IS NOT NULL THEN
            job_key := 'rules.compute_baselines.daily';
            scope_key := 'org:' || org_record.id::text;
            window_start := previous_day_start;
            job_kind := 'rules.compute_baselines';
            job_id := scheduled_id;
            RETURN NEXT;
        END IF;

        scheduled_id := enqueue_scheduled_job_run(
            'rules.review_precision.daily',
            'org:' || org_record.id::text,
            previous_day_start,
            day_start,
            org_record.id,
            NULL,
            'rules.review_precision',
            jsonb_build_object('org_id', org_record.id::text, 'as_of', day_start),
            reference_utc
        );
        IF scheduled_id IS NOT NULL THEN
            job_key := 'rules.review_precision.daily';
            scope_key := 'org:' || org_record.id::text;
            window_start := previous_day_start;
            job_kind := 'rules.review_precision';
            job_id := scheduled_id;
            RETURN NEXT;
        END IF;

        FOR outlet_record IN
            SELECT id
            FROM outlets
            WHERE org_id = org_record.id
            ORDER BY id
        LOOP
            scheduled_id := enqueue_scheduled_job_run(
                'stock.review_variance.daily',
                'outlet:' || outlet_record.id::text,
                previous_day_start,
                day_start,
                org_record.id,
                outlet_record.id,
                'stock.review_variance',
                jsonb_build_object(
                    'org_id', org_record.id::text,
                    'outlet_id', outlet_record.id::text,
                    'from', previous_day_start,
                    'to', day_start
                ),
                reference_utc
            );
            IF scheduled_id IS NOT NULL THEN
                job_key := 'stock.review_variance.daily';
                scope_key := 'outlet:' || outlet_record.id::text;
                window_start := previous_day_start;
                job_kind := 'stock.review_variance';
                job_id := scheduled_id;
                RETURN NEXT;
            END IF;

            scheduled_id := enqueue_scheduled_job_run(
                'digest.snapshot_daily.daily',
                'outlet:' || outlet_record.id::text,
                previous_day_start,
                day_start,
                org_record.id,
                outlet_record.id,
                'digest.snapshot_daily',
                jsonb_build_object(
                    'org_id', org_record.id::text,
                    'outlet_id', outlet_record.id::text,
                    'date', previous_day_start::date::text
                ),
                reference_utc
            );
            IF scheduled_id IS NOT NULL THEN
                job_key := 'digest.snapshot_daily.daily';
                scope_key := 'outlet:' || outlet_record.id::text;
                window_start := previous_day_start;
                job_kind := 'digest.snapshot_daily';
                job_id := scheduled_id;
                RETURN NEXT;
            END IF;
        END LOOP;
    END LOOP;
END;
$$;

CREATE OR REPLACE FUNCTION enqueue_due_scheduled_jobs(reference_ts timestamptz DEFAULT now())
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
    FROM enqueue_due_scheduled_jobs_for_org(reference_ts, NULL)
$$;

REVOKE ALL ON FUNCTION enqueue_scheduled_job_run(
    text,
    text,
    timestamptz,
    timestamptz,
    uuid,
    uuid,
    text,
    jsonb,
    timestamptz
) FROM PUBLIC;
REVOKE ALL ON FUNCTION enqueue_due_scheduled_jobs_for_org(timestamptz, uuid) FROM PUBLIC;
REVOKE ALL ON FUNCTION enqueue_due_scheduled_jobs(timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION enqueue_due_scheduled_jobs_for_org(timestamptz, uuid) TO novotron_worker;
GRANT EXECUTE ON FUNCTION enqueue_due_scheduled_jobs(timestamptz) TO novotron_worker;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
REVOKE EXECUTE ON FUNCTION enqueue_due_scheduled_jobs(timestamptz) FROM novotron_worker;
DROP FUNCTION IF EXISTS enqueue_due_scheduled_jobs(timestamptz);
DROP FUNCTION IF EXISTS enqueue_due_scheduled_jobs_for_org(timestamptz, uuid);
DROP FUNCTION IF EXISTS enqueue_scheduled_job_run(
    text,
    text,
    timestamptz,
    timestamptz,
    uuid,
    uuid,
    text,
    jsonb,
    timestamptz
);

REVOKE EXECUTE ON FUNCTION ensure_event_partition(date) FROM novotron_app;
GRANT EXECUTE ON FUNCTION ensure_event_partition(date) TO PUBLIC;
ALTER FUNCTION ensure_event_partition(date) SECURITY INVOKER;

DROP POLICY IF EXISTS worker_scheduled_job_runs ON scheduled_job_runs;
DROP TABLE IF EXISTS scheduled_job_runs;
-- +goose StatementEnd
