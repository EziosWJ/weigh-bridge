-- +goose Up
-- Custom text notification template. text_template keeps the selected preset
-- id or 'custom'; text_template_custom stores the editable template source so
-- switching back to a preset preserves the draft for later use.
ALTER TABLE wb_wecom_bot_config
    ADD COLUMN text_template_custom TEXT NOT NULL DEFAULT '';

ALTER TABLE wb_wecom_bot_config
    DROP CONSTRAINT ck_wb_wecom_bot_config_text_template,
    ADD CONSTRAINT ck_wb_wecom_bot_config_text_template
        CHECK (text_template IN ('detailed', 'simple', 'simple-material', 'simple-material-party', 'custom')),
    ADD CONSTRAINT ck_wb_wecom_bot_config_text_template_custom
        CHECK (char_length(text_template_custom) <= 2000
               AND (text_template <> 'custom' OR btrim(text_template_custom) <> ''));

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'Custom WeCom text templates require restoring the pre-upgrade database backup'; END $$;
-- +goose StatementEnd
