-- +goose Up
-- +goose StatementBegin
CREATE TABLE outbox_dispatches (
    id bigserial PRIMARY KEY,
    outbox_id bigint NOT NULL REFERENCES outbox(id) ON DELETE RESTRICT,
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    topic text NOT NULL CHECK (topic <> ''),
    job_kind text NOT NULL CHECK (job_kind <> ''),
    job_payload jsonb NOT NULL CHECK (jsonb_typeof(job_payload) = 'object'),
    job_id bigint REFERENCES jobs(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (outbox_id)
);

CREATE INDEX outbox_dispatches_org_created_idx
    ON outbox_dispatches(org_id, created_at);
CREATE INDEX outbox_dispatches_job_idx
    ON outbox_dispatches(job_id)
    WHERE job_id IS NOT NULL;

CREATE TABLE job_dead_letters (
    id bigserial PRIMARY KEY,
    job_id bigint NOT NULL REFERENCES jobs(id) ON DELETE RESTRICT,
    org_id uuid REFERENCES organizations(id) ON DELETE RESTRICT,
    kind text NOT NULL CHECK (kind <> ''),
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    attempts integer NOT NULL CHECK (attempts >= 0),
    max_attempts integer NOT NULL CHECK (max_attempts > 0),
    last_error text NOT NULL CHECK (last_error <> ''),
    failed_at timestamptz NOT NULL DEFAULT now(),
    alerted_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (job_id)
);

CREATE INDEX job_dead_letters_org_created_idx
    ON job_dead_letters(org_id, created_at)
    WHERE org_id IS NOT NULL;

CREATE OR REPLACE FUNCTION enqueue_unpublished_alert_outbox(p_limit integer DEFAULT 100)
RETURNS TABLE (
    outbox_id bigint,
    job_id bigint,
    topic text
)
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public
AS $$
DECLARE
    outbox_record record;
    inserted_dispatch_id bigint;
    inserted_job_id bigint;
    dispatch_payload jsonb;
BEGIN
    FOR outbox_record IN
        SELECT o.id, o.org_id, o.topic
        FROM outbox AS o
        WHERE o.published_at IS NULL
          AND o.topic IN ('post_payment_edit', 'cash_variance')
        ORDER BY o.created_at, o.id
        FOR UPDATE SKIP LOCKED
        LIMIT GREATEST(COALESCE(p_limit, 100), 0)
    LOOP
        dispatch_payload := jsonb_build_object(
            'org_id', outbox_record.org_id::text,
            'outbox_id', outbox_record.id,
            'topic', outbox_record.topic
        );

        INSERT INTO outbox_dispatches (
            outbox_id,
            org_id,
            topic,
            job_kind,
            job_payload
        )
        VALUES (
            outbox_record.id,
            outbox_record.org_id,
            outbox_record.topic,
            'alerts.generate',
            dispatch_payload
        )
        ON CONFLICT ON CONSTRAINT outbox_dispatches_outbox_id_key DO NOTHING
        RETURNING id INTO inserted_dispatch_id;

        IF inserted_dispatch_id IS NULL THEN
            CONTINUE;
        END IF;

        INSERT INTO jobs (org_id, kind, payload)
        VALUES (outbox_record.org_id, 'alerts.generate', dispatch_payload)
        RETURNING id INTO inserted_job_id;

        UPDATE outbox_dispatches
        SET job_id = inserted_job_id
        WHERE id = inserted_dispatch_id;

        outbox_id := outbox_record.id;
        job_id := inserted_job_id;
        topic := outbox_record.topic;
        RETURN NEXT;
    END LOOP;
END;
$$;

CREATE OR REPLACE FUNCTION record_job_dead_letter(
    p_job_id bigint,
    p_failed_at timestamptz DEFAULT now()
)
RETURNS bigint
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public
AS $$
DECLARE
    dead_letter_id bigint;
BEGIN
    INSERT INTO job_dead_letters (
        job_id,
        org_id,
        kind,
        payload,
        attempts,
        max_attempts,
        last_error,
        failed_at,
        alerted_at
    )
    SELECT
        id,
        org_id,
        kind,
        payload,
        attempts,
        max_attempts,
        COALESCE(NULLIF(last_error, ''), 'job moved to DEAD'),
        COALESCE(p_failed_at, now()),
        COALESCE(p_failed_at, now())
    FROM jobs
    WHERE id = p_job_id
      AND status = 'DEAD'
    ON CONFLICT (job_id) DO UPDATE SET
        attempts = EXCLUDED.attempts,
        max_attempts = EXCLUDED.max_attempts,
        last_error = EXCLUDED.last_error,
        failed_at = EXCLUDED.failed_at
    RETURNING id INTO dead_letter_id;

    IF dead_letter_id IS NULL THEN
        RAISE EXCEPTION 'job % is not DEAD or does not exist', p_job_id;
    END IF;

    RETURN dead_letter_id;
END;
$$;

REVOKE ALL ON FUNCTION enqueue_unpublished_alert_outbox(integer) FROM PUBLIC;
REVOKE ALL ON FUNCTION record_job_dead_letter(bigint, timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION enqueue_unpublished_alert_outbox(integer) TO novotron_worker;
GRANT EXECUTE ON FUNCTION record_job_dead_letter(bigint, timestamptz) TO novotron_worker;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
REVOKE EXECUTE ON FUNCTION record_job_dead_letter(bigint, timestamptz) FROM novotron_worker;
REVOKE EXECUTE ON FUNCTION enqueue_unpublished_alert_outbox(integer) FROM novotron_worker;

DROP FUNCTION IF EXISTS record_job_dead_letter(bigint, timestamptz);
DROP FUNCTION IF EXISTS enqueue_unpublished_alert_outbox(integer);

DROP TABLE IF EXISTS job_dead_letters;
DROP TABLE IF EXISTS outbox_dispatches;
-- +goose StatementEnd
