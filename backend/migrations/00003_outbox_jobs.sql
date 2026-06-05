-- +goose Up
-- +goose StatementBegin
CREATE TABLE outbox (
    id bigserial PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    topic text NOT NULL CHECK (topic <> ''),
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz
);

CREATE TABLE jobs (
    id bigserial PRIMARY KEY,
    org_id uuid REFERENCES organizations(id) ON DELETE RESTRICT,
    kind text NOT NULL CHECK (kind <> ''),
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    run_after timestamptz NOT NULL DEFAULT now(),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    max_attempts integer NOT NULL DEFAULT 20 CHECK (max_attempts > 0),
    locked_at timestamptz,
    locked_by text,
    status text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'DONE', 'DEAD')),
    last_error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT jobs_attempts_within_max_chk CHECK (attempts <= max_attempts)
);

CREATE INDEX outbox_org_created_idx ON outbox(org_id, created_at);
CREATE INDEX outbox_unpublished_idx ON outbox(created_at, id)
    WHERE published_at IS NULL;
CREATE INDEX jobs_polling_idx ON jobs(status, run_after, id)
    WHERE status = 'PENDING';
CREATE INDEX jobs_org_status_idx ON jobs(org_id, status, run_after);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS outbox;
-- +goose StatementEnd
