---
name: weighbridge-deploy
description: 用仓库 Taskfile 一键更新已安装的 weigh-bridge 厂端 Server（含内嵌 Web）、Agent 和串口 Agent，首次使用时交互配置本机 SSH 与厂端目录。适用于「更新部署某某厂端」「更新 Web 服务」「更新打印 Agent」「查看厂端版本」「备份」及明确请求的回滚。首次装机仍使用 install.sh，不属于本技能。
---

# weigh-bridge 厂端部署

在包含 `Taskfile.yml` 的 weigh-bridge 仓库根目录操作。目标必须是已经按 [本厂部署](../../../docs/device/local-deployment.md) 安装过的厂端：存在 `releases/`、`current` 和用户级或系统级 systemd unit。新主机从零装机仍走发布包和 `install.sh`。

## 首次配置

1. 需要向用户解释流程时运行 `task deploy:help`；先运行 `task deploy:list` 和 `task deploy:config`，只读取本机配置。已有有效配置且用户指定了目标时，直接执行请求，不重复询问。
2. 缺少配置时，向用户询问：厂端名称（用于 `.deploy/<名称>.env`）、SSH 主机/IP、SSH 端口、用户名、密码或私钥绝对路径、部署目录。默认端口 22，默认目录 `/opt/fcc`；其余字段保持默认。
3. 通过交互终端运行 `task deploy:init SITE=<厂端>`，根据提示输入；`deploy:init` 只保存配置，不发布。不传 `SITE` 时默认按新增厂端先询问新名称，输入已有名称会要求确认；只有显式 `SITE=<已有厂端>` 才直接进入修改流程。不要把密码写进命令参数、聊天记录或文档。非交互环境可把回答作为 `DEPLOY_HOST`、`DEPLOY_USER`、`DEPLOY_PORT`、`DEPLOY_PASSWORD`、`DEPLOY_KEY`、`DEPLOY_DIR` 等环境变量传给 `task deploy:init`，同时必须用 `SITE=<厂端>` 指定配置名。
4. 配置保存到本机 `.deploy/<厂端>.env`，权限 `0600`，已被 Git 忽略。只要求初始化时，报告保存路径后结束；用户已要求发布时，初始化后直接继续，不另跑测试。
5. 多个厂端配置时必须使用 `SITE=<厂端>`，不要猜测目标。

## 按用户意图执行

- 忘记流程或需要说明时：`task deploy:help`。
- 更新业务服务、内嵌 Web 或 Server：`task deploy SITE=<厂端> COMPONENT=server`。Web 没有独立进程，更新 Web 实际是重建 `weighbridge-server` 并重启 `weighbridge-business.service`。
- 只更新打印 Agent：`task deploy SITE=<厂端> COMPONENT=agent`。
- 同机 Server + Agent 一起更新：`task deploy SITE=<厂端> COMPONENT=all`，或省略 `COMPONENT` 使用配置默认值。
- 只读预检：`task deploy:check SITE=<厂端>`。
- 查看状态：`task deploy:status SITE=<厂端>`；查看发布和备份记录：`task deploy:history SITE=<厂端>`。
- 明确要求备份：`task deploy:backup SITE=<厂端>`。
- 明确要求回滚：`task deploy:rollback SITE=<厂端>`，可加 `VERSION=<release>`；只在目标 release 的数据库迁移状态与当前库一致时允许，不回滚数据库。

部署默认包含启动：原本停止的服务会被启用并启动。脚本负责增量构建、只上传变化文件、数据库备份、待执行迁移、切换 `current`、重启和健康检查。用户已完成测试，不重复运行 `task check`、`task backend:check`、`task frontend:build` 等测试任务。

## 断线与失败

- SSH 或终端断开后先查 `task deploy:history` 和 `task deploy:status`，不要立即重复发布。远端任务在独立 systemd 单元中执行，日志位于 `<部署目录>/.deployment/staging/<部署ID>/deploy.log`。
- 出现 `.deployment/blocked.json` 时停止自动操作，向用户报告 `phase`、备份路径和 `previous`。禁止自动用旧数据库覆盖可能已有新写入的库，禁止删除 blocked 标记后盲目重试。
- 迁移前默认检查最近 24 小时未决打印和活跃称重台并阻止部署；只有用户明确确认现场无风险时才使用 `FORCE=true`。历史未决打印只警告。
- 回滚只切换 release，不恢复旧库；数据库版本不兼容时脚本会拒绝。

## 安全与边界

- 不提交 `.deploy/`、密码、私钥或远端日志。
- 密码通过 `SSH_ASKPASS` 传递，不出现在命令行和日志；优先建议用户改用 SSH 密钥。
- 不修改 `configs/`、`agent/agent.env`、Agent 账本和 `current` 之外的现场配置；备份默认保留这些内容。
- MediaMTX、host-collector 和现场自定义的非 `current/bin` 服务默认不纳入，除非用户明确要求并已核对 unit。
