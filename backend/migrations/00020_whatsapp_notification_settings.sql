-- +goose Up
-- +goose StatementBegin
ALTER TABLE notification_deliveries
    DROP CONSTRAINT IF EXISTS notification_deliveries_channel_check;
ALTER TABLE notification_deliveries
    ADD CONSTRAINT notification_deliveries_channel_check
    CHECK (channel IN ('NTFY', 'EMAIL', 'WHATSAPP'));

CREATE TABLE org_notification_settings (
    org_id uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE RESTRICT,
    whatsapp_enabled boolean NOT NULL DEFAULT false,
    whatsapp_target text,
    whatsapp_daily_cap integer NOT NULL DEFAULT 20 CHECK (whatsapp_daily_cap > 0),
    whatsapp_window_cap integer NOT NULL DEFAULT 5 CHECK (whatsapp_window_cap > 0),
    whatsapp_window_seconds integer NOT NULL DEFAULT 3600 CHECK (whatsapp_window_seconds > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT org_notification_settings_whatsapp_target_chk
        CHECK (NOT whatsapp_enabled OR COALESCE(NULLIF(whatsapp_target, ''), '') <> '')
);

GRANT SELECT, INSERT, UPDATE, DELETE ON org_notification_settings TO novotron_app;

ALTER TABLE org_notification_settings ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation ON org_notification_settings;
CREATE POLICY tenant_isolation ON org_notification_settings
    USING (org_id = current_setting('app.current_org', true)::uuid)
    WITH CHECK (org_id = current_setting('app.current_org', true)::uuid);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP POLICY IF EXISTS tenant_isolation ON org_notification_settings;
ALTER TABLE org_notification_settings DISABLE ROW LEVEL SECURITY;

REVOKE SELECT, INSERT, UPDATE, DELETE ON org_notification_settings FROM novotron_app;
DROP TABLE IF EXISTS org_notification_settings;

ALTER TABLE notification_deliveries
    DROP CONSTRAINT IF EXISTS notification_deliveries_channel_check;
ALTER TABLE notification_deliveries
    ADD CONSTRAINT notification_deliveries_channel_check
    CHECK (channel IN ('NTFY', 'EMAIL'));
-- +goose StatementEnd
