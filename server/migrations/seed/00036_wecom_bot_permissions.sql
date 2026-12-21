-- +goose Up
-- WeCom bot configuration permissions. The visible page entry is added by the
-- Web local-management navigation; only ADMIN may change the bot settings.
INSERT INTO sys_menu (parent_id, menu_name, menu_type, permission_code, sort_order, visible, status, is_builtin)
VALUES
    (0, '企业微信机器人查看', 'MENU', 'weighing:wecom:view', 104, 0, 1, 1),
    (0, '企业微信机器人维护', 'MENU', 'weighing:wecom:manage', 105, 0, 1, 1)
ON CONFLICT (permission_code) DO NOTHING;

INSERT INTO sys_role_menu (role_id, menu_id)
SELECT r.id, m.id
FROM sys_role r
CROSS JOIN sys_menu m
WHERE r.deleted = 0
  AND m.deleted = 0
  AND r.role_code IN ('ADMIN', 'WEIGHING_OPERATOR')
  AND m.permission_code IN ('weighing:wecom:view', 'weighing:wecom:manage')
  AND (r.role_code = 'ADMIN' OR m.permission_code = 'weighing:wecom:view')
ON CONFLICT (role_id, menu_id) DO NOTHING;

-- +goose Down
DELETE FROM sys_role_menu WHERE menu_id IN (SELECT id FROM sys_menu WHERE permission_code IN ('weighing:wecom:view', 'weighing:wecom:manage'));
DELETE FROM sys_menu WHERE permission_code IN ('weighing:wecom:view', 'weighing:wecom:manage') AND is_builtin = 1;
