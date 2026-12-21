-- +goose Up
-- Additional concise text templates between simple and detailed. The column is
-- widened because simple-material-party exceeds the original VARCHAR(20).
ALTER TABLE wb_wecom_bot_config
    DROP CONSTRAINT ck_wb_wecom_bot_config_text_template,
    ALTER COLUMN text_template TYPE VARCHAR(32);

ALTER TABLE wb_wecom_bot_config
    ADD CONSTRAINT ck_wb_wecom_bot_config_text_template
        CHECK (text_template IN ('detailed', 'simple', 'simple-material', 'simple-material-party'));

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'Additional WeCom text templates require restoring the pre-upgrade database backup'; END $$;
-- +goose StatementEnd
