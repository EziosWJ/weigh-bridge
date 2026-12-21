"""Local Task entry point for weigh-bridge site deployment.

Configuration lives in .deploy/<site>.env (mode 0600) and is never committed.
The SSH password is passed through SSH_ASKPASS, never through argv or logs.
"""

import base64
import getpass
import hashlib
import json
import os
import re
import secrets
import shlex
import shutil
import subprocess
import sys
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from remote import digest, sql_files

REPO = Path(__file__).resolve().parents[2]
REMOTE = Path(__file__).with_name("remote.py")
CONFIG_DIR = REPO / ".deploy"
PROGRAMS = (
    "weighbridge-server",
    "weighbridge-migrate",
    "weighbridge-agent-printer",
    "weighbridge-serial-agent",
)
KINDS = ("schema", "seed")

FIELDS = (
    "HOST",
    "PORT",
    "USER",
    "PASSWORD",
    "KEY",
    "DIR",
    "APP_ENV",
    "COMPONENT",
    "SERVICES",
    "HEALTH_URL",
    "API_PORT",
    "DB_MODE",
    "DB_CONTAINER",
    "SYSTEMD",
    "KEEP_RELEASES",
    "BACKUP_DATA",
    "VERIFY_RESTORE",
    "STRICT_HOST_KEY",
)

DEFAULTS = {
    "PORT": "22",
    "PASSWORD": "",
    "KEY": "",
    "DIR": "/opt/fcc",
    "APP_ENV": "",
    "COMPONENT": "all",
    "SERVICES": "",
    "HEALTH_URL": "",
    "API_PORT": "",
    "DB_MODE": "auto",
    "DB_CONTAINER": "",
    "SYSTEMD": "auto",
    "KEEP_RELEASES": "7",
    "BACKUP_DATA": "false",
    "VERIFY_RESTORE": "false",
    "STRICT_HOST_KEY": "accept-new",
}

REQUIRED = ("HOST", "PORT", "USER", "DIR")

LABELS = {
    "HOST": "SSH 主机地址或 IP",
    "PORT": "SSH 端口",
    "USER": "SSH 用户名",
    "PASSWORD": "SSH 密码（留空使用密钥或 agent）",
    "KEY": "SSH 私钥绝对路径（留空使用密码或默认密钥）",
    "DIR": "部署目录（绝对路径）",
    "APP_ENV": "APP_ENV（dev/test/prod，留空自动识别）",
    "COMPONENT": "默认组件（server/agent/all）",
    "SERVICES": "systemd 服务名（逗号分隔，留空按组件默认）",
    "HEALTH_URL": "健康检查基地址（留空按配置自动识别）",
    "API_PORT": "本机 API 端口（留空按配置自动识别）",
    "DB_MODE": "数据库模式（auto/local/docker）",
    "DB_CONTAINER": "PostgreSQL 容器名（Docker 模式，可留空自动识别）",
    "SYSTEMD": "systemd 范围（auto/user/system）",
    "KEEP_RELEASES": "保留版本和备份数量",
    "BACKUP_DATA": "是否备份 data/ 图片（true/false）",
    "VERIFY_RESTORE": "迁移前是否做备份还原演练（true/false）",
    "STRICT_HOST_KEY": "SSH 主机密钥策略（yes/accept-new/no）",
}

SITE_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$")
PATTERNS = {
    "HOST": r"[A-Za-z0-9][A-Za-z0-9._:-]{0,253}",
    "PORT": r"[1-9][0-9]{0,4}",
    "USER": r"[A-Za-z_][A-Za-z0-9_.-]{0,31}",
    "DIR": r"/(?:[A-Za-z0-9._-]+/)*[A-Za-z0-9._-]+",
    "APP_ENV": r"(?:|dev|test|prod)",
    "COMPONENT": r"(?:|server|agent|all)",
    "SERVICES": r"(?:|[A-Za-z0-9_.@-]+\.service(?:,[A-Za-z0-9_.@-]+\.service)*)",
    "HEALTH_URL": r"(?:|https?://[^\s]+)",
    "API_PORT": r"(?:|[1-9][0-9]{0,4})",
    "DB_MODE": r"(?:|auto|local|docker)",
    "DB_CONTAINER": r"(?:|[A-Za-z0-9][A-Za-z0-9_.-]*)",
    "SYSTEMD": r"(?:|auto|user|system)",
    "KEEP_RELEASES": r"[1-9][0-9]*",
    "BACKUP_DATA": r"(?:|true|false|1|0|yes|no)",
    "VERIFY_RESTORE": r"(?:|true|false|1|0|yes|no)",
    "STRICT_HOST_KEY": r"(?:|yes|accept-new|no)",
}


def valid(key, value):
    value = "" if value is None else str(value)
    if key == "PASSWORD":
        return "\n" not in value and "\r" not in value
    if key == "KEY":
        return not value or (Path(value).is_absolute() and Path(value).is_file())
    pattern = PATTERNS.get(key)
    if pattern is None or not re.fullmatch(pattern, value):
        return False
    if key in ("PORT", "API_PORT") and value and int(value) > 65535:
        return False
    if key == "DIR" and (value == "/" or ".." in Path(value).parts):
        return False
    return True


def read_fields(path):
    data = {}
    if not path.exists():
        return data
    for line in path.read_text().splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        name, sep, value = line.partition("=")
        if not sep:
            raise ValueError("配置行缺少等号：" + line[:80])
        name = name.strip()
        if not name.startswith("DEPLOY_"):
            raise ValueError("未知配置项：" + name)
        key = name[len("DEPLOY_") :]
        if key not in FIELDS:
            raise ValueError("未知配置项：" + name)
        if key in data:
            raise ValueError("重复配置项：" + name)
        if key != "PASSWORD":
            value = value.strip()
        data[key] = value
    return data


def load_site(site, path=None):
    path = path or CONFIG_DIR / (site + ".env")
    raw = read_fields(path)
    data = {key: raw.get(key, DEFAULTS.get(key, "")) for key in FIELDS}
    data["SITE"] = site
    bad = [key for key in FIELDS if not valid(key, data[key])]
    if bad:
        raise ValueError(
            "厂端 %s 配置缺少或无效：%s\n请运行 task deploy:init SITE=%s"
            % (site, ", ".join("DEPLOY_" + key for key in bad), site)
        )
    return data


def write_site(site, data):
    CONFIG_DIR.mkdir(parents=True, exist_ok=True)
    CONFIG_DIR.chmod(0o700)
    path = CONFIG_DIR / (site + ".env")
    lines = [
        "# weigh-bridge 厂端部署配置。仅保存在本机，不要提交 Git。",
        "# 由 task deploy:init 生成；修改后可用 task deploy:config 校验。",
    ]
    for key in FIELDS:
        lines.append("DEPLOY_" + key + "=" + str(data.get(key, "")))
    tmp = path.with_name(path.name + ".tmp-" + str(os.getpid()))
    tmp.write_text("\n".join(lines) + "\n")
    tmp.chmod(0o600)
    tmp.replace(path)
    print("已保存本机配置", path)
    return path


def list_sites():
    if not CONFIG_DIR.is_dir():
        return []
    return sorted(p.stem for p in CONFIG_DIR.glob("*.env") if p.is_file())


def ask(label, default="", secret=False):
    suffix = "" if secret or not default else " [" + default + "]"
    prompt = label + suffix + " > "
    if secret:
        value = getpass.getpass(prompt)
    else:
        value = input(prompt).strip()
    return value or default


def init_site(site):
    interactive = sys.stdin.isatty()
    path = CONFIG_DIR / (site + ".env")
    existing = {}
    if path.exists():
        try:
            existing = read_fields(path)
        except ValueError as exc:
            raise ValueError(
                "现有配置无法解析（%s）；请修复或删除 %s 后重试" % (exc, path)
            )
    data = {}
    for key in FIELDS:
        default = existing.get(key, DEFAULTS.get(key, ""))
        env_value = os.environ.get("DEPLOY_" + key)
        if env_value is not None:
            value = env_value
        elif interactive:
            if key == "PASSWORD":
                value = ask(
                    LABELS[key],
                    default if existing.get(key) else "",
                    secret=True,
                )
            else:
                value = ask(LABELS[key], default)
            while not valid(key, value):
                print("格式无效，请重新输入")
                if key == "PASSWORD":
                    value = ask(LABELS[key], default if existing.get(key) else "", secret=True)
                else:
                    value = ask(LABELS[key], default)
        else:
            value = default
        if not valid(key, value):
            if key in REQUIRED:
                raise ValueError(
                    "缺少有效配置 DEPLOY_%s；请交互运行 task deploy:init SITE=%s"
                    % (key, site)
                )
            raise ValueError("DEPLOY_%s 格式无效：%s" % (key, value))
        data[key] = value
    write_site(site, data)
    print(
        "厂端 %s 配置就绪：%s@%s:%s %s（组件 %s）"
        % (
            site,
            data["USER"],
            data["HOST"],
            data["PORT"],
            data["DIR"],
            data["COMPONENT"] or "all",
        )
    )
    return data


DEPLOY_HELP = """weigh-bridge 厂端部署说明

核心区别：
  task deploy:init   只新增/修改本机厂端连接配置，不构建、不上传、不发布
  task deploy        真正发布：预检 -> 构建 -> 上传 -> 备份 -> 迁移 -> 切换 release -> 重启 -> 健康检查
  task deploy:help   显示本帮助

一、新增厂端配置（推荐显式写 SITE）
  task deploy:init SITE=fcc-04
  不写 SITE 时也会先询问要新增的厂端名称；如果输入已有厂端名称，会提示并要求确认后才会修改。
  只有显式执行 task deploy:init SITE=<已有厂端> 才直接进入修改流程。

二、多厂端配置
  每个厂端一个本机文件：.deploy/<厂端>.env（0600，不提交 Git）
  task deploy:list                          查看已配置厂端
  task deploy:config SITE=<厂端>            校验配置
  多厂端执行 init/deploy/check/status 等命令时都必须带 SITE=<厂端>。

三、发布流程
  1. task deploy:check SITE=<厂端>                    只读预检
  2. task deploy:init SITE=<厂端>                     首次配置厂端（不发布）
  3. task deploy SITE=<厂端> COMPONENT=server         发布 Server（含内嵌 Web、迁移、串口 Agent）
     task deploy SITE=<厂端> COMPONENT=agent          只发布打印 Agent
     task deploy SITE=<厂端> COMPONENT=all            同机 Server + Agent 一起发布
  4. task deploy:status SITE=<厂端>                   查看版本、服务、迁移状态
     task deploy:history SITE=<厂端>                  查看发布与备份记录

四、维护与回滚
  task deploy:backup SITE=<厂端>                      手动备份数据库、配置和账本
  task deploy:rollback SITE=<厂端> [VERSION=<release>] 回滚 release（不恢复数据库）

注意：
  - 部署脚本自动备份数据库/配置，并执行待执行迁移；迁移前若存在未决打印或活跃称重台会默认阻止，
    确认现场无风险后才使用 FORCE=true task deploy SITE=<厂端>。
  - 当前 Git 工作区未提交的改动也会参与构建；正式发布前建议先提交。
  - 新主机首次装机仍按 docs/device/local-deployment.md 使用发布包和 install.sh。
  - 详细说明：docs/device/one-click-deployment.md
"""


def ask_confirm(label):
    answer = input(label + " [y/N] > ").strip().lower()
    return answer in ("y", "yes", "是")


def resolve_init_site():
    requested = (os.environ.get("SITE") or os.environ.get("DEPLOY_SITE") or "").strip()
    available = list_sites()
    interactive = sys.stdin.isatty()
    if requested:
        if not SITE_RE.fullmatch(requested):
            raise ValueError("SITE 只能包含字母、数字、点、下划线和连字符")
        path = CONFIG_DIR / (requested + ".env")
        print("%s：%s（%s）" % ("将修改已有厂端配置" if path.exists() else "将新增厂端配置", requested, path))
        return requested
    if not interactive:
        if available:
            raise ValueError("非交互模式请指定 SITE=<厂端>，已有配置：" + ", ".join(available))
        raise ValueError("非交互模式配置厂端请指定 SITE=<厂端>，例如 task deploy:init SITE=fcc-04")
    if available:
        print("已配置厂端：" + ", ".join(available))
    while True:
        prompt_label = "要新增的厂端名称（例如 fcc-04）" if available else "要新增的厂端名称"
        site = ask(prompt_label, "" if available else "fcc")
        if not SITE_RE.fullmatch(site):
            print("厂端名称只能包含字母、数字、点、下划线和连字符，请重新输入")
            continue
        path = CONFIG_DIR / (site + ".env")
        if path.exists():
            print("提示：厂端 %s 已存在（%s），继续将修改现有配置。" % (site, path))
            if not ask_confirm("确认修改这个已有厂端？"):
                print("已取消修改，请重新输入新的厂端名称。")
                continue
        else:
            print("将新增厂端配置：%s（%s）" % (site, path))
        return site


def choose_site(action):
    requested = (os.environ.get("SITE") or os.environ.get("DEPLOY_SITE") or "").strip()
    available = list_sites()
    if requested:
        if not SITE_RE.fullmatch(requested):
            raise ValueError("SITE 只能包含字母、数字、点、下划线和连字符")
        return requested, CONFIG_DIR / (requested + ".env"), False
    if len(available) == 1:
        return available[0], CONFIG_DIR / (available[0] + ".env"), False
    interactive = sys.stdin.isatty()
    if not available:
        if action == "deploy" and interactive:
            site = ask("要部署的厂端名称", "fcc")
            if not SITE_RE.fullmatch(site):
                raise ValueError("SITE 只能包含字母、数字、点、下划线和连字符")
            return site, CONFIG_DIR / (site + ".env"), True
        raise ValueError(
            "尚未配置厂端。请先运行 task deploy:init，或设置 SITE=<厂端>"
        )
    raise ValueError(
        "检测到多个厂端配置（%s）。请指定 SITE=<厂端>，例如 task deploy SITE=%s"
        % (", ".join(available), available[0])
    )


def remote_config(cfg):
    keys = (
        "SITE",
        "DIR",
        "APP_ENV",
        "HEALTH_URL",
        "API_PORT",
        "DB_MODE",
        "DB_CONTAINER",
        "SYSTEMD",
        "KEEP_RELEASES",
        "BACKUP_DATA",
        "VERIFY_RESTORE",
    )
    out = {}
    for key in keys:
        value = cfg.get(key, "")
        if value not in (None, ""):
            out[key] = value
    out["component"] = (cfg.get("COMPONENT") or "all").lower()
    services = cfg.get("SERVICES") or ""
    if services:
        out["SERVICES"] = [s for s in services.split(",") if s]
    force = os.environ.get("FORCE", "")
    if force:
        out["FORCE"] = force
    return out


def local_sql():
    root = REPO / "server"
    if not (root / "migrations").is_dir():
        return {}
    return sql_files(root)


def fingerprint(paths, extra=""):
    h = hashlib.sha256(extra.encode())
    for path in sorted(paths):
        path = Path(path)
        if not path.is_file():
            continue
        h.update(str(path.relative_to(REPO)).encode() + b"\0" + digest(path).encode())
    return h.hexdigest()


def output(*args, **kwargs):
    kwargs.setdefault("cwd", str(REPO))
    return subprocess.check_output(args, text=True, timeout=60, **kwargs).strip()


def prepare_web():
    web = REPO / "web"
    embedded = REPO / "server" / "internal" / "webui" / "dist"
    cache = REPO / ".task" / "deploy-web.sha256"
    inputs = [p for p in web.iterdir() if p.is_file()]
    for folder in ("src", "public"):
        base = web / folder
        if base.is_dir():
            inputs.extend(p for p in base.rglob("*") if p.is_file())
    inputs.append(REPO / "scripts" / "prepare-webui.mjs")
    key = fingerprint(inputs, output("node", "--version"))
    if (
        cache.is_file()
        and (embedded / "index.html").is_file()
        and cache.read_text().strip()
        == key + fingerprint(embedded.rglob("*"))
    ):
        print("Web 未变化，复用内嵌资源", flush=True)
    else:
        if not (web / "node_modules").is_dir():
            print("安装 Web 依赖（npm ci）", flush=True)
            subprocess.run(["npm", "ci"], cwd=web, check=True, timeout=1200)
        started = time.monotonic()
        subprocess.run(["npm", "run", "build"], cwd=web, check=True, timeout=1200)
        subprocess.run(
            ["node", "scripts/prepare-webui.mjs"], cwd=REPO, check=True, timeout=120
        )
        cache.parent.mkdir(parents=True, exist_ok=True)
        cache.write_text(key + fingerprint(embedded.rglob("*")))
        print("Web 构建 %.1fs" % (time.monotonic() - started), flush=True)
    require = embedded / "index.html"
    if not require.is_file():
        raise RuntimeError("Web 构建未生成 index.html")
    return digest(require)


def go_build(names):
    env = dict(os.environ)
    env["CGO_ENABLED"] = "0"
    env["GOOS"] = "linux"
    env["GOARCH"] = "amd64"
    env.setdefault("GOCACHE", str(REPO / ".task" / "go-build"))
    specs = {
        "weighbridge-server": (["-tags=embedweb"], "./cmd/api"),
        "weighbridge-migrate": ([], "./cmd/migrate"),
        "weighbridge-agent-printer": ([], "./cmd/agent-printer"),
        "weighbridge-serial-agent": ([], "./cmd/serial-agent"),
    }
    (REPO / "bin").mkdir(exist_ok=True)
    started = time.monotonic()
    for name in names:
        flags, package = specs[name]
        subprocess.run(
            [
                "go",
                "build",
                *flags,
                "-trimpath",
                "-o",
                str(REPO / "bin" / name),
                package,
            ],
            cwd=REPO / "server",
            env=env,
            check=True,
            timeout=1800,
        )
    print("Go 增量构建 %.1fs" % (time.monotonic() - started), flush=True)


def component_bins(component):
    server = ["weighbridge-server", "weighbridge-migrate"]
    if (REPO / "server" / "cmd" / "serial-agent").is_dir():
        server.append("weighbridge-serial-agent")
    agent = ["weighbridge-agent-printer"]
    if component == "server":
        return server
    if component == "agent":
        return agent
    return list(dict.fromkeys(server + agent))


def build(component):
    if component not in ("server", "agent", "all"):
        raise ValueError("COMPONENT 必须为 server、agent 或 all")
    commit = output("git", "rev-parse", "HEAD", cwd=REPO)
    changes = output("git", "status", "--porcelain", cwd=REPO).splitlines()
    print("%s，工作区变更 %d 项" % (commit[:10], len(changes)), flush=True)
    index = None
    if component in ("server", "all"):
        index = prepare_web()
    names = component_bins(component)
    go_build(names)
    return {
        "commit": commit,
        "dirty": bool(changes),
        "index": index,
        "bins": names,
    }


class SSH:
    def __init__(self, cfg, socket_dir):
        self.cfg = cfg
        self.socket = str(Path(socket_dir) / "ssh")
        self.env = dict(os.environ)
        self.password = cfg.get("PASSWORD") or ""
        self.key = cfg.get("KEY") or ""
        options = [
            "-o",
            "ConnectTimeout=10",
            "-o",
            "ServerAliveInterval=15",
            "-o",
            "ServerAliveCountMax=3",
            "-o",
            "StrictHostKeyChecking=" + (cfg.get("STRICT_HOST_KEY") or "accept-new"),
            "-o",
            "ControlMaster=auto",
            "-o",
            "ControlPersist=10",
            "-o",
            "ControlPath=" + self.socket,
            "-o",
            "LogLevel=ERROR",
        ]
        if self.password:
            askpass = Path(socket_dir) / "askpass.sh"
            askpass.write_text(
                '#!/bin/sh\nprintf \'%s\\n\' "$WB_DEPLOY_SSH_PASSWORD"\n'
            )
            askpass.chmod(0o700)
            self.env["SSH_ASKPASS"] = str(askpass)
            self.env["SSH_ASKPASS_REQUIRE"] = "force"
            self.env["DISPLAY"] = self.env.get("DISPLAY") or ":0"
            self.env["WB_DEPLOY_SSH_PASSWORD"] = self.password
            options += [
                "-o",
                "BatchMode=no",
                "-o",
                "NumberOfPasswordPrompts=1",
                "-o",
                "PreferredAuthentications=password,keyboard-interactive",
            ]
        elif self.key:
            options += ["-i", self.key, "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes"]
        else:
            options += ["-o", "BatchMode=yes"]
        self.options = options

    def argv(self, command):
        return [
            "ssh",
            *self.options,
            "-p",
            self.cfg["PORT"],
            "-l",
            self.cfg["USER"],
            self.cfg["HOST"],
            command,
        ]

    def run(self, command, input=None, timeout=180, check=True, stream=False):
        kwargs = {
            "timeout": timeout,
            "env": self.env,
            "start_new_session": True,
        }
        if stream:
            result = subprocess.run(
                self.argv(command), stdin=subprocess.DEVNULL, **kwargs
            )
        else:
            if input is None:
                kwargs["stdin"] = subprocess.DEVNULL
            else:
                kwargs["input"] = input
            result = subprocess.run(
                self.argv(command),
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                **kwargs,
            )
        if check and result.returncode != 0:
            detail = ""
            if not stream:
                detail = (result.stderr or result.stdout or b"").decode(
                    errors="replace"
                ).strip()
            raise RuntimeError(
                "SSH 执行失败（%s）%s"
                % (result.returncode, ("：" + detail[-900:]) if detail else "")
            )
        return result

    def run_file(self, command, fileobj, timeout=900):
        fileobj.seek(0)
        result = subprocess.run(
            self.argv(command),
            stdin=fileobj,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=timeout,
            env=self.env,
            start_new_session=True,
        )
        if result.returncode != 0:
            detail = (result.stderr or result.stdout or b"").decode(
                errors="replace"
            ).strip()
            raise RuntimeError("SSH 上传失败：" + detail[-900:])
        return result


def probe(ssh, action, cfg, sql=None, timeout=240):
    payload = remote_config(cfg)
    if sql is not None:
        payload["sql"] = sql
    encoded = base64.b64encode(json.dumps(payload).encode()).decode()
    result = ssh.run(
        "python3 - " + action + " " + encoded,
        input=REMOTE.read_bytes(),
        timeout=timeout,
    )
    text = result.stdout.decode(errors="replace").strip()
    if action == "history":
        return text
    try:
        return json.loads(text)
    except ValueError:
        raise RuntimeError("远端返回无法解析：" + text[-700:])


def state_text(state):
    if not isinstance(state, dict):
        return str(state)
    lines = []
    lines.append(
        "厂端 %s  目录 %s  当前 %s"
        % (state.get("site", ""), state.get("root", ""), state.get("current", ""))
    )
    lines.append(
        "systemd %s  APP_ENV %s  数据库 %s %s"
        % (
            state.get("systemd_scope", ""),
            state.get("app_env", ""),
            (state.get("db") or {}).get("backend", ""),
            (state.get("db") or {}).get("name", ""),
        )
    )
    if (state.get("db") or {}).get("error"):
        lines.append("数据库错误：" + state["db"]["error"])
    for unit, info in (state.get("services") or {}).items():
        if not info.get("exists"):
            lines.append("  %s：未安装" % unit)
            continue
        lines.append(
            "  %s：%s pid=%s"
            % (unit, info.get("active", ""), info.get("pid", ""))
        )
    applied = state.get("applied") or {}
    pending = state.get("pending")
    for kind in KINDS:
        if pending is None:
            lines.append("%s 当前 %s 待执行未知" % (kind, max(applied.get(kind, []), default=0)))
        else:
            lines.append(
                "%s 当前 %s 待执行 %s"
                % (
                    kind,
                    max(applied.get(kind, []), default=0),
                    pending.get(kind, []),
                )
            )
    lines.append(
        "业务进程%s，程序 %s"
        % (
            "运行中" if state.get("running") else "未运行",
            str((state.get("binaries") or {}).get("weighbridge-server", ""))[:12],
        )
    )
    prints = state.get("prints") or {}
    if prints:
        lines.append(
            "未决打印：最近 24 小时 %s，历史 %s；活跃称重台 %s"
            % (
                prints.get("recent_prints", 0),
                prints.get("unresolved_prints", 0),
                prints.get("active_scales", 0),
            )
        )
    if state.get("blocked"):
        lines.append("需人工检查：" + json.dumps(state["blocked"], ensure_ascii=False))
    return "\n".join(lines)


def print_check_notes(state):
    pending = state.get("pending") or {}
    for kind in KINDS:
        if pending.get(kind):
            print("待执行迁移 %s：%s" % (kind, pending[kind]))
    prints = state.get("prints") or {}
    if prints.get("recent_prints"):
        print("警告：最近 24 小时存在未决打印，迁移部署会被阻止")
    if prints.get("active_scales"):
        print("警告：存在活跃称重台会话，迁移部署会被阻止")
    if not state.get("disk_ok", True):
        print("警告：部署目录磁盘空间不足")
    if state.get("blocked"):
        print("警告：存在 blocked.json，部署和回滚会被拒绝")


def start_worker(ssh, stage, rev, scope):
    unit = "wb-deploy-" + rev
    env_prefix = (
        'export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"; '
        'export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=$XDG_RUNTIME_DIR/bus}"; '
    )
    python = '"$(command -v python3)"'
    if scope == "system":
        primary = (
            "sudo -n systemd-run --quiet --collect --unit=%s --uid=%s "
            "--working-directory=%s %s -u %s/remote.py execute"
            % (unit, shlex.quote(ssh.cfg["USER"]), shlex.quote(stage), python, shlex.quote(stage))
        )
        fallback = (
            "cd %s && nohup setsid %s -u remote.py execute >/dev/null 2>&1 & "
            "echo $! > worker.pid"
            % (shlex.quote(stage), python)
        )
    else:
        primary = (
            "systemd-run --user --quiet --collect --unit=%s "
            "--working-directory=%s %s -u %s/remote.py execute"
            % (unit, shlex.quote(stage), python, shlex.quote(stage))
        )
        fallback = (
            "cd %s && nohup setsid %s -u remote.py execute >/dev/null 2>&1 & "
            "echo $! > worker.pid"
            % (shlex.quote(stage), python)
        )
    command = (
        "set -e; umask 077; %s cd %s; "
        "if command -v systemd-run >/dev/null 2>&1 && %s; then echo systemd; "
        "else (%s); echo background; fi"
        % (env_prefix, shlex.quote(stage), primary, fallback)
    )
    ssh.run(command, timeout=120)
    return unit


def watch_worker(ssh, stage, unit, scope, timeout=7200):
    if scope == "system":
        active_cmd = 'systemctl show -p ActiveState --value "$UNIT" 2>/dev/null || true'
    else:
        active_cmd = (
            'export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"; '
            'export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=$XDG_RUNTIME_DIR/bus}"; '
            'systemctl --user show -p ActiveState --value "$UNIT" 2>/dev/null || true'
        )
    command = (
        "cd %s || exit 1; UNIT=%s; "
        "for i in $(seq 1 3600); do "
        "if test -f result; then test -f deploy.log && cat deploy.log; exit $(cat result); fi; "
        "if test -f worker.pid; then "
        "PID=$(cat worker.pid); "
        "if ! kill -0 \"$PID\" 2>/dev/null; then sleep 1; "
        "if test -f result; then test -f deploy.log && cat deploy.log; exit $(cat result); fi; "
        "test -f deploy.log && cat deploy.log; exit 1; fi; "
        "else STATE=$(%s); "
        "if [ \"$STATE\" = failed ] || [ \"$STATE\" = inactive ] || [ -z \"$STATE\" ]; then sleep 2; "
        "if test -f result; then test -f deploy.log && cat deploy.log; exit $(cat result); fi; "
        "test -f deploy.log && cat deploy.log; exit 1; fi; fi; "
        "sleep 2; done; test -f deploy.log && cat deploy.log; exit 1"
        % (shlex.quote(stage), shlex.quote(unit), active_cmd)
    )
    result = ssh.run(command, timeout=timeout, check=False, stream=True)
    if result.returncode != 0:
        raise RuntimeError(
            "远端部署失败。请检查上方日志，并用 task deploy:history / task deploy:status 确认状态"
        )


def upload_and_execute(ssh, cfg, state, request, files, timeout=7200):
    rev = request["id"]
    stage = cfg["DIR"].rstrip("/") + "/.deployment/staging/" + rev
    parent = stage.rsplit("/", 1)[0]
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        for rel, source in files.items():
            target = root / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(source, target)
        shutil.copy2(REMOTE, root / "remote.py")
        request["files"] = {
            str(path.relative_to(root)): digest(path)
            for path in root.rglob("*")
            if path.is_file()
        }
        (root / "request.json").write_text(json.dumps(request, ensure_ascii=False))
        sums = "".join(
            "%s  %s\n" % (digest(root / name), name)
            for name in ("remote.py", "request.json")
        )
        bundle = root.parent / (root.name + ".tar.gz")
        subprocess.run(
            ["tar", "czf", str(bundle), "-C", str(root), "."],
            check=True,
            timeout=300,
        )
        try:
            with bundle.open("rb") as stream:
                ssh.run_file(
                    "set -e; umask 077; mkdir -p %s; mkdir %s; cd %s; tar xzf -"
                    % (shlex.quote(parent), shlex.quote(stage), shlex.quote(stage)),
                    stream,
                    timeout=1200,
                )
            ssh.run(
                "cd %s && sha256sum -c -" % shlex.quote(stage),
                input=sums.encode(),
                timeout=120,
            )
            scope = state.get("systemd_scope") or "user"
            unit = start_worker(ssh, stage, rev, scope)
            print(
                "远端独立执行 %s（%s），日志 %s/deploy.log"
                % (rev, scope, stage),
                flush=True,
            )
            watch_worker(ssh, stage, unit, scope, timeout=timeout)
        finally:
            bundle.unlink(missing_ok=True)


def ensure_tools(action, component):
    needed = ["ssh", "tar", "python3"]
    if action in ("deploy", "rollback", "backup"):
        pass
    if action == "deploy":
        needed.append("git")
        needed.append("go")
        if component in ("server", "all"):
            needed.extend(["node", "npm"])
    missing = [name for name in needed if not shutil.which(name)]
    if missing:
        raise ValueError("缺少本机工具：" + ", ".join(missing))


def run_deploy(ssh, cfg, state, build_result, sql):
    component = (cfg.get("COMPONENT") or "all").lower()
    before = state
    if before.get("blocked"):
        raise ValueError("目标厂端存在 blocked.json，前次发布未安全结束，请先人工检查")
    if not before.get("has_server") and component in ("server", "all"):
        raise ValueError("目标厂端未安装 Server（缺少 configs/config.yaml），请使用 COMPONENT=agent")
    pending = before.get("pending") or {}
    migration = component in ("server", "all") and any(pending.get(kind) for kind in KINDS)
    sql_new = sql if component in ("server", "all") and before.get("has_server") else None
    sql_changed = bool(sql_new) and sql_new != (before.get("sql_current") or {})
    remote_bins = before.get("binaries") or {}
    built = {name: digest(REPO / "bin" / name) for name in build_result["bins"]}
    changed = [name for name in build_result["bins"] if remote_bins.get(name) != built[name]]
    if not changed and not migration and not sql_changed:
        print("线上程序一致，无待执行迁移，跳过上传、备份和重启")
        return
    print(
        "变更程序：%s；待执行迁移：%s"
        % (", ".join(changed) or "无", pending if migration else "无"),
        flush=True,
    )
    files = {}
    for name in changed:
        files["bin/" + name] = REPO / "bin" / name
    if sql_new is not None:
        migrations = REPO / "server" / "migrations"
        for path in migrations.rglob("*.sql"):
            files[str(path.relative_to(REPO / "server"))] = path
    rev = time.strftime("%Y%m%d-%H%M%S") + "-" + secrets.token_hex(3)
    request = remote_config(cfg)
    request.update(
        {
            "action": "deploy",
            "id": rev,
            "commit": build_result["commit"],
            "dirty": build_result["dirty"],
            "index": build_result["index"],
            "sql": sql_new or {},
            "before": before,
        }
    )
    upload_and_execute(ssh, cfg, before, request, files)
    print("部署完成：%s" % rev)


def run_backup(ssh, cfg, state):
    rev = time.strftime("%Y%m%d-%H%M%S") + "-" + secrets.token_hex(3)
    request = remote_config(cfg)
    request.update(
        {
            "action": "backup",
            "id": rev,
            "commit": "",
            "before": state,
        }
    )
    upload_and_execute(ssh, cfg, state, request, {}, timeout=3600)
    print("备份完成：%s" % rev)


def run_rollback(ssh, cfg, state):
    version = (os.environ.get("VERSION") or "").strip()
    if version and not re.fullmatch(r"[A-Za-z0-9._-]+", version):
        raise ValueError("VERSION 只能包含字母、数字、点、下划线和连字符")
    rev = time.strftime("%Y%m%d-%H%M%S") + "-" + secrets.token_hex(3)
    request = remote_config(cfg)
    request.update(
        {
            "action": "rollback",
            "id": rev,
            "version": version,
            "before": state,
        }
    )
    upload_and_execute(ssh, cfg, state, request, {}, timeout=1800)
    print("回滚完成")


def main(action):
    if action not in (
        "help",
        "init",
        "config",
        "list",
        "check",
        "deploy",
        "status",
        "history",
        "backup",
        "rollback",
    ):
        raise ValueError("未知动作：" + action)
    if action == "help":
        print(DEPLOY_HELP.rstrip())
        return
    if action == "list":
        sites = list_sites()
        if not sites:
            print("尚未配置厂端。运行 task deploy:init 开始配置。")
            return
        for site in sites:
            try:
                cfg = load_site(site)
                print(
                    "%s\t%s@%s:%s\t%s\t%s"
                    % (
                        site,
                        cfg["USER"],
                        cfg["HOST"],
                        cfg["PORT"],
                        cfg["DIR"],
                        cfg.get("COMPONENT") or "all",
                    )
                )
            except ValueError as exc:
                print("%s\t配置无效：%s" % (site, exc))
        return
    if action == "config":
        requested = (os.environ.get("SITE") or "").strip()
        sites = [requested] if requested else list_sites()
        if not sites:
            raise ValueError("尚未配置厂端。运行 task deploy:init 开始配置。")
        failed = False
        for site in sites:
            try:
                cfg = load_site(site)
                print(
                    "配置有效：%s  %s@%s:%s  %s  组件=%s"
                    % (
                        site,
                        cfg["USER"],
                        cfg["HOST"],
                        cfg["PORT"],
                        cfg["DIR"],
                        cfg.get("COMPONENT") or "all",
                    )
                )
            except ValueError as exc:
                failed = True
                print("配置无效：%s" % exc)
        if failed:
            raise SystemExit(1)
        return

    if action == "init":
        site = resolve_init_site()
        init_site(site)
        return

    site, path, needs_init = choose_site(action)
    if needs_init or not path.exists():
        if not sys.stdin.isatty():
            raise ValueError("厂端 %s 尚未配置，请先运行 task deploy:init SITE=%s" % (site, site))
        init_site(site)
    cfg = load_site(site, path)
    component = (
        os.environ.get("COMPONENT") or cfg.get("COMPONENT") or "all"
    ).strip().lower()
    if component not in ("server", "agent", "all"):
        raise ValueError("COMPONENT 必须为 server、agent 或 all")
    cfg["COMPONENT"] = component
    ensure_tools(action, component)
    interactive = sys.stdin.isatty()
    sql = local_sql() if action in ("check", "deploy", "status") else None
    with tempfile.TemporaryDirectory(prefix="wb-deploy-") as session:
        ssh = SSH(cfg, session)
        print(
            "%s %s@%s:%s %s 组件=%s"
            % (action, cfg["USER"], cfg["HOST"], cfg["PORT"], cfg["DIR"], component),
            flush=True,
        )
        if action == "history":
            print(probe(ssh, "history", cfg))
            return
        if action in ("check", "status"):
            state = probe(ssh, action, cfg, sql=sql)
            print(state_text(state))
            if action == "check":
                print_check_notes(state)
            return

        # Mutations first perform the same read-only preflight.
        probe_action = "check" if action in ("deploy", "backup") else "status"
        probe_sql = sql if action == "deploy" and component in ("server", "all") else None
        state = probe(ssh, probe_action, cfg, sql=probe_sql)
        print(state_text(state))
        if action == "deploy":
            build_result = None
            with ThreadPoolExecutor(max_workers=1) as pool:
                future = pool.submit(build, component)
                # Preflight is already complete; build while the remote stays untouched.
                build_result = future.result()
            run_deploy(ssh, cfg, state, build_result, sql if component in ("server", "all") else None)
            return
        if action == "backup":
            run_backup(ssh, cfg, state)
            return
        if action == "rollback":
            run_rollback(ssh, cfg, state)
            return


if __name__ == "__main__":
    try:
        started = time.monotonic()
        main(sys.argv[1] if len(sys.argv) > 1 else "check")
        print("总耗时 %.1fs" % (time.monotonic() - started))
    except (EOFError, KeyboardInterrupt):
        sys.exit("已取消")
    except subprocess.CalledProcessError as exc:
        sys.exit("命令执行失败：%s（退出码 %s）" % (exc.cmd[0], exc.returncode))
    except subprocess.SubprocessError as exc:
        sys.exit("命令执行失败：%s" % exc)
    except (ValueError, RuntimeError, OSError) as exc:
        sys.exit(str(exc))
