"""Remote deployment worker for weigh-bridge sites (Python 3 stdlib only).

Read-only actions are invoked over SSH stdin. Mutations run inside a transient
user systemd unit started by the local client so an SSH disconnect does not
interrupt a release, backup or migration.
"""

import base64
import fcntl
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import time
import traceback
from pathlib import Path
from urllib.parse import unquote, urlsplit
from urllib.request import urlopen

KINDS = ("schema", "seed")
PROGRAMS = (
    "weighbridge-server",
    "weighbridge-migrate",
    "weighbridge-agent-printer",
    "weighbridge-serial-agent",
)
BUSINESS = "weighbridge-business.service"
AGENT = "weighbridge-agent-printer.service"
SERIAL = "weighbridge-serial-agent.service"
DEFAULT_SERVICES = {
    "server": [BUSINESS, SERIAL],
    "agent": [AGENT],
    "all": [BUSINESS, AGENT, SERIAL],
}


def now_iso():
    return time.strftime("%Y-%m-%dT%H:%M:%S%z")


def require(ok, msg):
    if not ok:
        raise RuntimeError(msg)


def digest(path):
    with Path(path).open("rb") as stream:
        h = hashlib.sha256()
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(chunk)
        return h.hexdigest()


def proc_exe_digest(pid):
    path = Path("/proc") / str(pid) / "exe"
    try:
        return digest(path)
    except OSError as exc:
        # 受限 ptrace 环境中同级用户无法读取 /proc/<pid>/exe，退回受限 sudo。
        rc, out, _ = attempt("sudo", "-n", "sha256sum", str(path), timeout=30)
        if rc == 0 and out.strip():
            return out.split()[0]
        raise exc


def sql_files(root):
    root = Path(root)
    return {
        str(p.relative_to(root)): digest(p)
        for k in KINDS
        for p in sorted((root / "migrations" / k).glob("*.sql"))
    }


def save(path, data):
    path = Path(path)
    tmp = path.with_name(path.name + ".tmp-" + str(os.getpid()))
    with tmp.open("w") as out:
        json.dump(data, out, ensure_ascii=False)
        out.flush()
        os.fsync(out.fileno())
    tmp.replace(path)


def attempt(*cmd, timeout=60, env=None, cwd=None, input=None):
    try:
        r = subprocess.run(
            cmd,
            input=input,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            timeout=timeout,
            env=env,
            cwd=cwd,
        )
        return (
            r.returncode,
            r.stdout.decode(errors="replace").strip(),
            r.stderr.decode(errors="replace").strip(),
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return 1, "", str(exc)


def must(*cmd, timeout=60, env=None, cwd=None, input=None):
    rc, out, err = attempt(*cmd, timeout=timeout, env=env, cwd=cwd, input=input)
    if rc != 0:
        raise RuntimeError((cmd[0] + " 失败：" + (err or out))[-900:])
    return out


def versions(files, actual):
    pending = {}
    for kind in KINDS:
        nums = sorted(
            int(Path(name).name.split("_")[0])
            for name in files
            if name.startswith("migrations/" + kind + "/")
        )
        old = actual.get(kind, [])
        require(
            nums and nums[0] > 0 and len(nums) == len(set(nums)) and nums[: len(old)] == old,
            kind + " 迁移历史异常（数据库版本与待部署文件不匹配）",
        )
        pending[kind] = nums[len(old) :]
    return pending


def parse_scalar(raw):
    raw = raw.strip()
    if not raw:
        return ""
    if raw[0] == '"':
        end = raw.rfind('"')
        if end > 0:
            try:
                return json.loads(raw[: end + 1])
            except ValueError:
                pass
    if raw[0] == "'":
        end = raw.find("'", 1)
        if end > 0:
            return raw[1:end]
    match = re.search(r"\s+#", raw)
    if match:
        raw = raw[: match.start()].rstrip()
    return raw


def parse_simple_yaml(text):
    root = {}
    stack = [(-1, root)]
    for line in text.splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        indent = len(line) - len(line.lstrip(" "))
        content = line.strip()
        if content.startswith("- ") or ":" not in content:
            continue
        key, _, rest = content.partition(":")
        key = key.strip()
        value = rest.strip()
        while stack and indent <= stack[-1][0]:
            stack.pop()
        parent = stack[-1][1]
        if value == "":
            node = {}
            parent[key] = node
            stack.append((indent, node))
        else:
            parent[key] = parse_scalar(value)
    return root


def load_yaml_file(path):
    text = Path(path).read_text()
    try:
        data = json.loads(text)
        if isinstance(data, dict):
            return data
    except ValueError:
        pass
    return parse_simple_yaml(text)


def config_document(path):
    text = Path(path).read_text()
    try:
        data = json.loads(text)
    except ValueError:
        data = parse_simple_yaml(text)
    if not isinstance(data, dict):
        raise RuntimeError("配置文件格式无效：" + str(path))
    return text, data


def wecom_key_present(path):
    if not Path(path).is_file():
        return False
    _, data = config_document(path)
    section = data.get("wecom")
    if section is None:
        return False
    if not isinstance(section, dict):
        raise RuntimeError("配置文件 wecom 段格式无效：" + str(path))
    return bool(str(section.get("secret_key") or "").strip())


def ensure_wecom_key(path):
    path = Path(path)
    text, data = config_document(path)
    section = data.get("wecom")
    if section is not None and not isinstance(section, dict):
        raise RuntimeError("配置文件 wecom 段格式无效：" + str(path))
    if isinstance(section, dict) and str(section.get("secret_key") or "").strip():
        return False
    key = base64.b64encode(os.urandom(32)).decode("ascii")
    try:
        raw = json.loads(text)
    except ValueError:
        raw = None
    if isinstance(raw, dict):
        section = raw.get("wecom")
        if section is None:
            section = {}
        section["secret_key"] = key
        raw["wecom"] = section
        updated = json.dumps(raw, ensure_ascii=False, indent=2) + "\n"
    else:
        lines = text.splitlines(keepends=True)
        header = None
        for index, line in enumerate(lines):
            if re.match(r"^wecom\s*:", line):
                if not re.match(r"^wecom\s*:\s*(?:#.*)?$", line.rstrip("\r\n")):
                    raise RuntimeError("无法自动补充 wecom.secret_key，请手工维护：" + str(path))
                header = index
                break
        if header is not None:
            if not lines[header].endswith("\n"):
                lines[header] += "\n"
            replaced = False
            for index in range(header + 1, len(lines)):
                line = lines[index]
                if line.strip() and not line[0].isspace() and not line.lstrip().startswith("#"):
                    break
                match = re.match(r"^(\s+)secret_key\s*:.*$", line.rstrip("\n"))
                if match:
                    lines[index] = match.group(1) + 'secret_key: "' + key + '"\n'
                    replaced = True
                    break
            if not replaced:
                lines.insert(header + 1, '  secret_key: "' + key + '"\n')
            updated = "".join(lines)
        else:
            prefix = text
            if prefix and not prefix.endswith("\n"):
                prefix += "\n"
            if prefix.strip():
                prefix += "\n"
            updated = prefix + 'wecom:\n  secret_key: "' + key + '"\n'
    stat = path.stat()
    tmp = path.with_name(path.name + ".tmp-" + str(os.getpid()))
    try:
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, stat.st_mode & 0o777)
        with os.fdopen(fd, "w") as stream:
            stream.write(updated)
            stream.flush()
            os.fsync(stream.fileno())
        os.chmod(tmp, stat.st_mode & 0o777)
        os.replace(tmp, path)
    except Exception:
        try:
            tmp.unlink()
        except OSError:
            pass
        raise
    return True


def deep_merge(base, override):
    out = dict(base)
    for key, value in override.items():
        if isinstance(value, dict) and isinstance(out.get(key), dict):
            out[key] = deep_merge(out[key], value)
        else:
            out[key] = value
    return out


def parse_environment(text):
    env = {}
    for token in re.findall(r'(?:[^\s"]+|"[^"]*")+', text or ""):
        key, sep, value = token.partition("=")
        if sep:
            env[key] = value.strip('"')
    return env


class Systemd:
    def __init__(self, scope, sudo=False):
        self.scope = scope
        self.sudo = sudo
        self.env = dict(os.environ)
        if scope == "user":
            uid = os.getuid()
            runtime = "/run/user/" + str(uid)
            current = self.env.get("XDG_RUNTIME_DIR", "")
            if not current or not Path(current).is_dir():
                self.env["XDG_RUNTIME_DIR"] = runtime
            if not self.env.get("DBUS_SESSION_BUS_ADDRESS"):
                self.env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=" + runtime + "/bus"

    def base(self):
        cmd = ["sudo", "-n"] if self.sudo else []
        cmd.append("systemctl")
        if self.scope == "user":
            cmd.append("--user")
        return cmd

    def show(self, unit, prop):
        rc, out, _ = attempt(
            *self.base(), "show", unit, "-p", prop, "--value", timeout=20, env=self.env
        )
        return out.strip() if rc == 0 else ""

    def run(self, *args, timeout=60, check=True):
        rc, out, err = attempt(
            *self.base(), *args, timeout=timeout, env=self.env
        )
        if check and rc != 0:
            raise RuntimeError("systemctl 失败：" + (err or out)[-600:])
        return out


def detect_systemd(configured):
    scope = (configured or "auto").lower()
    if scope not in ("auto", "user", "system"):
        raise RuntimeError("DEPLOY_SYSTEMD 必须为 auto、user 或 system")
    if scope == "auto":
        user = Systemd("user")
        load = user.show(BUSINESS, "LoadState")
        if load not in ("", "not-found"):
            return user
        system = Systemd("system", sudo=os.geteuid() != 0)
        load = system.show(BUSINESS, "LoadState")
        if load not in ("", "not-found"):
            return system
        agent_load = user.show(AGENT, "LoadState")
        return user if agent_load not in ("", "not-found") else user
    if scope == "user":
        return Systemd("user")
    return Systemd("system", sudo=os.geteuid() != 0)


class Database:
    def __init__(self, cfg, options):
        self.cfg = cfg
        self.options = options
        url = str(cfg.get("url") or "")
        parsed = urlsplit(url) if url else None
        host = (parsed.hostname if parsed else None) or str(cfg.get("host") or "127.0.0.1")
        port = str((parsed.port if parsed else None) or cfg.get("port") or 5432)
        path = (parsed.path if parsed else "").lstrip("/")
        user = unquote(parsed.username or "") if parsed else ""
        password = unquote(parsed.password or "") if parsed else ""
        if not user:
            user = str(cfg.get("username") or "")
        if not password:
            password = str(cfg.get("password") or "")
        self.host = host
        self.port = port
        self.name = path or str(cfg.get("name") or "weighbridge")
        self.user = user
        self.password = password
        self.container = ""
        self.backend = ""
        if not self.user:
            raise RuntimeError("数据库配置缺少用户名")
        mode = str(options.get("DB_MODE") or "auto").lower()
        if mode not in ("auto", "local", "docker"):
            raise RuntimeError("DEPLOY_DB_MODE 必须为 auto、local 或 docker")
        errors = []
        if mode in ("auto", "local"):
            if all(shutil.which(t) for t in ("psql", "pg_dump", "pg_restore")):
                self.backend = "local"
                try:
                    if self.sql("SELECT 1") == "1":
                        return
                    errors.append("local: SELECT 1 返回异常")
                except RuntimeError as exc:
                    errors.append("local: " + str(exc))
                self.backend = ""
            else:
                errors.append("local: 缺少 psql/pg_dump/pg_restore")
            if mode == "local":
                raise RuntimeError("本机 PostgreSQL 工具不可用：" + "; ".join(errors))
        container = str(options.get("DB_CONTAINER") or "")
        if not container and mode in ("auto", "docker"):
            rc, out, _ = attempt(
                "docker", "ps", "--format", "{{.Names}}\t{{.Image}}", timeout=20
            )
            if rc == 0:
                candidates = [
                    line.split("\t")[0]
                    for line in out.splitlines()
                    if len(line.split("\t")) == 2 and "postgres" in line.split("\t")[1].lower()
                ]
                if len(candidates) == 1:
                    container = candidates[0]
                elif len(candidates) > 1:
                    errors.append("docker: 发现多个 PostgreSQL 容器，请设置 DEPLOY_DB_CONTAINER")
        if mode in ("auto", "docker"):
            if container:
                self.container = container
                self.backend = "docker"
                try:
                    if self.sql("SELECT 1") == "1":
                        return
                    errors.append("docker: SELECT 1 返回异常")
                except RuntimeError as exc:
                    errors.append("docker: " + str(exc))
                self.backend = ""
            else:
                errors.append("docker: 未找到 PostgreSQL 容器")
        raise RuntimeError("无法连接 PostgreSQL：" + "; ".join(errors))

    def local_env(self):
        env = dict(os.environ)
        if self.password:
            env["PGPASSWORD"] = self.password
        return env

    def _docker_env_args(self):
        args = []
        if self.password:
            args += ["-e", "PGPASSWORD=" + self.password]
        return args

    def sql(self, query, db=None):
        if self.backend == "local":
            return must(
                "psql",
                "-XAtq",
                "-v",
                "ON_ERROR_STOP=1",
                "-h",
                self.host,
                "-p",
                self.port,
                "-U",
                self.user,
                "-d",
                db or self.name,
                "-c",
                query,
                env=self.local_env(),
                timeout=120,
            )
        if self.backend == "docker":
            return must(
                "docker",
                "exec",
                "-i",
                *self._docker_env_args(),
                self.container,
                "psql",
                "-XAtq",
                "-v",
                "ON_ERROR_STOP=1",
                "-U",
                self.user,
                "-d",
                db or self.name,
                "-c",
                query,
                timeout=120,
            )
        raise RuntimeError("数据库后端未初始化")

    def applied(self):
        result = {}
        for kind in KINDS:
            table = "goose_" + kind + "_db_version"
            exists = self.sql(
                "SELECT to_regclass('%s') IS NOT NULL" % table
            )
            if exists != "t":
                result[kind] = []
                continue
            rows = self.sql(
                "SELECT version_id FROM %s WHERE is_applied AND version_id > 0 ORDER BY version_id"
                % table
            )
            result[kind] = [int(line) for line in rows.splitlines() if line.strip()]
        return result

    def size(self):
        return int(self.sql("SELECT pg_database_size(current_database())") or "0")

    def other_connections(self):
        return int(
            self.sql(
                "SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() "
                "AND pid<>pg_backend_pid() AND backend_type='client backend'"
            )
            or "0"
        )

    def dump(self, target):
        target = Path(target)
        if self.backend == "local":
            with target.open("xb") as out:
                r = subprocess.run(
                    [
                        "pg_dump",
                        "-h",
                        self.host,
                        "-p",
                        self.port,
                        "-U",
                        self.user,
                        "-Fc",
                        "-d",
                        self.name,
                    ],
                    stdout=out,
                    stderr=subprocess.PIPE,
                    env=self.local_env(),
                    timeout=1800,
                )
            require(r.returncode == 0, "pg_dump 失败：" + r.stderr.decode(errors="replace")[-600:])
            return
        if self.backend == "docker":
            with target.open("xb") as out:
                r = subprocess.run(
                    [
                        "docker",
                        "exec",
                        "-i",
                        *self._docker_env_args(),
                        self.container,
                        "pg_dump",
                        "-U",
                        self.user,
                        "-Fc",
                        "-d",
                        self.name,
                    ],
                    stdout=out,
                    stderr=subprocess.PIPE,
                    timeout=1800,
                )
            require(r.returncode == 0, "pg_dump 失败：" + r.stderr.decode(errors="replace")[-600:])
            return
        raise RuntimeError("数据库后端未初始化")

    def restore_list(self, source):
        source = Path(source)
        if self.backend == "local":
            out = must("pg_restore", "--list", str(source), timeout=300)
        elif self.backend == "docker":
            out = must(
                "docker",
                "exec",
                "-i",
                self.container,
                "pg_restore",
                "--list",
                input=source.read_bytes(),
                timeout=300,
            )
        else:
            raise RuntimeError("数据库后端未初始化")
        require(bool(out.strip()), "数据库备份校验为空")
        return out

    def restore_to(self, db_name, source):
        source = Path(source)
        if self.backend == "local":
            must(
                "pg_restore",
                "--exit-on-error",
                "-h",
                self.host,
                "-p",
                self.port,
                "-U",
                self.user,
                "-d",
                db_name,
                str(source),
                env=self.local_env(),
                timeout=1800,
            )
            return
        if self.backend == "docker":
            must(
                "docker",
                "exec",
                "-i",
                *self._docker_env_args(),
                self.container,
                "pg_restore",
                "--exit-on-error",
                "-U",
                self.user,
                "-d",
                db_name,
                input=source.read_bytes(),
                timeout=1800,
            )
            return
        raise RuntimeError("数据库后端未初始化")


def unit_binary(info):
    if not info:
        return ""
    match = re.search(r"/current/bin/(weighbridge-[a-z0-9-]+)", info.get("exec", ""))
    if match:
        return match.group(1)
    unit = info.get("unit", "")
    if unit == BUSINESS:
        return "weighbridge-server"
    if unit == AGENT:
        return "weighbridge-agent-printer"
    if unit == SERIAL:
        return "weighbridge-serial-agent"
    return ""


def critical_state(state):
    return {
        "current": state.get("current"),
        "binaries": state.get("binaries"),
        "applied": state.get("applied"),
        "pending": state.get("pending"),
        "sql_history": state.get("sql_history"),
        "managed_units": state.get("managed_units"),
        "services": {
            unit: {
                "exists": info.get("exists"),
                "active": info.get("active"),
                "pid": info.get("pid"),
            }
            for unit, info in (state.get("services") or {}).items()
        },
    }


class Deploy:
    def __init__(self, c):
        self.c = c
        self.rev = str(c.get("id") or "manual-" + time.strftime("%Y%m%d-%H%M%S"))
        self.root = Path(str(c["DIR"]))
        self.state = self.root / ".deployment"
        self.db_dir = self.root / "backups"
        self.stage = self.state / "staging" / self.rev
        self.backup = self.db_dir / self.rev
        self.release = self.root / "releases" / self.rev
        self.current = self.root / "current"
        self.sysd = detect_systemd(c.get("SYSTEMD"))
        self.app_env = str(c.get("APP_ENV") or "").strip()
        self.component = str(c.get("component") or "all").lower()
        self.manages_server_component = self.component in ("server", "all")
        self.has_server = (self.root / "configs" / "config.yaml").is_file()
        self.config = {}
        self.db = None
        self.db_error = ""
        self.base = ""
        self.managed_units = []
        self.missing_units = []
        self.service_infos = {}

    def phase(self, value):
        print(value, flush=True)
        try:
            save(self.stage / "phase.json", {"phase": value, "time": now_iso()})
        except OSError:
            pass

    def current_target(self):
        try:
            return self.current.resolve(strict=True)
        except OSError:
            return None

    def service_info(self, unit):
        info = {
            "unit": unit,
            "exists": False,
            "load": "",
            "active": "",
            "sub": "",
            "pid": "",
            "exec": "",
            "env": "",
        }
        load = self.sysd.show(unit, "LoadState")
        if load in ("", "not-found"):
            return info
        info["exists"] = True
        info["load"] = load
        info["active"] = self.sysd.show(unit, "ActiveState")
        info["sub"] = self.sysd.show(unit, "SubState")
        info["pid"] = self.sysd.show(unit, "MainPID")
        info["exec"] = self.sysd.show(unit, "ExecStart")
        info["env"] = self.sysd.show(unit, "Environment")
        return info

    def resolve_units(self):
        component = str(self.c.get("component") or "all").lower()
        require(component in ("server", "agent", "all"), "COMPONENT 必须为 server、agent 或 all")
        requested = self.c.get("SERVICES")
        if isinstance(requested, str):
            requested = [s.strip() for s in requested.split(",") if s.strip()]
        if not requested:
            requested = list(DEFAULT_SERVICES[component])
        seen = set()
        units = []
        missing = []
        infos = {}
        for unit in requested:
            if unit in seen:
                continue
            seen.add(unit)
            info = self.service_info(unit)
            infos[unit] = info
            if info["exists"]:
                if unit == SERIAL and "/current/bin/weighbridge-serial-agent" not in info["exec"]:
                    # A serial unit outside the release layout is managed separately.
                    continue
                units.append(unit)
            else:
                missing.append(unit)
        if SERIAL not in seen and component in ("server", "all"):
            info = self.service_info(SERIAL)
            infos[SERIAL] = info
            if info["exists"] and "/current/bin/weighbridge-serial-agent" in info["exec"]:
                units.append(SERIAL)
        self.service_infos = infos
        self.managed_units = units
        self.missing_units = missing
        component_required = {
            "server": [BUSINESS],
            "agent": [AGENT],
            "all": [],
        }[component]
        for unit in component_required:
            require(
                any(u == unit for u in units),
                "缺少必需的服务 unit：" + unit,
            )
        require(units, "没有可管理的服务 unit")
        if self.has_server and component in ("server", "all"):
            require(BUSINESS in units, "缺少必需的服务 unit：" + BUSINESS)

    def load_config(self):
        if not self.has_server:
            return
        configs = self.root / "configs"
        base = load_yaml_file(configs / "config.yaml")
        env_name = self.app_env
        if not env_name:
            business = self.service_info(BUSINESS)
            env_map = parse_environment(business.get("env", ""))
            env_name = env_map.get("APP_ENV", "")
        if not env_name:
            if (configs / "config.prod.yaml").is_file():
                env_name = "prod"
            elif (configs / "config.dev.yaml").is_file():
                env_name = "dev"
            else:
                env_name = "prod"
        self.app_env = env_name
        env_file = configs / ("config." + env_name + ".yaml")
        if env_file.is_file():
            base = deep_merge(base, load_yaml_file(env_file))
        self.config = base

    def detect_base_url(self):
        if not self.has_server:
            return
        configured = str(self.c.get("HEALTH_URL") or "").strip().rstrip("/")
        if configured:
            if configured.endswith("/health"):
                configured = configured[: -len("/health")]
            self.base = configured
            return
        address = str((self.config.get("http") or {}).get("address") or "")
        port = str(self.c.get("API_PORT") or "").strip()
        if not port:
            if ":" in address:
                port = address.rsplit(":", 1)[1].strip()
            else:
                port = "8080"
        host = "127.0.0.1"
        self.base = "http://" + host + ":" + port

    def check_http(self, index=None):
        for endpoint in ("/health", "/ready"):
            with urlopen(self.base + endpoint, timeout=5) as response:
                require(response.status == 200, self.base + endpoint)
        if index:
            with urlopen(self.base + "/", timeout=10) as response:
                body = response.read()
                require(
                    response.status == 200
                    and hashlib.sha256(body).hexdigest() == index,
                    "内嵌 Web 首页校验失败",
                )

    def wait_http(self, index=None, attempts=60):
        last = ""
        for _ in range(attempts):
            try:
                self.check_http(index)
                return
            except Exception as exc:  # noqa: BLE001 - retry until ready or timeout
                last = str(exc)
                time.sleep(1)
        raise RuntimeError("服务健康检查未通过：" + last)

    def pending_work(self):
        result = {"recent_prints": 0, "unresolved_prints": 0, "active_scales": 0}
        if not self.has_server or self.db is None:
            return result
        try:
            counts = self.db.sql(
                "SELECT "
                "count(*) FILTER (WHERE initiated_at > now() - interval '24 hours'), "
                "count(*) FROM wb_print_attempt "
                "WHERE closed_at IS NULL AND status IN ('initiated','unknown')"
            )
            parts = (counts or "0|0").replace("|", " ").split()
            if len(parts) >= 2:
                result["recent_prints"] = int(parts[0])
                result["unresolved_prints"] = int(parts[1])
        except RuntimeError:
            pass
        try:
            result["active_scales"] = int(
                self.db.sql(
                    "SELECT count(*) FROM wb_scale_session "
                    "WHERE holder_user_id IS NOT NULL "
                    "AND (expires_at IS NULL OR expires_at > now())"
                )
                or "0"
            )
        except RuntimeError:
            pass
        return result

    def check(self, action):
        require(self.root.is_dir(), "部署目录不存在：" + str(self.root))
        require(self.current.is_symlink() or self.current.exists(), "current 不存在，站点尚未安装")
        current_target = self.current_target()
        require(
            current_target is not None and current_target.is_dir(),
            "current 指向的 release 不存在",
        )
        self.resolve_units()
        self.load_config()
        self.detect_base_url()

        db_error = ""
        applied = {k: [] for k in KINDS}
        if self.has_server:
            try:
                try:
                    database_cfg = self.config.get("database") or {}
                    require(bool(database_cfg), "配置缺少 database 段")
                    self.db = Database(database_cfg, self.c)
                    applied = self.db.applied()
                except Exception as exc:  # noqa: BLE001 - status must stay readable
                    if action == "status":
                        db_error = str(exc)
                        self.db = None
                    else:
                        raise
            except Exception:
                raise

        info = {}
        for unit in sorted(set(self.managed_units) | set(self.missing_units)):
            info[unit] = self.service_info(unit)
        for unit in self.managed_units:
            self.service_infos[unit] = info[unit]

        binaries = {}
        bin_dir = current_target / "bin"
        if bin_dir.is_dir():
            for name in PROGRAMS:
                path = bin_dir / name
                if path.is_file():
                    binaries[name] = digest(path)

        running = False
        server_digest = binaries.get("weighbridge-server", "")
        if self.has_server and BUSINESS in info:
            business = info[BUSINESS]
            if business["exists"] and business["active"] == "active" and business["pid"] not in ("", "0"):
                try:
                    running = proc_exe_digest(business["pid"]) == server_digest
                except OSError:
                    running = False

        sql_current = sql_files(current_target) if self.has_server else {}
        sql_new = self.c.get("sql") if self.has_server else None
        if self.has_server and sql_new:
            require(
                all(sql_new.get(name) == sha for name, sha in sql_current.items()),
                "历史迁移被修改或删除",
            )
        pending = {k: [] for k in KINDS}
        if self.has_server and db_error and action == "status":
            pending = None
        elif self.has_server:
            files_for_pending = sql_new or sql_current
            if self.db is not None and files_for_pending:
                pending = versions(files_for_pending, applied)
            elif sql_new:
                pending = versions(sql_new, applied)

        prints = self.pending_work()
        disk_free = shutil.disk_usage(self.root).free if self.root.exists() else 0
        db_size = 0
        if self.db is not None:
            try:
                db_size = self.db.size()
            except RuntimeError:
                db_size = 0
        disk_ok = disk_free > db_size * 3 + 500 * 1024 * 1024

        blocked = None
        marker = self.state / "blocked.json"
        if marker.is_file():
            try:
                blocked = json.loads(marker.read_text())
            except ValueError:
                blocked = {"phase": "unknown"}

        result = {
            "site": self.c.get("SITE", ""),
            "root": str(self.root),
            "current": current_target.name,
            "current_path": str(current_target),
            "has_server": self.has_server,
            "manages_server": BUSINESS in self.managed_units and self.has_server,
            "app_env": self.app_env,
            "base_url": self.base,
            "systemd_scope": self.sysd.scope,
            "services": info,
            "managed_units": list(self.managed_units),
            "missing_units": list(self.missing_units),
            "binaries": binaries,
            "running": running,
            "applied": applied,
            "pending": pending,
            "sql_current": sql_current,
            "sql_history": hashlib.sha256(
                json.dumps(sql_current, sort_keys=True).encode()
            ).hexdigest(),
            "db": {
                "backend": self.db.backend if self.db else "",
                "name": self.db.name if self.db else "",
                "container": self.db.container if self.db else "",
                "error": db_error,
            },
            "prints": prints,
            "scales": prints["active_scales"],
            "disk_free": disk_free,
            "disk_ok": disk_ok,
            "blocked": blocked,
            "releases": sorted(
                p.name
                for p in (self.root / "releases").iterdir()
                if p.is_dir() and (p / "manifest.json").is_file()
            )
            if (self.root / "releases").is_dir()
            else [],
            "time": now_iso(),
        }
        return result

    def record_history(self, action, status, before=None, meta=None):
        entry = {
            "time": now_iso(),
            "action": action,
            "id": self.rev,
            "status": status,
            "site": self.c.get("SITE", ""),
            "commit": (meta or {}).get("commit", self.c.get("commit", "")),
            "component": self.c.get("component", ""),
            "backup": str(self.backup) if self.backup.exists() else "",
        }
        if meta:
            entry["binaries"] = meta.get("binaries", {})
        if before:
            entry["previous"] = before.get("current", "")
        try:
            self.state.mkdir(parents=True, exist_ok=True)
            with (self.state / "history.jsonl").open("a") as out:
                out.write(json.dumps(entry, ensure_ascii=False) + "\n")
        except OSError as exc:
            print("警告：写入发布历史失败：" + str(exc))

    def service_stop(self, unit):
        self.phase("stopping " + unit)
        self.sysd.run("stop", unit, timeout=150)

    def service_restart_or_start(self, unit):
        active = self.sysd.show(unit, "ActiveState")
        action = "restart" if active == "active" else "start"
        if action == "start":
            self.sysd.run("enable", unit, timeout=60, check=False)
        self.sysd.run(action, unit, timeout=150)

    def wait_idle(self, attempts=20):
        if self.db is None:
            return
        for _ in range(attempts):
            if self.db.other_connections() == 0:
                return
            time.sleep(1)
        raise RuntimeError("数据库仍有其他客户端连接，无法安全迁移")

    def snapshot(self, before, manual=False):
        self.phase("backup")
        require(not self.backup.exists(), "备份目录已存在：" + str(self.backup))
        self.db_dir.mkdir(parents=True, exist_ok=True)
        self.backup.mkdir(mode=0o700)
        source_release = self.current_target()
        if source_release and source_release.is_dir():
            for name in ("bin", "migrations"):
                src = source_release / name
                if src.is_dir():
                    shutil.copytree(src, self.backup / name, symlinks=True)
            for name in ("manifest.json",):
                src = source_release / name
                if src.is_file():
                    shutil.copy2(src, self.backup / name)
        configs = self.root / "configs"
        if configs.is_dir():
            shutil.copytree(configs, self.backup / "configs", symlinks=True)
        for rel in ("agent/agent.env",):
            src = self.root / rel
            if src.is_file():
                dst = self.backup / rel
                dst.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(src, dst)
        agent_state = self.root / "agent" / "state"
        if agent_state.is_dir():
            shutil.copytree(agent_state, self.backup / "agent" / "state", symlinks=True)
        if self.db is not None:
            dump = self.backup / "database.dump"
            self.db.dump(dump)
            self.db.restore_list(dump)
            print("数据库备份已校验：%s（%.1f MB）" % (dump, dump.stat().st_size / 1048576))
        if str(self.c.get("BACKUP_DATA") or "").lower() in ("1", "true", "yes"):
            data_dir = self.root / "data"
            if data_dir.is_dir():
                self.phase("backup-data")
                shutil.copytree(data_dir, self.backup / "data", symlinks=True)
        files = {}
        for path in sorted(self.backup.rglob("*")):
            if path.is_file() and path.name not in ("manifest.json", "success"):
                files[str(path.relative_to(self.backup))] = digest(path)
        info = {
            "id": self.rev,
            "kind": "manual" if manual else "pre-deploy",
            "time": now_iso(),
            "action": self.c.get("action", ""),
            "commit": self.c.get("commit", ""),
            "component": self.c.get("component", ""),
            "current": source_release.name if source_release else "",
            "applied": before.get("applied", {}),
            "pending": before.get("pending", {}),
            "db": before.get("db", {}),
            "files": files,
        }
        if manual:
            for path in self.backup.rglob("*"):
                if path.is_dir():
                    try:
                        path.chmod(0o700)
                    except OSError:
                        pass
            save(self.backup / "manifest.json", info)
            (self.backup / "success").touch()
            print("备份完成", self.backup)
        else:
            save(self.backup / "manifest.json", info)
            (self.backup / "success").touch()
        return info

    def verify_restore(self, before):
        require(self.db is not None and self.backup.joinpath("database.dump").is_file(), "缺少备份文件")
        self.phase("verify-restore")
        temp = self.db.name + "_wb_restore_" + re.sub(r"[^a-z0-9]", "", self.rev.lower())[-8:]
        try:
            self.db.sql(
                'CREATE DATABASE "%s" OWNER "%s" TEMPLATE template0' % (temp, self.db.user),
                db="postgres",
            )
            self.db.restore_to(temp, self.backup / "database.dump")
            # Query the temporary database explicitly to compare migration versions.
            restored = {}
            for kind in KINDS:
                table = "goose_" + kind + "_db_version"
                exists = self.db.sql(
                    "SELECT to_regclass('%s') IS NOT NULL" % table, db=temp
                )
                if exists != "t":
                    restored[kind] = []
                    continue
                rows = self.db.sql(
                    "SELECT version_id FROM %s WHERE is_applied AND version_id > 0 ORDER BY version_id"
                    % table,
                    db=temp,
                )
                restored[kind] = [int(x) for x in rows.splitlines() if x.strip()]
            require(restored == before["applied"], "临时库还原版本不符")
            print("备份还原演练通过", temp)
        finally:
            try:
                self.db.sql('DROP DATABASE IF EXISTS "%s"' % temp, db="postgres")
            except Exception as exc:  # noqa: BLE001 - cleanup failure is only a warning
                print("警告：临时库清理失败：" + str(exc))

    def build_candidate(self, before):
        c = self.c
        current = self.current_target()
        require(current is not None and current.is_dir(), "当前 release 不存在")
        if self.release.exists():
            shutil.rmtree(self.release)
        shutil.copytree(current, self.release, symlinks=True)
        if self.has_server:
            cfg_link = self.release / "configs"
            if cfg_link.is_symlink() or cfg_link.is_file():
                cfg_link.unlink()
            elif cfg_link.is_dir():
                shutil.rmtree(cfg_link)
            cfg_link.symlink_to(self.root / "configs")
        staged_bin = self.stage / "bin"
        if staged_bin.is_dir():
            bin_dir = self.release / "bin"
            bin_dir.mkdir(exist_ok=True)
            for src in sorted(staged_bin.iterdir()):
                if not src.is_file():
                    continue
                require(src.name in PROGRAMS, "未知程序：" + src.name)
                dst = bin_dir / src.name
                shutil.copy2(src, dst)
                dst.chmod(0o755)
        if self.has_server and self.manages_server_component:
            stage_migrations = self.stage / "migrations"
            require(stage_migrations.is_dir(), "缺少 migrations 上传")
            target = self.release / "migrations"
            if target.exists():
                shutil.rmtree(target)
            shutil.copytree(stage_migrations, target)
            new_sql = c.get("sql") or {}
            require(sql_files(self.release) == new_sql, "上传 SQL 不符")
            pending = versions(new_sql, before["applied"])
            require(
                all(pending[k] == before["pending"][k] for k in KINDS),
                "待执行迁移与预检不符",
            )
        expected_applied = {
            k: list(before["applied"].get(k, []))
            + (
                list((before["pending"] or {}).get(k, []))
                if self.manages_server_component
                else []
            )
            for k in KINDS
        }
        binaries = {}
        bin_dir = self.release / "bin"
        if bin_dir.is_dir():
            for path in sorted(bin_dir.iterdir()):
                if path.is_file():
                    binaries[path.name] = digest(path)
        for unit in self.managed_units:
            binary = unit_binary(before["services"].get(unit))
            if binary:
                require(
                    (self.release / "bin" / binary).is_file(),
                    "新 release 缺少服务 %s 所需程序 %s" % (unit, binary),
                )
        meta = {
            "id": self.rev,
            "commit": c.get("commit", ""),
            "dirty": bool(c.get("dirty")),
            "component": c.get("component", "all"),
            "appEnv": self.app_env,
            "createdAt": now_iso(),
            "binaries": binaries,
            "migrations": sql_files(self.release) if self.has_server else {},
            "applied": expected_applied,
            "index": c.get("index"),
        }
        save(self.release / "manifest.json", meta)
        return self.release, meta

    def switch_current(self, target):
        target = Path(target)
        require(target.is_dir(), "目标 release 不存在：" + str(target))
        tmp = self.root / (".current-" + str(os.getpid()) + "-" + str(time.time_ns()))
        os.symlink(str(target), tmp)
        try:
            os.replace(tmp, self.current)
        finally:
            if tmp.is_symlink():
                tmp.unlink()

    def migrate(self, source, expected):
        self.phase("migrating")
        migrate_bin = source / "bin" / "weighbridge-migrate"
        require(migrate_bin.is_file(), "新 release 缺少 weighbridge-migrate")
        env = dict(os.environ)
        env["APP_ENV"] = self.app_env or "prod"
        must(
            str(migrate_bin),
            "up",
            "--kind",
            "all",
            cwd=source,
            env=env,
            timeout=1800,
        )
        require(self.db.applied() == expected, "迁移后数据库版本不符")

    def verify_release(self, source, meta, units):
        if self.has_server and BUSINESS in units:
            self.wait_http(meta.get("index"))
            pid = ""
            for _ in range(20):
                pid = self.sysd.show(BUSINESS, "MainPID")
                if pid and pid != "0":
                    break
                time.sleep(1)
            require(pid and pid != "0", "业务服务未运行")
            expected = meta.get("binaries", {}).get("weighbridge-server")
            if expected:
                require(
                    proc_exe_digest(pid) == expected,
                    "运行中的业务程序与发布文件不一致",
                )
        for unit in units:
            active = ""
            for _ in range(20):
                active = self.sysd.show(unit, "ActiveState")
                if active == "active":
                    break
                time.sleep(1)
            require(active == "active", "服务未处于 active：" + unit)

    def affected_units(self, before, changed_bins):
        units = []
        for unit in self.managed_units:
            binary = unit_binary(before["services"].get(unit))
            if binary in changed_bins:
                units.append(unit)
        return units

    def server_config_files(self):
        configs = self.root / "configs"
        env_name = self.app_env or "prod"
        return configs / "config.yaml", configs / ("config." + env_name + ".yaml")

    def wecom_key_configured(self):
        if not self.has_server:
            return True
        base, env_file = self.server_config_files()
        for path in (base, env_file):
            if wecom_key_present(path):
                return True
        return False

    def ensure_wecom_secret_key(self):
        if not self.has_server or not self.manages_server_component:
            return False
        base, env_file = self.server_config_files()
        for path in (base, env_file):
            if wecom_key_present(path):
                return False
        target = env_file if env_file.is_file() else base
        require(target.is_file(), "缺少配置文件，无法生成 wecom.secret_key：" + str(target))
        changed = ensure_wecom_key(target)
        if changed:
            print("已生成企业微信加密密钥 wecom.secret_key（保留原有配置）")
        return changed

    def deploy_publish(self, before):
        c = self.c
        marker = self.state / "blocked.json"
        require(not marker.exists(), "存在 blocked.json，前次发布未安全结束，请先人工检查")
        for rel, sha in (c.get("files") or {}).items():
            if rel in ("remote.py", "request.json"):
                continue
            require(
                (self.stage / rel).is_file() and digest(self.stage / rel) == sha,
                "上传文件校验失败：" + rel,
            )
        require(before["disk_ok"], "发布磁盘空间不足")
        has_server = bool(before["has_server"])
        migration = (
            self.manages_server_component
            and bool(before["pending"])
            and any(before["pending"].values())
        )
        old_sql = before.get("sql_current") or {}
        new_sql = c.get("sql") if has_server and self.manages_server_component else None
        staged_bin_dir = self.stage / "bin"
        staged_bins = {}
        if staged_bin_dir.is_dir():
            for path in staged_bin_dir.iterdir():
                if path.is_file():
                    staged_bins[path.name] = digest(path)
        current_bins = before.get("binaries") or {}
        changed_bins = {
            name: sha for name, sha in staged_bins.items() if current_bins.get(name) != sha
        }
        migrations_changed = (
            has_server and self.manages_server_component and new_sql != old_sql
        )
        needs_wecom_key = (
            has_server and self.manages_server_component and not self.wecom_key_configured()
        )
        if not changed_bins and not migration and not migrations_changed and not needs_wecom_key:
            self.phase("noop")
            print("线上程序一致，无待执行迁移，跳过部署")
            self.record_history("deploy", "noop", before=before)
            return

        if migration and str(c.get("FORCE") or "").lower() not in ("1", "true", "yes"):
            prints = before.get("prints") or {}
            require(
                int(prints.get("recent_prints", 0)) == 0,
                "最近 24 小时存在 %s 条未决打印尝试，已阻止迁移部署；请先核实处理，或确认无风险后设置 FORCE=true"
                % prints.get("recent_prints", 0),
            )
            require(
                int(prints.get("active_scales", 0)) == 0,
                "仍有 %s 个活跃称重台会话，已阻止迁移部署；请先释放会话，或确认无风险后设置 FORCE=true"
                % prints.get("active_scales", 0),
            )
            if int(prints.get("unresolved_prints", 0)) > int(prints.get("recent_prints", 0)):
                print(
                    "警告：另有 %d 条历史未决打印，请后续人工核实"
                    % (int(prints["unresolved_prints"]) - int(prints["recent_prints"]))
                )

        previous = self.current_target()
        units = list(self.managed_units)
        require(units, "没有可管理服务")
        affected = self.affected_units(before, changed_bins)
        if needs_wecom_key:
            affected = list(dict.fromkeys(affected + [BUSINESS]))
        if migration:
            affected = list(units)

        source, meta = self.build_candidate(before)
        save(
            marker,
            {
                "id": self.rev,
                "phase": "preparing",
                "time": now_iso(),
                "backup": str(self.backup),
                "previous": str(previous),
            },
        )
        stopped = False
        switched = False
        try:
            if migration:
                self.phase("stopping-services")
                for unit in units:
                    self.service_stop(unit)
                stopped = True
                self.wait_idle()
            self.snapshot(before)
            if has_server and self.manages_server_component:
                self.ensure_wecom_secret_key()
            if migration and str(c.get("VERIFY_RESTORE") or "").lower() in ("1", "true", "yes"):
                self.verify_restore(before)
            if migration and self.db is not None:
                self.wait_idle()
            if migration:
                self.migrate(source, meta["applied"])
            self.phase("installing")
            self.switch_current(source)
            switched = True
            self.sysd.run("daemon-reload", timeout=60, check=False)
            start_targets = list(units) if migration else list(dict.fromkeys(affected + [u for u in units if not self.is_active(u)]))
            self.phase("starting-services")
            for unit in start_targets:
                if unit in units:
                    self.service_restart_or_start(unit)
            self.verify_release(source, meta, units)
            if has_server and self.manages_server_component and self.db is not None:
                require(self.db.applied() == meta["applied"], "发布后数据库版本不符")
        except Exception:
            traceback.print_exc()
            db_changed = False
            if has_server and self.manages_server_component and self.db is not None:
                try:
                    db_changed = self.db.applied() != before.get("applied", {})
                except Exception:  # noqa: BLE001 - unknown database state is unsafe
                    db_changed = True
            if db_changed:
                self.phase("manual-intervention: database changed")
                save(
                    marker,
                    {
                        "id": self.rev,
                        "phase": "manual-intervention",
                        "reason": "数据库已发生变更或状态无法确认，禁止自动回退",
                        "time": now_iso(),
                        "backup": str(self.backup),
                        "previous": str(previous),
                    },
                )
                print("数据库已迁移或无法确认，已保留 blocked.json；禁止自动覆盖数据库，请人工检查。")
                self.record_history("deploy", "blocked", before=before)
                raise
            self.phase("recovering")
            if switched and previous is not None:
                self.switch_current(previous)
                self.sysd.run("daemon-reload", timeout=60, check=False)
            if stopped or switched or affected:
                for unit in units:
                    if unit in self.service_infos or self.sysd.show(unit, "LoadState") not in ("", "not-found"):
                        self.service_restart_or_start(unit)
                try:
                    old_meta = json.loads((previous / "manifest.json").read_text()) if previous else {}
                    self.verify_release(previous, old_meta, units)
                except Exception:  # noqa: BLE001 - report recovery issue, keep original error
                    traceback.print_exc()
            if self.release.exists() and previous is not None and self.release.resolve() != previous.resolve():
                shutil.rmtree(self.release, ignore_errors=True)
            if marker.exists():
                marker.unlink()
            self.phase("failed-safe")
            self.record_history("deploy", "failed-safe", before=before)
            raise
        (self.release / "success").touch()
        if marker.exists():
            marker.unlink()
        self.phase("success")
        self.record_history("deploy", "success", before=before, meta=meta)
        try:
            self.cleanup()
        except Exception:  # noqa: BLE001 - cleanup failure must not fail a verified deploy
            print("警告：清理旧版本未完成")
            traceback.print_exc()
        print("发布成功", self.rev)

    def is_active(self, unit):
        return self.sysd.show(unit, "ActiveState") == "active"

    def cleanup(self):
        keep = int(self.c.get("KEEP_RELEASES") or 7)
        if keep < 1:
            keep = 1

        def prune(folder, marker):
            base = self.root / folder
            if not base.is_dir():
                return
            entries = sorted(
                (
                    p
                    for p in base.iterdir()
                    if p.is_dir() and (p / marker).exists() and (p / "manifest.json").is_file()
                ),
                key=lambda p: p.name,
                reverse=True,
            )
            current_name = self.current_target().name if self.current_target() else ""
            kept = 0
            for entry in entries:
                if entry.name == current_name:
                    kept += 1
                    continue
                if kept < keep:
                    kept += 1
                    continue
                shutil.rmtree(entry, ignore_errors=True)
                print("已清理旧%s" % ("版本 " if folder == "releases" else "备份 ") + entry.name)

        prune("releases", "success")
        prune("backups", "success")
        staging_root = self.state / "staging"
        if staging_root.is_dir():
            cutoff = time.time() - 14 * 86400
            for entry in staging_root.iterdir():
                if entry.name == self.rev:
                    continue
                try:
                    if entry.stat().st_mtime < cutoff:
                        shutil.rmtree(entry, ignore_errors=True)
                except OSError:
                    pass

    def rollback_publish(self, before):
        marker = self.state / "blocked.json"
        require(not marker.exists(), "存在 blocked.json，请先人工检查，禁止自动回滚")
        require(self.has_server is False or self.db is not None, "无法连接数据库，禁止回滚")
        current = self.current_target()
        version = str(self.c.get("version") or "").strip()
        if version:
            require(
                re.fullmatch(r"[A-Za-z0-9._-]+", version) is not None,
                "无效 VERSION",
            )
            target = self.root / "releases" / version
            require(
                target.is_dir() and (target / "manifest.json").is_file(),
                "指定 release 不存在：" + version,
            )
        else:
            candidates = sorted(
                (
                    p
                    for p in (self.root / "releases").iterdir()
                    if p.is_dir()
                    and p.resolve() != current.resolve()
                    and (p / "manifest.json").is_file()
                    and (p / "success").exists()
                ),
                key=lambda p: p.name,
                reverse=True,
            ) if (self.root / "releases").is_dir() else []
            require(candidates, "没有可回滚的成功 release")
            target = candidates[0]
        meta = json.loads((target / "manifest.json").read_text())
        require(
            meta.get("applied") == before["applied"],
            "禁止跨数据库版本回滚：目标 release 的迁移状态与当前数据库不一致",
        )
        for name, sha in (meta.get("binaries") or {}).items():
            path = target / "bin" / name
            require(
                path.is_file() and digest(path) == sha,
                "目标 release 程序校验失败：" + name,
            )
        units = list(self.managed_units)
        require(units, "没有可管理服务")
        switched = False
        try:
            self.phase("rollback")
            self.switch_current(target)
            switched = True
            self.sysd.run("daemon-reload", timeout=60, check=False)
            for unit in units:
                self.service_restart_or_start(unit)
            self.verify_release(target, meta, units)
        except Exception:
            traceback.print_exc()
            self.phase("recovering")
            if switched and current is not None:
                self.switch_current(current)
                self.sysd.run("daemon-reload", timeout=60, check=False)
                for unit in units:
                    try:
                        self.service_restart_or_start(unit)
                    except Exception:  # noqa: BLE001
                        traceback.print_exc()
            self.record_history("rollback", "failed-safe", before=before)
            raise
        self.phase("success")
        self.record_history("rollback", "success", before=before, meta=meta)
        print("已回滚到", target.name)

    def publish(self):
        action = self.c.get("action") or "deploy"
        self.phase("preflight")
        before = self.check(action)
        if "before" in self.c:
            require(
                critical_state(before) == critical_state(self.c["before"]),
                "构建期间线上状态已改变，请重新执行部署",
            )
        if action == "backup":
            self.snapshot(before, manual=True)
            self.phase("success")
            self.record_history("backup", "success", before=before)
            return
        if action == "deploy":
            self.deploy_publish(before)
            return
        if action == "rollback":
            self.rollback_publish(before)
            return
        raise RuntimeError("未知远端动作：" + action)

    def history_text(self):
        print("== 发布记录 ==")
        log = self.state / "history.jsonl"
        rows = []
        if log.is_file():
            for line in log.read_text().splitlines():
                try:
                    rows.append(json.loads(line))
                except ValueError:
                    continue
        if not rows:
            print("暂无记录")
        for entry in rows:
            print(
                "%s %s %s %s commit=%s component=%s%s"
                % (
                    entry.get("time", ""),
                    entry.get("action", ""),
                    entry.get("id", ""),
                    entry.get("status", ""),
                    str(entry.get("commit", ""))[:10],
                    entry.get("component", ""),
                    (" backup=" + entry.get("backup", "")) if entry.get("backup") else "",
                )
            )
        print("== Releases ==")
        releases = self.root / "releases"
        if releases.is_dir():
            for entry in sorted(releases.iterdir(), key=lambda p: p.name, reverse=True):
                if not entry.is_dir() or not (entry / "manifest.json").is_file():
                    continue
                try:
                    meta = json.loads((entry / "manifest.json").read_text())
                except ValueError:
                    continue
                mark = "*" if self.current_target() == entry.resolve() else " "
                ok = "success" if (entry / "success").exists() else "incomplete"
                print(
                    "%s %s %s %s %s"
                    % (
                        mark,
                        entry.name,
                        ok,
                        str(meta.get("commit", ""))[:10],
                        meta.get("component", ""),
                    )
                )
            if self.current.is_symlink():
                print("current ->", os.readlink(self.current))
        print("== Backups ==")
        backups = self.root / "backups"
        if backups.is_dir():
            rows = []
            for entry in backups.iterdir():
                if entry.is_dir() and (entry / "manifest.json").is_file():
                    rows.append(entry)
            if not rows:
                print("暂无备份")
            for entry in sorted(rows, key=lambda p: p.name, reverse=True):
                size = sum(p.stat().st_size for p in entry.rglob("*") if p.is_file())
                print(
                    "%s %s %.1f MB"
                    % (
                        entry.name,
                        "success" if (entry / "success").exists() else "incomplete",
                        size / 1048576,
                    )
                )


def execute():
    os.umask(0o077)
    stage = Path.cwd()
    with open("deploy.log", "a", buffering=1) as log:
        os.dup2(log.fileno(), 1)
        os.dup2(log.fileno(), 2)
        result = 1
        try:
            worker = Deploy(json.loads(Path("request.json").read_text()))
            require(Path.cwd().resolve() == worker.stage.resolve(), "发布暂存目录不符")
            worker.state.mkdir(parents=True, exist_ok=True)
            worker.state.chmod(0o700)
            with (worker.state / "lock").open("a") as lock:
                try:
                    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except OSError:
                    raise RuntimeError("已有另一个部署正在进行")
                worker.publish()
            result = 0
        except Exception:  # noqa: BLE001 - report any worker failure to SSH client
            traceback.print_exc()
        finally:
            save(stage / "result", result)
        sys.exit(result)


def main():
    action = sys.argv[1] if len(sys.argv) > 1 else ""
    if action == "execute":
        execute()
        return
    if len(sys.argv) < 3:
        raise SystemExit("missing request payload")
    worker = Deploy(json.loads(base64.b64decode(sys.argv[2])))
    if action == "history":
        worker.history_text()
    else:
        state = worker.check(action)
        print(json.dumps(state, ensure_ascii=False))


if __name__ == "__main__":
    main()
