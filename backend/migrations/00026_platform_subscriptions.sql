-- +goose Up
-- +goose StatementBegin
CREATE TABLE platform_subscriptions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    plan_code text NOT NULL CHECK (plan_code <> ''),
    status text NOT NULL CHECK (status IN ('ACTIVE', 'PAST_DUE', 'CANCELED')),
    provider text NOT NULL CHECK (provider <> ''),
    provider_subscription_id text NOT NULL CHECK (provider_subscription_id <> ''),
    current_period_start timestamptz NOT NULL,
    current_period_end timestamptz NOT NULL,
    grace_until timestamptz,
    latest_payment_at timestamptz,
    last_failure_at timestamptz,
    failure_count integer NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, outlet_id),
    UNIQUE (provider, provider_subscription_id),
    CONSTRAINT platform_subscriptions_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT platform_subscriptions_period_order_chk
        CHECK (current_period_end > current_period_start),
    CONSTRAINT platform_subscriptions_grace_chk
        CHECK (grace_until IS NULL OR grace_until >= last_failure_at)
);

CREATE TABLE platform_subscription_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    provider text NOT NULL CHECK (provider <> ''),
    provider_event_id text NOT NULL CHECK (provider_event_id <> ''),
    provider_subscription_id text NOT NULL CHECK (provider_subscription_id <> ''),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    event_type text NOT NULL CHECK (event_type <> ''),
    status_after text NOT NULL CHECK (status_after IN ('ACTIVE', 'PAST_DUE', 'CANCELED')),
    payload jsonb NOT NULL,
    occurred_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_event_id),
    CONSTRAINT platform_subscription_events_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT
);

CREATE INDEX platform_subscriptions_org_status_idx
    ON platform_subscriptions(org_id, status, grace_until);

CREATE INDEX platform_subscription_events_subscription_idx
    ON platform_subscription_events(provider, provider_subscription_id, occurred_at DESC);

GRANT SELECT, INSERT, UPDATE ON
    platform_subscriptions,
    platform_subscription_events
TO novotron_app;
-- Intentionally no row-level security: these are platform billing records, not tenant data.
-- Every application query must still filter by authenticated org_id when exposing status.
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
REVOKE SELECT, INSERT, UPDATE ON
    platform_subscriptions,
    platform_subscription_events
FROM novotron_app;

DROP TABLE IF EXISTS platform_subscription_events;
DROP TABLE IF EXISTS platform_subscriptions;
-- +goose StatementEnd
