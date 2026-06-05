-- +goose Up
-- +goose StatementBegin
CREATE UNIQUE INDEX stock_events_unique_ref_idx
    ON stock_events (org_id, type, ingredient_id, ref)
    WHERE ref IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS stock_events_unique_ref_idx;
-- +goose StatementEnd
