# 厂端一键部署

适用于**已经安装过**的 weigh-bridge 厂端升级：本机执行 `task deploy`，自动完成增量构建、上传、数据库备份、待执行迁移、切换 release、重启服务和验证。首次装机仍按[本厂组件安装、升级与恢复](local-deployment.md)使用发布包和 `install.sh`。

Web 内嵌在 `weighbridge-server` 中，没有独立前端进程。更新 Web 与更新业务服务是同一条流程：重建 `weighbridge-server`，重启 `weighbridge-business.service`。

## 首次配置

忘记流程时先运行 `task deploy:help` 查看常用命令和说明。

在仓库根目录新增一个厂端配置（**推荐显式写 `SITE`**）：

```sh
task deploy:init SITE=fcc-04
```

按提示填写 SSH 主机/IP、端口、用户名、密码或私钥、部署目录。默认端口 `22`，默认目录 `/opt/fcc`。配置只保存在本机：

```text
.deploy/<厂端>.env      权限 0600
.deploy/                 权限 0700，已被 .gitignore 忽略
```

`task deploy:init` **只保存配置，不构建、不上传、不发布**。关于新增与修改：

- 不传 `SITE` 时，`task deploy:init` 默认按“新增厂端”流程先询问新厂端名称；
- 如果输入的名称在 `.deploy/` 下已存在，会明确提示“继续将修改现有配置”并要求确认，取消后可重新输入新名称；
- 只有显式运行 `task deploy:init SITE=<已有厂端>` 才直接进入修改流程并保留原字段作为默认值；
- 非交互（脚本/环境变量）模式必须显式指定 `SITE=<厂端>`。

仓库只保留 [site.env.example](../../deploy/site.env.example)，不含真实凭据。密码以明文保存在本机配置文件，通过 `SSH_ASKPASS` 传给 `ssh`，不会出现在命令行、上传包或部署日志；仍建议现场改用 SSH 密钥。

非交互初始化示例：

```sh
SITE=fcc-04 \
DEPLOY_HOST=10.126.126.2 \
DEPLOY_USER=fcc \
DEPLOY_PASSWORD='现场密码' \
DEPLOY_DIR=/opt/fcc \
task deploy:init
```

多个厂端配置并存时，日常命令必须带 `SITE=<厂端>`，避免部署到错误厂端。参数名 `SITE` 也兼容小写 `site=<厂端>`；厂端名称即 `.deploy/<厂端>.env` 的文件名，建议使用小写（如 `fcc-03`、`fcc-04`）。

## 日常命令

```sh
task deploy:help
task deploy:list
task deploy:config SITE=<厂端>
task deploy:check SITE=<厂端>
task deploy SITE=<厂端> COMPONENT=server
task deploy SITE=<厂端> COMPONENT=agent
task deploy SITE=<厂端> COMPONENT=all
task deploy:status SITE=<厂端>
task deploy:history SITE=<厂端>
task deploy:backup SITE=<厂端>
task deploy:rollback SITE=<厂端> [VERSION=<release>]
```

| 组件 | 更新内容 | 默认服务 |
| --- | --- | --- |
| `server` | `weighbridge-server`（内嵌 Web）、`weighbridge-migrate`、`weighbridge-serial-agent` | `weighbridge-business.service`，存在 serial unit 时一并纳入 |
| `agent` | `weighbridge-agent-printer` | `weighbridge-agent-printer.service` |
| `all` | Server + Agent | 以上两类服务 |

`COMPONENT` 省略时使用配置中的 `DEPLOY_COMPONENT`，默认 `all`。MediaMTX、host-collector 和不在 `current/bin` 下的自定义服务默认不处理。

## 部署流程

1. 远端只读预检：部署目录、`current`、unit、运行进程、数据库连接、Goose 版本、待执行迁移、磁盘空间、未决打印、活跃称重台和 `blocked.json`。
2. 本地增量构建：Web 输入未变化时复用 `server/internal/webui/dist`；否则执行 `npm run build` 和 `scripts/prepare-webui.mjs`。Go 使用构建缓存，只构建本次组件需要的二进制，目标平台为 linux/amd64。
3. 不运行测试；用户已完成测试。
4. 只上传摘要发生变化的二进制；Server 部署会同时上传完整迁移目录，用于校验历史文件未被改写。
5. 远端再次核对线上状态，防止构建期间环境变化。
6. 需要迁移时先停止相关服务并等待数据库空闲，再备份数据库、`configs/`、`agent/agent.env`、Agent `state/`、旧二进制和 migrations。
7. 数据库备份使用 `pg_dump -Fc`，并用 `pg_restore -l` 校验；需要还原演练时设置 `DEPLOY_VERIFY_RESTORE=true`。
8. 有新迁移时执行 `weighbridge-migrate up --kind all`；随后创建 `releases/<部署ID>`，从当前 release 复用未变化文件，原子切换 `current` 链接。
9. Server 部署若发现现场配置缺少 `wecom.secret_key`，会自动生成随机 32 字节密钥并写回 `config.<env>.yaml`；已有密钥、注释和其他配置保持不变。数据库中的企业微信机器人配置与目标群 chatid 随库保留，升级不会重置。
10. 启用并启动/重启相关服务，验证 `/health`、`/ready`、内嵌首页摘要、运行进程摘要和数据库版本。
10. 成功写入发布与备份记录；按 `DEPLOY_KEEP_RELEASES` 清理旧 release 和备份。

没有二进制变化且没有待执行迁移时，命令报告已是当前版本并跳过上传、备份和重启。

## 安全闸门

- 待执行迁移前，如果最近 24 小时存在 `initiated`／`unknown` 未决打印，或仍有活跃称重台会话，默认阻止部署。
- 核实现场无风险后可显式覆盖：`FORCE=true task deploy SITE=<厂端>`。
- 更早的历史未决打印只警告，不阻止部署。
- 数据库迁移历史与待部署文件不一致、历史 migration 被改写或删除时拒绝部署。
- 失败时若数据库版本未变化，恢复旧 release 并重启；若数据库已迁移或状态无法确认，写入 `.deployment/blocked.json` 并保留现场，禁止自动用旧库覆盖。

## 备份内容

默认备份目录：`<DEPLOY_DIR>/backups/<部署ID>/`

- `database.dump`：数据库自定义格式备份，已用 `pg_restore -l` 校验。
- `configs/`：现场配置，包括 `config.yaml`、`config.<env>.yaml`。
- `agent/agent.env` 和 `agent/state/`：Agent 连接、设备参数和本地账本。
- 旧 `bin/`、`migrations/` 和 `manifest.json`。
- `data/` 图片目录默认**不备份**；需要时设置 `DEPLOY_BACKUP_DATA=true`。
- 临时库还原演练默认关闭；设置 `DEPLOY_VERIFY_RESTORE=true` 开启，要求数据库账号有建库权限。

## 数据库与服务识别

- `DEPLOY_APP_ENV` 留空时，从 `weighbridge-business.service` 的 `Environment=APP_ENV=...` 识别；识别不到时按 `config.prod.yaml`／`config.dev.yaml` 选择，默认 `prod`。现场历史使用 `dev` 时不要强行改成 `prod`。
- `DEPLOY_DB_MODE=auto` 优先使用本机 `psql`／`pg_dump`／`pg_restore`，不可用时尝试 Docker 中的 PostgreSQL。可显式设为 `local` 或 `docker`；Docker 有多个容器时用 `DEPLOY_DB_CONTAINER` 指定。
- `DEPLOY_SYSTEMD=auto` 优先识别用户级 unit，其次系统级 unit。用户级服务依赖 `XDG_RUNTIME_DIR`、DBus 和 linger；现场已有服务应已配置。
- 健康检查地址默认从 `configs` 的 `http.address` 推导为 `http://127.0.0.1:<端口>`；也可用 `DEPLOY_HEALTH_URL` 指定。

## 回滚

```sh
task deploy:rollback SITE=<厂端>
task deploy:rollback SITE=<厂端> VERSION=20261215-101500-a1b2c3
```

回滚只切换 `current` 到旧 release 并重启服务，不恢复旧数据库。目标 release 的 `applied` 迁移版本必须与当前数据库完全一致，否则脚本拒绝。跨数据库版本的回退需要人工同时恢复匹配的数据库、配置、图片和账本。

## 故障排查

- `blocked.json`：先看 `task deploy:status` 和 staging 下的 `deploy.log`，核对备份与数据库版本，再决定人工恢复；不要删除标记后直接重试。
- 断线：先查 `task deploy:history` 和 `task deploy:status`，远端任务可能在独立单元中继续执行，避免重复发布。
- SSH 主机密钥：默认 `accept-new`，首次连接自动记录；需要严格校验时在配置中设置 `DEPLOY_STRICT_HOST_KEY=yes`。
- 密码登录失败：确认 `DEPLOY_USER`／`DEPLOY_PASSWORD`，或改用 `DEPLOY_KEY`。密码不会显示在日志中。
- 服务启动失败：用 `systemctl --user status weighbridge-business.service`、`journalctl --user -u weighbridge-business.service -n 200` 检查配置、数据库连接和端口。
- 磁盘不足：预检会拒绝部署；先清理旧 release／备份或扩容。

## 当前边界

- 只支持已安装厂端升级，不包含新主机从零装机。
- 默认同机部署；Server-only 和 Agent 分机需要分别配置各自的厂端记录并选择组件。
- 不自动处理 MediaMTX、host-collector、CUPS 队列或仪表串口参数。
- 回滚不恢复数据库；备份还原演练不替代真实灾难恢复演练。
