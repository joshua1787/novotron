-- +goose Up
-- +goose StatementBegin
ALTER TABLE audit_events
    ADD COLUMN actor_staff_id uuid,
    ADD COLUMN actor_device_id uuid,
    ADD CONSTRAINT audit_events_actor_staff_fk
        FOREIGN KEY (org_id, actor_staff_id)
        REFERENCES staff(org_id, id)
        ON DELETE RESTRICT,
    ADD CONSTRAINT audit_events_actor_device_fk
        FOREIGN KEY (org_id, actor_device_id)
        REFERENCES devices(org_id, id)
        ON DELETE RESTRICT;

CREATE INDEX audit_events_actor_staff_idx ON audit_events(org_id, actor_staff_id, created_at)
    WHERE actor_staff_id IS NOT NULL;

CREATE OR REPLACE FUNCTION audit_events_prevent_mutation()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF current_setting('app.audit_maintenance', true) = 'on' THEN
        IF TG_OP = 'DELETE' THEN
            RETURN OLD;
        END IF;
        RETURN NEW;
    END IF;

    RAISE EXCEPTION 'audit_events are append-only'
        USING ERRCODE = 'check_violation';
END;
$$;

DROP TRIGGER IF EXISTS audit_events_append_only ON audit_events;
CREATE TRIGGER audit_events_append_only
    BEFORE UPDATE OR DELETE ON audit_events
    FOR EACH ROW
    EXECUTE FUNCTION audit_events_prevent_mutation();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER IF EXISTS audit_events_append_only ON audit_events;
DROP FUNCTION IF EXISTS audit_events_prevent_mutation();
DROP INDEX IF EXISTS audit_events_actor_staff_idx;
ALTER TABLE audit_events
    DROP CONSTRAINT IF EXISTS audit_events_actor_device_fk,
    DROP CONSTRAINT IF EXISTS audit_events_actor_staff_fk,
    DROP COLUMN IF EXISTS actor_device_id,
    DROP COLUMN IF EXISTS actor_staff_id;
-- +goose StatementEnd
