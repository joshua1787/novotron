-- +goose Up
-- +goose StatementBegin
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE organizations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    gstin text,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE outlets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    name text NOT NULL,
    address text NOT NULL,
    gstin text,
    place_of_supply text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id)
);

CREATE TABLE users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    role text NOT NULL CHECK (role IN ('OWNER', 'MANAGER', 'ADMIN')),
    email text,
    phone text,
    password_hash text NOT NULL,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'INACTIVE')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id)
);

CREATE TABLE staff (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    current_outlet_id uuid,
    role text NOT NULL,
    display_name text NOT NULL,
    pin_hash text NOT NULL,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'INACTIVE')),
    consent_given_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id),
    CONSTRAINT staff_current_outlet_fk
        FOREIGN KEY (org_id, current_outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT
);

CREATE TABLE staff_outlet_history (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    staff_id uuid NOT NULL,
    outlet_id uuid NOT NULL,
    from_ts timestamptz NOT NULL,
    to_ts timestamptz,
    CONSTRAINT staff_outlet_history_staff_fk
        FOREIGN KEY (org_id, staff_id)
        REFERENCES staff(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT staff_outlet_history_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT,
    CONSTRAINT staff_outlet_history_time_order_chk
        CHECK (to_ts IS NULL OR to_ts > from_ts)
);

CREATE TABLE devices (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    outlet_id uuid NOT NULL,
    public_key text NOT NULL,
    status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'REVOKED')),
    token_version integer NOT NULL DEFAULT 1 CHECK (token_version > 0),
    paired_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz,
    UNIQUE (org_id, id),
    CONSTRAINT devices_outlet_fk
        FOREIGN KEY (org_id, outlet_id)
        REFERENCES outlets(org_id, id)
        ON DELETE RESTRICT
);

CREATE INDEX outlets_org_id_idx ON outlets(org_id);
CREATE INDEX users_org_id_idx ON users(org_id);
CREATE INDEX staff_org_id_idx ON staff(org_id);
CREATE INDEX staff_current_outlet_idx ON staff(org_id, current_outlet_id)
    WHERE current_outlet_id IS NOT NULL;
CREATE INDEX staff_outlet_history_org_staff_idx ON staff_outlet_history(org_id, staff_id);
CREATE INDEX staff_outlet_history_org_outlet_idx ON staff_outlet_history(org_id, outlet_id);
CREATE INDEX devices_org_id_idx ON devices(org_id);
CREATE INDEX devices_org_outlet_idx ON devices(org_id, outlet_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS devices;
DROP TABLE IF EXISTS staff_outlet_history;
DROP TABLE IF EXISTS staff;
DROP TABLE IF EXISTS users;
DROP TABLE IF EXISTS outlets;
DROP TABLE IF EXISTS organizations;
-- +goose StatementEnd
