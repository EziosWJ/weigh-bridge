"""Unit tests for the local/remote deployment scripts (stdlib only)."""

import io
import os
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest import mock

import client
import remote


class ClientConfigTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.deploy_dir = Path(self.tmp.name) / ".deploy"
        patcher = mock.patch.object(client, "CONFIG_DIR", self.deploy_dir)
        patcher.start()
        self.addCleanup(patcher.stop)

    def test_example_config_is_valid(self):
        example = client.REPO / "deploy" / "site.env.example"
        raw = client.read_fields(example)
        for key in client.FIELDS:
            self.assertTrue(
                client.valid(key, raw.get(key, client.DEFAULTS.get(key, ""))),
                key,
            )

    def test_write_and_load_keeps_password_and_mode(self):
        site = "fcc-test"
        data = {key: client.DEFAULTS.get(key, "") for key in client.FIELDS}
        data.update(
            {
                "HOST": "10.126.126.2",
                "USER": "fcc",
                "PORT": "22",
                "DIR": "/opt/fcc",
                "PASSWORD": "p@ss#word with spaces",
                "COMPONENT": "server",
            }
        )
        path = client.write_site(site, data)
        self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        self.assertEqual(self.deploy_dir.stat().st_mode & 0o777, 0o700)
        loaded = client.load_site(site)
        self.assertEqual(loaded["PASSWORD"], "p@ss#word with spaces")
        self.assertEqual(loaded["COMPONENT"], "server")
        self.assertEqual(loaded["KEEP_RELEASES"], "7")

    def test_invalid_site_config_reports_missing_fields(self):
        path = self.deploy_dir / "bad.env"
        self.deploy_dir.mkdir(parents=True, exist_ok=True)
        path.write_text("DEPLOY_HOST=10.0.0.1\n")
        with self.assertRaises(ValueError) as ctx:
            client.load_site("bad")
        self.assertIn("DEPLOY_USER", str(ctx.exception))

    def test_noninteractive_init_uses_environment_and_defaults(self):
        env = {
            "DEPLOY_HOST": "127.0.0.1",
            "DEPLOY_USER": "fcc",
            "DEPLOY_PASSWORD": "secret",
            "DEPLOY_DIR": "/opt/fcc",
        }
        with mock.patch.dict(os.environ, env, clear=False), mock.patch(
            "sys.stdin.isatty", return_value=False
        ):
            data = client.init_site("site-a")
        self.assertEqual(data["PASSWORD"], "secret")
        self.assertEqual(data["PORT"], "22")
        self.assertEqual(data["COMPONENT"], "all")
        self.assertEqual(client.list_sites(), ["site-a"])

    def test_noninteractive_init_requires_host(self):
        with mock.patch.dict(os.environ, {}, clear=True), mock.patch(
            "sys.stdin.isatty", return_value=False
        ):
            with self.assertRaises(ValueError):
                client.init_site("empty")

    def make_existing_site(self, site="fcc-03"):
        data = {key: client.DEFAULTS.get(key, "") for key in client.FIELDS}
        data.update({"HOST": "10.0.0.3", "USER": "fcc", "DIR": "/opt/fcc", "PASSWORD": "old-pass"})
        client.write_site(site, data)

    def test_init_without_site_does_not_reuse_single_existing_config_noninteractive(self):
        self.make_existing_site()
        with mock.patch.dict(os.environ, {}, clear=True), mock.patch(
            "sys.stdin.isatty", return_value=False
        ):
            with self.assertRaises(ValueError) as ctx:
                client.main("init")
        self.assertIn("SITE=<厂端>", str(ctx.exception))
        self.assertIn("fcc-03", str(ctx.exception))

    def test_init_explicit_site_distinguishes_new_and_existing(self):
        self.make_existing_site()
        with mock.patch.dict(os.environ, {"SITE": "fcc-03"}, clear=True), mock.patch(
            "sys.stdin.isatty", return_value=False
        ), mock.patch("builtins.input", side_effect=AssertionError("must not prompt")):
            out = io.StringIO()
            with redirect_stdout(out):
                self.assertEqual(client.resolve_init_site(), "fcc-03")
        self.assertIn("将修改已有厂端配置", out.getvalue())
        with mock.patch.dict(os.environ, {"SITE": "fcc-04"}, clear=True), mock.patch(
            "sys.stdin.isatty", return_value=False
        ), mock.patch("builtins.input", side_effect=AssertionError("must not prompt")):
            out = io.StringIO()
            with redirect_stdout(out):
                self.assertEqual(client.resolve_init_site(), "fcc-04")
        self.assertIn("将新增厂端配置", out.getvalue())

    def test_init_without_site_interactive_prompts_and_confirms_existing(self):
        self.make_existing_site()
        with mock.patch.dict(os.environ, {}, clear=True), mock.patch(
            "sys.stdin.isatty", return_value=True
        ), mock.patch("builtins.input", side_effect=["fcc-03", "n", "fcc-04"]) as prompt:
            out = io.StringIO()
            with redirect_stdout(out):
                self.assertEqual(client.resolve_init_site(), "fcc-04")
        self.assertEqual(prompt.call_count, 3)
        self.assertIn("fcc-03", out.getvalue())
        self.assertIn("已存在", out.getvalue())
        self.assertIn("已取消修改", out.getvalue())
        self.assertIn("将新增厂端配置", out.getvalue())

    def test_init_without_site_interactive_confirmed_existing_is_modified(self):
        self.make_existing_site()
        with mock.patch.dict(os.environ, {}, clear=True), mock.patch(
            "sys.stdin.isatty", return_value=True
        ), mock.patch("builtins.input", side_effect=["fcc-03", "y"]) as prompt:
            out = io.StringIO()
            with redirect_stdout(out):
                self.assertEqual(client.resolve_init_site(), "fcc-03")
        self.assertEqual(prompt.call_count, 2)
        self.assertIn("继续将修改现有配置", out.getvalue())

    def test_deploy_help_lists_workflow_commands(self):
        out = io.StringIO()
        with redirect_stdout(out):
            client.main("help")
        text = out.getvalue()
        for expected in (
            "task deploy:init",
            "task deploy:help",
            "task deploy:check SITE=<厂端>",
            "task deploy SITE=<厂端> COMPONENT=server",
            "task deploy SITE=<厂端> COMPONENT=agent",
            "task deploy SITE=<厂端> COMPONENT=all",
            "task deploy:backup SITE=<厂端>",
            "task deploy:rollback SITE=<厂端>",
            "多厂端",
        ):
            self.assertIn(expected, text)

    def test_ssh_password_not_in_argv_or_askpass_file(self):
        with tempfile.TemporaryDirectory() as socket_dir:
            cfg = {
                "HOST": "10.0.0.5",
                "PORT": "2222",
                "USER": "fcc",
                "PASSWORD": "top-secret-value",
                "KEY": "",
                "STRICT_HOST_KEY": "accept-new",
            }
            ssh = client.SSH(cfg, socket_dir)
            argv = ssh.argv("true")
            joined = " ".join(argv)
            self.assertNotIn("top-secret-value", joined)
            self.assertIn("SSH_ASKPASS", ssh.env)
            self.assertEqual(ssh.env["SSH_ASKPASS_REQUIRE"], "force")
            self.assertEqual(ssh.env["WB_DEPLOY_SSH_PASSWORD"], "top-secret-value")
            askpass = Path(ssh.env["SSH_ASKPASS"]).read_text()
            self.assertNotIn("top-secret-value", askpass)
            self.assertIn("WB_DEPLOY_SSH_PASSWORD", askpass)

    def test_ssh_key_mode_uses_batch_and_key_argument(self):
        with tempfile.NamedTemporaryFile() as key:
            cfg = {
                "HOST": "10.0.0.5",
                "PORT": "22",
                "USER": "fcc",
                "PASSWORD": "",
                "KEY": key.name,
                "STRICT_HOST_KEY": "yes",
            }
            ssh = client.SSH(cfg, tempfile.mkdtemp())
            argv = ssh.argv("true")
            self.assertIn("-i", argv)
            self.assertIn("BatchMode=yes", argv)
            self.assertIn("StrictHostKeyChecking=yes", argv)


class FakeSystemd:
    scope = "user"

    def show(self, unit, prop):
        if unit == remote.BUSINESS:
            values = {
                "LoadState": "loaded",
                "ActiveState": "active",
                "SubState": "running",
                "MainPID": "123",
                "ExecStart": "{ path=/opt/fcc/current/bin/weighbridge-server ; argv[]=/opt/fcc/current/bin/weighbridge-server }",
                "Environment": "APP_ENV=prod",
            }
            return values.get(prop, "")
        if prop == "LoadState":
            return "not-found"
        return ""

    def run(self, *args, **kwargs):
        return ""


class FakeDatabase:
    backend = "local"
    name = "weighbridge"
    container = ""

    def __init__(self, cfg, options):
        self.cfg = cfg
        self.applied_versions = {"schema": [1], "seed": [1]}

    def applied(self):
        return {kind: list(value) for kind, value in self.applied_versions.items()}

    def size(self):
        return 1024

    def sql(self, query, db=None):
        if "count(*) FILTER" in query:
            return "0|0"
        if "wb_scale_session" in query:
            return "0"
        if "pg_database_size" in query:
            return "1024"
        if "pg_stat_activity" in query:
            return "0"
        return ""

    def dump(self, target):
        Path(target).write_bytes(b"fake dump")

    def restore_list(self, source):
        return "fake list"


class RemoteSiteTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name) / "fcc"
        current = self.root / "releases" / "base"
        for folder in ("bin", "migrations/schema", "migrations/seed"):
            (current / folder).mkdir(parents=True, exist_ok=True)
        (self.root / "configs").mkdir(parents=True, exist_ok=True)
        (current / "configs").symlink_to(self.root / "configs")
        (current / "bin" / "weighbridge-server").write_text("old server")
        (current / "bin" / "weighbridge-migrate").write_text("old migrate")
        (current / "bin" / "weighbridge-agent-printer").write_text("old agent")
        (current / "migrations" / "schema" / "00001_a.sql").write_text("select 1;")
        (current / "migrations" / "seed" / "00001_s.sql").write_text("insert 1;")
        (current / "manifest.json").write_text("{}")
        (current / "success").touch()
        (self.root / "configs" / "config.yaml").write_text(
            "http:\n  address: 0.0.0.0:18900\n"
            "database:\n  url: postgres://127.0.0.1:5432/weighbridge?sslmode=disable\n"
            "  username: wb\n  password: secret\n"
        )
        (self.root / "agent").mkdir(parents=True)
        (self.root / "agent" / "agent.env").write_text("PRINT_QUEUE=q\n")
        (self.root / "agent" / "state").mkdir()
        (self.root / "agent" / "state" / "ledger.json").write_text("{}")
        (self.root / "current").symlink_to(current)
        self.stage = self.root / ".deployment" / "staging" / "rev2"
        self.stage.mkdir(parents=True)
        (self.stage / "bin").mkdir()
        (self.stage / "bin" / "weighbridge-server").write_text("new server")
        (self.stage / "migrations" / "schema").mkdir(parents=True)
        (self.stage / "migrations" / "seed").mkdir(parents=True)
        (self.stage / "migrations" / "schema" / "00001_a.sql").write_text("select 1;")
        (self.stage / "migrations" / "seed" / "00001_s.sql").write_text("insert 1;")
        self.cfg = {
            "DIR": str(self.root),
            "component": "server",
            "SYSTEMD": "user",
            "id": "rev2",
            "commit": "abc123",
            "dirty": False,
            "sql": remote.sql_files(self.stage),
            "files": {},
        }
        systemd_patch = mock.patch.object(
            remote, "detect_systemd", return_value=FakeSystemd()
        )
        systemd_patch.start()
        self.addCleanup(systemd_patch.stop)
        database_patch = mock.patch.object(remote, "Database", FakeDatabase)
        database_patch.start()
        self.addCleanup(database_patch.stop)

    def make_worker(self):
        return remote.Deploy(self.cfg)

    def test_check_and_build_candidate_release_layout(self):
        worker = self.make_worker()
        state = worker.check("check")
        self.assertTrue(state["has_server"])
        self.assertEqual(state["app_env"], "prod")
        self.assertEqual(state["base_url"], "http://127.0.0.1:18900")
        self.assertEqual(state["managed_units"], [remote.BUSINESS])
        self.assertEqual(state["pending"], {"schema": [], "seed": []})
        self.assertEqual(state["db"]["backend"], "local")
        self.assertTrue(state["disk_ok"])

        release, meta = worker.build_candidate(state)
        self.assertEqual((release / "bin" / "weighbridge-server").read_text(), "new server")
        self.assertEqual((release / "bin" / "weighbridge-server").stat().st_mode & 0o777, 0o755)
        self.assertEqual((release / "bin" / "weighbridge-migrate").read_text(), "old migrate")
        self.assertTrue((release / "configs").is_symlink())
        self.assertEqual(
            (release / "configs").resolve(), (self.root / "configs").resolve()
        )
        self.assertEqual(meta["applied"], {"schema": [1], "seed": [1]})
        self.assertEqual(meta["commit"], "abc123")

        worker.switch_current(release)
        self.assertEqual((self.root / "current").resolve(), release.resolve())

    def test_deploy_switches_release_backs_up_and_records_history(self):
        worker = self.make_worker()
        state = worker.check("check")
        with mock.patch.object(worker, "verify_release", return_value=None):
            worker.deploy_publish(state)
        self.assertEqual((self.root / "current").resolve().name, "rev2")
        self.assertEqual(
            (self.root / "current" / "bin" / "weighbridge-server").read_text(),
            "new server",
        )
        backup = self.root / "backups" / "rev2"
        self.assertTrue((backup / "database.dump").is_file())
        self.assertTrue((backup / "success").is_file())
        self.assertTrue((self.root / "releases" / "rev2" / "success").exists())
        self.assertFalse((self.root / ".deployment" / "blocked.json").exists())
        history = (self.root / ".deployment" / "history.jsonl").read_text()
        self.assertIn('"status": "success"', history)
        self.assertTrue(remote.wecom_key_present(self.root / "configs" / "config.yaml"))

    def test_snapshot_includes_database_configs_and_agent_ledger(self):
        worker = self.make_worker()
        state = worker.check("check")
        worker.backup = self.root / "backups" / "rev2"
        worker.snapshot(state)
        self.assertTrue((worker.backup / "database.dump").is_file())
        self.assertTrue((worker.backup / "configs" / "config.yaml").is_file())
        self.assertTrue((worker.backup / "agent" / "agent.env").is_file())
        self.assertTrue((worker.backup / "agent" / "state" / "ledger.json").is_file())
        self.assertTrue((worker.backup / "bin" / "weighbridge-server").is_file())
        self.assertTrue((worker.backup / "manifest.json").is_file())
        self.assertTrue((worker.backup / "success").is_file())

    def test_noop_deploy_skips_backup_and_switch(self):
        (self.stage / "bin" / "weighbridge-server").unlink()
        self.cfg["sql"] = remote.sql_files(self.stage)
        config = self.root / "configs" / "config.yaml"
        config.write_text(config.read_text() + 'wecom:\n  secret_key: "dGVzdC10ZXN0LXRlc3QtdGVzdC10ZXN0LXRlc3QtdA=="\n')
        worker = self.make_worker()
        state = worker.check("check")
        worker.deploy_publish(state)
        self.assertFalse((self.root / "backups" / "rev2").exists())
        self.assertEqual((self.root / "current").resolve().name, "base")
        self.assertFalse((self.root / ".deployment" / "blocked.json").exists())

    def test_deploy_proceeds_when_wecom_secret_key_is_missing(self):
        (self.stage / "bin" / "weighbridge-server").unlink()
        self.cfg["sql"] = remote.sql_files(self.stage)
        worker = self.make_worker()
        state = worker.check("check")
        with mock.patch.object(worker, "verify_release", return_value=None):
            worker.deploy_publish(state)
        config = self.root / "configs" / "config.yaml"
        self.assertTrue(remote.wecom_key_present(config))
        self.assertTrue((self.root / "backups" / "rev2").is_dir())


class RemoteLogicTests(unittest.TestCase):
    def test_ensure_wecom_key_backfills_yaml_and_preserves_existing(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "config.prod.yaml"
            path.write_text("# comment\ndatabase:\n  url: postgres://local/wb\n", encoding="utf-8")
            path.chmod(0o600)
            self.assertTrue(remote.ensure_wecom_key(path))
            text = path.read_text()
            self.assertIn("wecom:\n  secret_key: \"", text)
            self.assertIn("# comment", text)
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            data = remote.parse_simple_yaml(text)
            first = data["wecom"]["secret_key"]
            self.assertEqual(len(__import__("base64").b64decode(first)), 32)
            self.assertFalse(remote.ensure_wecom_key(path))
            self.assertEqual(path.read_text(), text)

    def test_ensure_wecom_key_handles_json_and_empty_existing_section(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "config.prod.yaml"
            path.write_text('{"http": {"address": ":80"}, "wecom": {"secret_key": ""}}', encoding="utf-8")
            self.assertTrue(remote.ensure_wecom_key(path))
            data = __import__("json").loads(path.read_text())
            self.assertEqual(len(__import__("base64").b64decode(data["wecom"]["secret_key"])), 32)
            self.assertEqual(data["http"]["address"], ":80")

    def test_yaml_parser_handles_nested_scalars(self):
        parsed = remote.parse_simple_yaml(
            "http:\n  address: '0.0.0.0:18900'\n"
            "database:\n  url: postgres://127.0.0.1:5432/wb?sslmode=disable\n"
            "  username: wb\n  password: \"p#w\"\n"
        )
        self.assertEqual(parsed["http"]["address"], "0.0.0.0:18900")
        self.assertEqual(parsed["database"]["username"], "wb")
        self.assertEqual(parsed["database"]["password"], "p#w")

    def test_versions_returns_pending_and_rejects_rewritten_history(self):
        files = {
            "migrations/schema/00001_a.sql": "a",
            "migrations/schema/00002_b.sql": "b",
            "migrations/schema/00003_c.sql": "c",
            "migrations/seed/00001_s.sql": "s",
        }
        pending = remote.versions(files, {"schema": [1, 2], "seed": [1]})
        self.assertEqual(pending, {"schema": [3], "seed": []})
        with self.assertRaises(RuntimeError):
            remote.versions(files, {"schema": [1, 4], "seed": [1]})

    def test_proc_exe_digest_falls_back_to_sudo_when_proc_is_restricted(self):
        with mock.patch.object(remote, "digest", side_effect=PermissionError("denied")), mock.patch.object(
            remote, "attempt", return_value=(0, "abc123  /proc/12/exe", "")
        ) as run:
            self.assertEqual(remote.proc_exe_digest("12"), "abc123")
        run.assert_called_once_with("sudo", "-n", "sha256sum", "/proc/12/exe", timeout=30)

    def test_proc_exe_digest_reraises_when_sudo_unavailable(self):
        with mock.patch.object(remote, "digest", side_effect=PermissionError("denied")), mock.patch.object(
            remote, "attempt", return_value=(1, "", "sudo: a password is required")
        ):
            with self.assertRaises(PermissionError):
                remote.proc_exe_digest("12")

    def test_unit_binary_parses_current_symlink_paths(self):
        self.assertEqual(
            remote.unit_binary(
                {
                    "unit": "weighbridge-business.service",
                    "exec": "{ path=/opt/fcc/current/bin/weighbridge-server ; argv[]=/opt/fcc/current/bin/weighbridge-server }",
                }
            ),
            "weighbridge-server",
        )
        self.assertEqual(
            remote.unit_binary(
                {
                    "unit": "weighbridge-agent-printer.service",
                    "exec": "{ path=/usr/bin/flock ; argv[]=/usr/bin/flock -n /opt/fcc/agent/agent.lock /opt/fcc/current/bin/weighbridge-agent-printer }",
                }
            ),
            "weighbridge-agent-printer",
        )

    def test_parse_environment_and_critical_state(self):
        env = remote.parse_environment('APP_ENV=prod OTHER="a b"')
        self.assertEqual(env["APP_ENV"], "prod")
        state = {
            "current": "r1",
            "binaries": {"weighbridge-server": "abc"},
            "applied": {"schema": [1]},
            "pending": {"schema": [], "seed": []},
            "sql_history": "h",
            "managed_units": ["weighbridge-business.service"],
            "services": {
                "weighbridge-business.service": {
                    "exists": True,
                    "active": "active",
                    "pid": "123",
                    "exec": "ignored",
                }
            },
            "disk_free": 1,
        }
        critical = remote.critical_state(state)
        self.assertNotIn("disk_free", critical)
        self.assertEqual(critical["services"]["weighbridge-business.service"]["pid"], "123")
        state["services"]["weighbridge-business.service"]["active"] = "inactive"
        self.assertNotEqual(critical, remote.critical_state(state))

    def test_sql_files_digest_relative_paths(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "migrations" / "schema").mkdir(parents=True)
            (root / "migrations" / "seed").mkdir(parents=True)
            (root / "migrations" / "schema" / "00001_a.sql").write_text("select 1;")
            (root / "migrations" / "seed" / "00001_s.sql").write_text("insert 1;")
            files = remote.sql_files(root)
            self.assertEqual(
                sorted(files),
                ["migrations/schema/00001_a.sql", "migrations/seed/00001_s.sql"],
            )


if __name__ == "__main__":
    unittest.main()
