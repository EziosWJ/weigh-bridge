-- +goose Up
-- WeCom long-connection callbacks expose only chatid, never the group name.
-- The admin-maintained local chat name makes recent chats readable while the
-- chatid remains the effective delivery key.
ALTER TABLE wb_wecom_chat_hint
    ADD COLUMN name VARCHAR(120) NOT NULL DEFAULT '';

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'WeCom chat names require restoring the pre-upgrade database backup'; END $$;
-- +goose StatementEnd
