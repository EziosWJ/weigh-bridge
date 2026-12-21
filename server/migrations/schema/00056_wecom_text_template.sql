-- +goose Up
-- Text notification template choice. weight_notify_format remains image/text;
-- when text is selected this picks between the detailed and one-line simple
-- templates. Image cards are unaffected.
ALTER TABLE wb_wecom_bot_config
    ADD COLUMN text_template VARCHAR(20) NOT NULL DEFAULT 'detailed',
    ADD CONSTRAINT ck_wb_wecom_bot_config_text_template
        CHECK (text_template IN ('detailed', 'simple'));

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'WeCom notification template configuration requires restoring the pre-upgrade database backup'; END $$;
-- +goose StatementEnd
