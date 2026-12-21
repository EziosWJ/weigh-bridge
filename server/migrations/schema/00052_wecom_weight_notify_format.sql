-- +goose Up
-- Per-bot presentation choice for first/second weigh notifications. The final
-- printed ticket image is always sent and is not controlled by this value.
ALTER TABLE wb_wecom_bot_config
    ADD COLUMN weight_notify_format VARCHAR(20) NOT NULL DEFAULT 'image',
    ADD CONSTRAINT ck_wb_wecom_bot_config_weight_notify_format
        CHECK (weight_notify_format IN ('image', 'text'));

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'WeCom notification format configuration requires restoring the pre-upgrade database backup'; END $$;
-- +goose StatementEnd
