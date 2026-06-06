-- +goose Up
-- +goose StatementBegin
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
    reference_utc_ts timestamp := COALESCE(reference_ts, now()) AT TIME ZONE 'UTC';
    quarter_start timestamptz := (
        date_trunc('hour', reference_utc_ts)
        + (floor(date_part('minute', reference_utc_ts) / 15)::integer * INTERVAL '15 minutes')
    ) AT TIME ZONE 'UTC';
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

            scheduled_id := enqueue_scheduled_job_run(
                'sync_health.check.quarter_hour',
                'outlet:' || outlet_record.id::text,
                quarter_start,
                quarter_start + INTERVAL '15 minutes',
                org_record.id,
                outlet_record.id,
                'sync_health.check',
                jsonb_build_object(
                    'org_id', org_record.id::text,
                    'outlet_id', outlet_record.id::text,
                    'reference_ts', reference_utc
                ),
                reference_utc
            );
            IF scheduled_id IS NOT NULL THEN
                job_key := 'sync_health.check.quarter_hour';
                scope_key := 'outlet:' || outlet_record.id::text;
                window_start := quarter_start;
                job_kind := 'sync_health.check';
                job_id := scheduled_id;
                RETURN NEXT;
            END IF;
        END LOOP;
    END LOOP;
END;
$$;

REVOKE ALL ON FUNCTION enqueue_due_scheduled_jobs_for_org(timestamptz, uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION enqueue_due_scheduled_jobs_for_org(timestamptz, uuid) TO novotron_worker;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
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

REVOKE ALL ON FUNCTION enqueue_due_scheduled_jobs_for_org(timestamptz, uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION enqueue_due_scheduled_jobs_for_org(timestamptz, uuid) TO novotron_worker;
-- +goose StatementEnd
