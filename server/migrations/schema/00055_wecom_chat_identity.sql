-- +goose Up
-- WeCom bot callbacks expose only chatid and never the group name. Local
-- free-form aliases were misleading, so remove them and identify groups by
-- their real chatid plus an on-demand test verification code sent to the chat.
ALTER TABLE wb_wecom_chat_hint DROP COLUMN name;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'WeCom chat state migrations require restoring the pre-upgrade database backup'; END $$;
-- +goose StatementEnd
