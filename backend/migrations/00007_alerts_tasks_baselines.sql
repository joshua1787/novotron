-- +goose Up
-- +goose StatementBegin
ALTER TABLE event_idempotency_keys
    ADD CONSTRAINT event_idempotency_keys_org_event_unique
    UNIQUE (org_id, event_id);

CREATE TABLE baselines (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    staff_id uuid,
    metric text NOT NULL CHECK (metric <> ''),
    shift_type text,
    "window" text NOT NULL CHECK ("window" <> ''),
    mean numeric(18, 6) NOT NULL,
    stddev numeric(18, 6) NOT NULL CHECK (stddev >= 0),
    sample_size integer NOT NULL CHECK (sample_size >= 0),
    computed_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    CONSTRAINT baselines_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT baselines_staff_fk
        FOREIGN KEY (org_id, staff_id)
        REFERENCES staff(org_id, id)
        ON DELETE RESTRICT
);

CREATE TABLE alerts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    rule_key text NOT NULL CHECK (rule_key <> ''),
    severity text NOT NULL CHECK (severity <> ''),
    staff_id uuid,
    shift_session_id uuid,
    summary_text text,
    evidence jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(evidence) = 'object'),
    status text NOT NULL DEFAULT 'NEW' CHECK (status IN ('NEW', 'USEFUL', 'FALSE_ALARM', 'RESOLVED', 'NEEDS_FOLLOWUP')),
    created_at timestamptz NOT NULL DEFAULT now(),
    reviewed_at timestamptz,
    reviewed_by uuid,
    UNIQUE (org_id, id),
    CONSTRAINT alerts_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT alerts_staff_fk
        FOREIGN KEY (org_id, staff_id)
        REFERENCES staff(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT alerts_reviewed_by_fk
        FOREIGN KEY (org_id, reviewed_by)
        REFERENCES users(org_id, id)
        ON DELETE RESTRICT
);

CREATE TABLE alert_evidence_events (
    alert_id uuid NOT NULL,
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    event_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (alert_id, event_id),
    CONSTRAINT alert_evidence_events_alert_fk
        FOREIGN KEY (org_id, alert_id)
        REFERENCES alerts(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT alert_evidence_events_event_fk
        FOREIGN KEY (org_id, event_id)
        REFERENCES event_idempotency_keys(org_id, event_id)
        ON DELETE RESTRICT
);

CREATE TABLE tasks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    alert_id uuid,
    assignee_staff_id uuid NOT NULL,
    title text NOT NULL CHECK (title <> ''),
    detail text NOT NULL CHECK (detail <> ''),
    status text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'DONE', 'CANCELLED')),
    due_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    UNIQUE (org_id, id),
    CONSTRAINT tasks_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT tasks_alert_fk
        FOREIGN KEY (org_id, alert_id)
        REFERENCES alerts(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT tasks_assignee_staff_fk
        FOREIGN KEY (org_id, assignee_staff_id)
        REFERENCES staff(org_id, id)
        ON DELETE RESTRICT
);

CREATE INDEX baselines_org_outlet_metric_idx ON baselines(org_id, outlet_id, metric, computed_at);
CREATE INDEX baselines_staff_idx ON baselines(org_id, staff_id) WHERE staff_id IS NOT NULL;
CREATE INDEX alerts_org_outlet_status_created_idx ON alerts(org_id, outlet_id, status, created_at);
CREATE INDEX alerts_rule_key_idx ON alerts(org_id, rule_key, created_at);
CREATE INDEX alerts_staff_idx ON alerts(org_id, staff_id) WHERE staff_id IS NOT NULL;
CREATE INDEX alert_evidence_events_org_event_idx ON alert_evidence_events(org_id, event_id);
CREATE INDEX tasks_org_outlet_status_due_idx ON tasks(org_id, outlet_id, status, due_at);
CREATE INDEX tasks_assignee_status_idx ON tasks(org_id, assignee_staff_id, status);
CREATE INDEX tasks_alert_idx ON tasks(org_id, alert_id) WHERE alert_id IS NOT NULL;

GRANT SELECT, INSERT, UPDATE, DELETE ON
    baselines,
    alerts,
    alert_evidence_events,
    tasks
TO novotron_app;

DO $$
DECLARE
    tenant_table text;
    tenant_tables text[] := ARRAY[
        'baselines',
        'alerts',
        'alert_evidence_events',
        'tasks'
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
        'baselines',
        'alerts',
        'alert_evidence_events',
        'tasks'
    ];
BEGIN
    FOREACH tenant_table IN ARRAY tenant_tables LOOP
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', tenant_table);
        EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', tenant_table);
    END LOOP;
END;
$$;

REVOKE SELECT, INSERT, UPDATE, DELETE ON
    baselines,
    alerts,
    alert_evidence_events,
    tasks
FROM novotron_app;

DROP TABLE IF EXISTS tasks;
DROP TABLE IF EXISTS alert_evidence_events;
DROP TABLE IF EXISTS alerts;
DROP TABLE IF EXISTS baselines;

ALTER TABLE event_idempotency_keys
    DROP CONSTRAINT IF EXISTS event_idempotency_keys_org_event_unique;
-- +goose StatementEnd
