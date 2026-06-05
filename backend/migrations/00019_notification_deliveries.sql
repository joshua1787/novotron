-- +goose Up
-- +goose StatementBegin
CREATE TABLE notification_deliveries (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    channel text NOT NULL CHECK (channel IN ('NTFY', 'EMAIL')),
    kind text NOT NULL CHECK (kind IN ('ALERT', 'DIGEST')),
    target text NOT NULL CHECK (target <> ''),
    subject text NOT NULL CHECK (subject <> ''),
    body text NOT NULL CHECK (body <> ''),
    payload jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
    status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'SENT', 'FAILED')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error text,
    sent_at timestamptz,
    source_alert_id uuid,
    source_digest_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    CONSTRAINT notification_deliveries_alert_fk
        FOREIGN KEY (org_id, source_alert_id)
        REFERENCES alerts(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT notification_deliveries_digest_fk
        FOREIGN KEY (org_id, source_digest_id)
        REFERENCES daily_digests(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT notification_deliveries_source_chk
        CHECK (
            (kind = 'ALERT' AND source_alert_id IS NOT NULL AND source_digest_id IS NULL)
            OR
            (kind = 'DIGEST' AND source_digest_id IS NOT NULL AND source_alert_id IS NULL)
        )
);

CREATE UNIQUE INDEX notification_deliveries_alert_channel_uidx
    ON notification_deliveries(org_id, channel, source_alert_id)
    WHERE source_alert_id IS NOT NULL;
CREATE UNIQUE INDEX notification_deliveries_digest_channel_uidx
    ON notification_deliveries(org_id, channel, source_digest_id)
    WHERE source_digest_id IS NOT NULL;
CREATE INDEX notification_deliveries_status_idx
    ON notification_deliveries(org_id, status, created_at);

GRANT SELECT, INSERT, UPDATE, DELETE ON notification_deliveries TO novotron_app;

ALTER TABLE notification_deliveries ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON notification_deliveries;
CREATE POLICY tenant_isolation ON notification_deliveries
    USING (org_id = current_setting('app.current_org', true)::uuid)
    WITH CHECK (org_id = current_setting('app.current_org', true)::uuid);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP POLICY IF EXISTS tenant_isolation ON notification_deliveries;
ALTER TABLE notification_deliveries DISABLE ROW LEVEL SECURITY;

REVOKE SELECT, INSERT, UPDATE, DELETE ON notification_deliveries FROM novotron_app;

DROP TABLE IF EXISTS notification_deliveries;
-- +goose StatementEnd
