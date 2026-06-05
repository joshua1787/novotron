-- +goose Up
-- +goose StatementBegin
CREATE TABLE events (
    event_id uuid NOT NULL DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    device_id uuid NOT NULL,
    staff_id uuid,
    local_seq bigint NOT NULL CHECK (local_seq > 0),
    server_seq bigserial NOT NULL,
    client_ts timestamptz NOT NULL,
    server_seq_ts timestamptz NOT NULL DEFAULT now(),
    type text NOT NULL CHECK (type <> ''),
    schema_version integer NOT NULL CHECK (schema_version > 0),
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    bill_id uuid,
    CONSTRAINT events_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT events_device_fk
        FOREIGN KEY (org_id, device_id)
        REFERENCES devices(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT events_staff_fk
        FOREIGN KEY (org_id, staff_id)
        REFERENCES staff(org_id, id)
        ON DELETE RESTRICT
) PARTITION BY RANGE (server_seq_ts);

CREATE TABLE event_idempotency_keys (
    device_id uuid NOT NULL,
    local_seq bigint NOT NULL CHECK (local_seq > 0),
    event_id uuid NOT NULL,
    org_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, local_seq),
    UNIQUE (event_id),
    CONSTRAINT event_idempotency_keys_device_fk
        FOREIGN KEY (org_id, device_id)
        REFERENCES devices(org_id, id)
        ON DELETE RESTRICT
);

CREATE OR REPLACE FUNCTION ensure_event_partition(month_start date)
RETURNS name
LANGUAGE plpgsql
AS $$
DECLARE
    partition_month date := date_trunc('month', month_start)::date;
    partition_start timestamptz := partition_month::timestamp AT TIME ZONE 'UTC';
    partition_end timestamptz := (partition_month + INTERVAL '1 month')::timestamp AT TIME ZONE 'UTC';
    partition_name name := ('events_' || to_char(partition_month, 'YYYY_MM'))::name;
BEGIN
    EXECUTE format(
        'CREATE TABLE IF NOT EXISTS %I PARTITION OF events FOR VALUES FROM (%L) TO (%L)',
        partition_name,
        partition_start,
        partition_end
    );

    RETURN partition_name;
END;
$$;

CREATE OR REPLACE FUNCTION record_event_idempotency_key()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO event_idempotency_keys (device_id, local_seq, event_id, org_id)
    VALUES (NEW.device_id, NEW.local_seq, NEW.event_id, NEW.org_id);

    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION reject_event_mutation()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION 'events are append-only';
END;
$$;

CREATE TRIGGER events_record_idempotency_key
BEFORE INSERT ON events
FOR EACH ROW
EXECUTE FUNCTION record_event_idempotency_key();

CREATE TRIGGER events_reject_update
BEFORE UPDATE ON events
FOR EACH ROW
EXECUTE FUNCTION reject_event_mutation();

CREATE TRIGGER events_reject_delete
BEFORE DELETE ON events
FOR EACH ROW
EXECUTE FUNCTION reject_event_mutation();

SELECT ensure_event_partition(CURRENT_DATE);
SELECT ensure_event_partition((CURRENT_DATE + INTERVAL '1 month')::date);

CREATE INDEX events_org_outlet_server_seq_idx ON events(org_id, outlet_id, server_seq);
CREATE INDEX events_bill_id_idx ON events(bill_id) WHERE bill_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS events CASCADE;
DROP TABLE IF EXISTS event_idempotency_keys;
DROP FUNCTION IF EXISTS reject_event_mutation();
DROP FUNCTION IF EXISTS record_event_idempotency_key();
DROP FUNCTION IF EXISTS ensure_event_partition(date);
-- +goose StatementEnd
