-- +goose Up
-- +goose StatementBegin
ALTER TABLE alerts
    ADD COLUMN review_note text;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE alerts
    DROP COLUMN IF EXISTS review_note;
-- +goose StatementEnd
