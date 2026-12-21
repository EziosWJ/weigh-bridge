-- +goose Up
-- Per-bot WeCom camera photo delivery policy:
--   all      -> send every captured photo (default, preserves existing behavior)
--   selected -> send only photos from the selected camera ids
--   none     -> send no camera photos; weight notice and final ticket still send
ALTER TABLE wb_wecom_bot_config
    ADD COLUMN photo_mode VARCHAR(20) NOT NULL DEFAULT 'all',
    ADD COLUMN photo_camera_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD CONSTRAINT ck_wb_wecom_bot_config_photo_mode
        CHECK (photo_mode IN ('all', 'selected', 'none')),
    ADD CONSTRAINT ck_wb_wecom_bot_config_photo_camera_ids
        CHECK (jsonb_typeof(photo_camera_ids) = 'array');

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'WeCom photo delivery configuration requires restoring the pre-upgrade database backup'; END $$;
-- +goose StatementEnd
