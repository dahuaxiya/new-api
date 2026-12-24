"""隔离 Linux VM：真实 Docker Compose、Nginx 和长连接；使用合成请求，不接触客户数据。"""

import concurrent.futures
import contextlib
import http.client
import json
import os
from pathlib import Path
import secrets
import shutil
import signal
import socket
import sqlite3
import ssl
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest import mock

import retail_blue_green as release
import retail_cutover
import test_retail_cutover as fixture


IMAGE = os.getenv("RETAIL_HANDOFF_TEST_IMAGE")
BINARY = os.getenv("RETAIL_HANDOFF_TEST_BINARY")
LEGACY_BINARY = os.getenv("RETAIL_HANDOFF_TEST_LEGACY_BINARY")
HERE = Path(__file__).resolve().parent


def legacy_database(path):
    """模拟旧版的统计、任务和审计表，真实进程用例由旧版程序自己建库。"""
    with contextlib.closing(sqlite3.connect(path)) as db:
        db.executescript("""
            PRAGMA journal_mode=WAL;
            CREATE TABLE options(key TEXT PRIMARY KEY, value TEXT);
            CREATE TABLE quota_data(id INTEGER PRIMARY KEY, user_id INTEGER, model_name TEXT,
                                    created_at INTEGER, token_used INTEGER, count INTEGER, quota INTEGER);
            CREATE TABLE system_tasks(id INTEGER PRIMARY KEY, type TEXT);
            CREATE TABLE audit_logs(event_id TEXT UNIQUE, created_at INTEGER);
            INSERT INTO quota_data VALUES (1, 2, 'test', 3, 4, 5, 6);
        """)


class SchemaTest(unittest.TestCase):
    """使用独立 WAL 文件验证成功、重复发布和失败回滚。"""

    def setUp(self):
        """每个用例持有旧版长连接，覆盖迁移期间的共库访问。"""
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name).resolve() / "new-api.db"
        legacy_database(self.path)
        self.old = sqlite3.connect(self.path, isolation_level=None)
        self.addCleanup(self.old.close)

    def test_migrate_twice_retains_new_counts_and_old_writes(self):
        """回退代码不回退列：新写入的缓存值和旧客户端的增量均保留。"""
        release.prepare_retail_schema(self.path)
        self.assertEqual(self.old.execute("SELECT cache_read_tokens,cache_creation_tokens FROM quota_data").fetchone(), (0, 0))
        self.old.execute("UPDATE quota_data SET cache_read_tokens=7, cache_creation_tokens=3")
        self.old.execute("UPDATE quota_data SET token_used=token_used+1")
        release.prepare_retail_schema(self.path)
        release.prepare_retail_schema(self.path, verify_only=True)
        self.assertEqual(self.old.execute("SELECT token_used,cache_read_tokens,cache_creation_tokens FROM quota_data").fetchone(), (5, 7, 3))

    def test_conflicting_index_rolls_back_all_changes(self):
        """同名错误索引不能掩盖结构漂移，也不能留下部分已提交的列。"""
        self.old.execute("CREATE INDEX idx_audit_time_event ON audit_logs(event_id,created_at)")
        before = self.old.execute("SELECT sql FROM sqlite_master").fetchall()
        with self.assertRaisesRegex(RuntimeError, "incompatible retail index"):
            release.prepare_retail_schema(self.path)
        self.assertEqual(self.old.execute("SELECT sql FROM sqlite_master").fetchall(), before)

    def test_option_added_during_warmup_blocks_switch(self):
        """候选预热期间出现旧配置时必须停止，不代替主节点删除它。"""
        release.prepare_retail_schema(self.path)
        self.old.execute("INSERT INTO options VALUES ('SensitiveWords','test')")
        for verify in (True, False):
            with self.assertRaisesRegex(RuntimeError, "legacy sensitive"):
                release.prepare_retail_schema(self.path, verify_only=verify)
        self.assertEqual(self.old.execute("SELECT value FROM options").fetchone(), ("test",))


class SlotBackend(fixture.Backend):
    """复用 SSE 和真实 WebSocket 帧；在回环就绪探针中报告模拟定时任务归属。"""

    def end_headers(self):
        """只在双实例容器上模拟运行时槽位，原版不具备这一能力。"""
        slot = os.getenv("RETAIL_SLOT")
        if slot and self.path == "/health/ready":
            owner = Path("/run/new-api/retail-task-owner").read_text()
            self.send_header("X-Retail-Slot", slot)
            self.send_header("X-Retail-Tasks", "owner" if owner == f"{slot} {self.server.fixture.version}\n" else "waiting")
        super().end_headers()


@unittest.skipUnless(IMAGE and fixture.NGINX and sys.platform == "linux" and os.geteuid() == 0, "requires isolated VM")
class BlueGreenTest(unittest.TestCase):
    """每次分配独立的项目名、临时回环端口和数据挂载。"""

    request = fixture.HandoffTest.request
    upgrade = fixture.HandoffTest.upgrade
    stop_nginx = fixture.HandoffTest.stop_nginx

    def setUp(self):
        """按原版蓝槽的启动方式准备现场，使用同一成对的发布锁、回执和配置指针。"""
        directory = tempfile.TemporaryDirectory(prefix="luobo-bg-", dir="/run")
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.root.chmod(0o755)
        stack = contextlib.ExitStack()
        self.addCleanup(stack.close)
        with contextlib.ExitStack() as sockets:
            ports = []
            for _ in range(4):
                listener = sockets.enter_context(socket.socket())
                listener.bind(("127.0.0.1", 0))
                ports.append(listener.getsockname()[1])
        self.public, second, blue, green = ports
        name = self.root.name
        stack.enter_context(mock.patch.object(release, "SERVICE", name))
        paths = [str(self.root / f"lock-{index}") for index in range(4)]
        stack.enter_context(mock.patch.object(retail_cutover, "PUBLISH_LOCKS", paths))
        self.locks = [stack.enter_context(open(path, "a")) for path in paths]
        gate = self.gate = release.BlueGreen()
        gate.ports = {"blue": blue, "green": green}
        gate.listeners = (self.public, second)
        gate.app = self.root
        gate.web = self.root / "web"
        gate.web.mkdir()
        self.revision = "a" * 40
        for version in ("old", "new", "next", "third"):
            target = gate.web / version
            target.mkdir()
            (target / "index.html").write_text(version)
            (target / "release.json").write_text(json.dumps(
                dict(branch="release", revision=self.revision, backend_revision=self.revision)))
        (gate.web / "current").symlink_to(gate.web / "old")
        gate.admission = self.root / "admission.conf"
        gate.admission.write_text(retail_cutover.DIRECT)
        gate.route_file = self.root / "backend.conf"
        gate.route_file.write_text(gate._route_text("blue"))
        gate.owner = self.root / "private/retail-task-owner"
        gate.owner.parent.mkdir()
        gate.owner.write_text("blue old\n")
        gate.pending = self.root / "pending.json"
        gate.pidfile = self.root / "nginx.pid"
        gate.nginx = (fixture.NGINX, "-p", str(self.root), "-c", str(self.root / "nginx.conf"))
        data = self.root / "data"
        data.mkdir()
        if self._testMethodName != "test_real_retail_process_handoff":
            legacy_database(data / "new-api.db")
        for source in ("test_retail_blue_green.py", "test_retail_cutover.py", "retail_blue_green.py", "retail_cutover.py"):
            shutil.copyfile(HERE / source, self.root / source)
        config = {"name": name, "services": {name: {
            "image": IMAGE, "container_name": name, "init": True,
            "command": ["python3", "-B", "/fixture/test_retail_blue_green.py", "serve"],
            "ports": [f"127.0.0.1:{blue}:3000"],
            "volumes": [f"{self.root}:/fixture:ro", f"{data}:/data", f"{gate.owner.parent}:/run/new-api:ro"],
            "environment": {"VERSION": "old", "SITE_MODE": "retail", "SESSION_SECRET": "synthetic",
                            "CRYPTO_SECRET": "synthetic", "BATCH_UPDATE_ENABLED": "false", "MEMORY_CACHE_ENABLED": "false",
                            "SQLITE_PATH": "/data/new-api.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"}
        }}}
        if self._testMethodName == "test_real_retail_process_handoff":
            # 首次切换可传入旧版，后续两次用候选构建反向切槽。只给临时空库，不提供供货和支付配置。
            service = config["services"][name]
            service["volumes"].append(f"{BINARY}:/new-api:ro")
            service.update(command=["/new-api"], working_dir="/data")
            if LEGACY_BINARY:
                # 保持两槽挂载完全相同，用 exec 交出进程，确保 Docker 停机信号直接传给真实应用。
                service["volumes"].append(f"{LEGACY_BINARY}:/legacy:ro")
                service["command"] = ["python3", "-B", "-c", "import os; "
                                      "exe = '/new-api' if os.getenv('RETAIL_SLOT') else '/legacy'; "
                                      "os.execv(exe, [exe])"]
            service["environment"].update(SESSION_SECRET=secrets.token_hex(32), CRYPTO_SECRET=secrets.token_hex(32),
                                          GIN_MODE="release", GOMAXPROCS="2")
        (self.root / "compose.yaml").write_text(json.dumps(config))
        (self.root / "compose.override.yaml").write_text("services: {}\n")
        self.image_id = gate.run("docker", "image", "inspect", "-f", "{{.Id}}", IMAGE).strip()
        for project in (name, name + "-green", name + "-blue"):
            self.addCleanup(subprocess.run, ["docker", "compose", "--project-directory", str(self.root), "-p",
                                             project, "down", "--timeout", "2"], check=True, capture_output=True)
        gate.run("docker", "compose", "--project-directory", str(self.root), "up", "-d", "--pull", "never", timeout=25)
        retail_cutover.wait_for(lambda: gate.ready("old", blue), 8, "original not ready")
        tls, certificates = "", ""
        self.hosts = {}
        if self._testMethodName == "test_tls_ingress_requires_both_certificates":
            # 私钥放在独立临时目录，不能通过 fixture 挂载暴露给两个业务实例。
            keys = Path(stack.enter_context(tempfile.TemporaryDirectory()))
            self.certificate = keys / "test.crt"
            key = keys / "test.key"
            gate.run("openssl", "req", "-newkey", "rsa:2048", "-x509", "-nodes", "-days", "1",
                     "-subj", "/CN=retail.test", "-addext", "subjectAltName=DNS:retail.test,IP:127.0.0.1",
                     "-out", str(self.certificate), "-keyout", str(key))
            tls = " ssl"
            certificates = f"ssl_certificate {self.certificate}; ssl_certificate_key {key};"
            self.hosts = {self.public: "retail.test", second: "127.0.0.1"}
        (self.root / "nginx.conf").write_text(f"""pid {gate.pidfile};
error_log {self.root}/error.log warn;
events {{ worker_connections 128; }}
http {{
    access_log off;
    client_body_temp_path {self.root}/body;
    proxy_temp_path {self.root}/proxy;
    fastcgi_temp_path {self.root}/fastcgi;
    uwsgi_temp_path {self.root}/uwsgi;
    scgi_temp_path {self.root}/scgi;
    server {{
        listen 127.0.0.1:{self.public}{tls};
        listen 127.0.0.1:{second}{tls};
        {certificates}
        location / {{
            include {gate.route_file};
            proxy_http_version 1.1;
            proxy_buffering off;
            proxy_set_header Upgrade $http_upgrade;
            proxy_set_header Connection $http_connection;
        }}
    }}
}}
""")
        gate.run(*gate.nginx)
        self.addCleanup(self.stop_nginx)

    def verify(self, phase, name):
        """逐个通过两个真实 Nginx 监听器读取版本，独立于直连应用的探针。"""
        if phase not in ("ingress", "published", "retire"):
            return
        if self.hosts:
            return self.gate.read_ingresses(self.hosts, self.certificate)
        observed = {}
        for port in self.gate.listeners:
            with contextlib.closing(http.client.HTTPConnection("127.0.0.1", port, timeout=3)) as connection:
                connection.request("GET", "/api/status")
                response = connection.getresponse()
                self.assertEqual(response.status, 200)
                observed[port] = json.loads(response.read())["data"]["version"]
        return observed

    def promote(self, current="old", candidate="new"):
        """只替换镜像和现场验证回调，真实执行两个独立 Compose 项目的切换。"""
        return self.gate.promote(self.locks, current, candidate, IMAGE, self.image_id, self.verify,
                                 revision=self.revision)

    def test_frontend_recovery_after_pointer_switch(self):
        """前端已切换但验收中断，旧版继续存活，恢复验收时不能再次覆盖已发布指针。"""
        (self.root / "data/ready").touch()
        current = self.gate.web / "current"
        verify = self.verify

        def interrupt(phase, name):
            """只在真实入口已切流且前端指针已替换后中断。"""
            if phase == "published":
                raise InterruptedError("after frontend switch")
            return verify(phase, name)

        with mock.patch.object(self, "verify", side_effect=interrupt):
            with self.assertRaisesRegex(InterruptedError, "after frontend switch"):
                self.promote()
        self.assertEqual((current / "index.html").read_text(), "new")
        inode = current.lstat().st_ino
        with self.assertRaisesRegex(RuntimeError, "unconfirmed"):
            self.gate.retire(self.locks, "new", self.verify)
        self.assertTrue(self.gate.ready("old", self.gate.ports["blue"]))
        self.gate.confirm_ingress(self.locks, "new", self.verify)
        self.assertEqual(current.lstat().st_ino, inode)
        self.assertTrue(self.gate.retire_when_drained(lambda: contextlib.nullcontext(self.locks),
                                                     "new", self.verify, seconds=8))

    def test_tls_ingress_requires_both_certificates(self):
        """端口入口的主机名不匹配时保留旧版，恢复正确的入口配置后可在原切流记录上继续验收。"""
        (self.root / "data/ready").touch()
        second = self.gate.listeners[1]
        self.assertEqual(self.gate.read_ingresses(self.hosts, self.certificate), {self.public: "old", second: "old"})
        self.hosts[second] = "wrong.test"
        with self.assertRaises(ssl.SSLCertVerificationError):
            self.promote()
        self.assertTrue(self.gate.ready("old", self.gate.ports["blue"]))
        self.assertEqual(json.loads(self.gate.pending.read_text())["phase"], "switching")
        self.hosts[second] = "127.0.0.1"
        self.gate.confirm_ingress(self.locks, "new", self.verify)
        self.assertTrue(self.gate.retire_when_drained(lambda: contextlib.nullcontext(self.locks),
                                                     "new", self.verify, seconds=8))

    def test_live_stream_and_websocket_do_not_block_new_posts(self):
        """收到新版 POST 结果后再放行旧流，确认 WS 仍能收发，并验证下一轮反向切回蓝槽。"""
        data = self.root / "data"
        client = self.upgrade()
        connection = http.client.HTTPConnection("127.0.0.1", self.public, timeout=10)
        self.addCleanup(connection.close)
        connection.request("GET", "/stream")
        stream = connection.getresponse()
        self.assertEqual(stream.readline(), b"data: started\n")
        (data / "ready").touch()
        record = self.promote()
        self.assertEqual(record["slot"], "green")
        self.assertEqual(self.request("POST", "/v1/responses"), (200, b"new"))
        self.assertEqual((data / "dispatches").read_text(), "new\n")
        self.assertFalse(self.gate.retire_when_drained(lambda: contextlib.nullcontext(self.locks),
                                                      "new", self.verify, seconds=0))
        with self.assertRaisesRegex(RuntimeError, "unresolved"):
            self.promote("new", "next")
        self.assertEqual(self.gate.owner.read_text(), "blue old\n")
        (data / "finish").touch()
        self.assertEqual(stream.read(), b"\ndata: response.completed\n\n")
        self.assertFalse(self.gate.retire(self.locks, "new", self.verify))
        client.sendall(b"\x89\x80\x00\x00\x00\x00")
        self.assertEqual(client.recv(2), b"\x8a\x00")
        client.close()
        retail_cutover.wait_for(lambda: self.gate.retire(self.locks, "new", self.verify), 6, "old slot did not retire")
        self.assertEqual(self.gate.owner.read_text(), "green new\n")
        self.assertFalse(self.gate._inspect(record["old_id"])["State"]["Running"])
        self.assertEqual(self.promote("new", "next")["slot"], "blue")
        self.public = self.gate.listeners[1]
        self.assertEqual(self.request("POST", "/v1/responses"), (200, b"next"))
        retail_cutover.wait_for(lambda: self.gate.retire(self.locks, "next", self.verify), 6, "green did not retire")
        self.assertEqual((data / "dispatches").read_text(), "new\nnext\n")

    @unittest.skipUnless(BINARY, "requires a Linux binary matching the VM architecture")
    def test_real_retail_process_handoff(self):
        """在临时 SQLite 库验证候选可服务但不抢任务，原进程正常退出后新版接管并可反向发布。"""
        with contextlib.closing(http.client.HTTPConnection("127.0.0.1", self.public, timeout=10)) as connection:
            password = secrets.token_urlsafe(32) + "Aa1!"
            connection.request("POST", "/api/setup", json.dumps({"username": "fixture", "password": password,
                               "confirmPassword": password}), {"Content-Type": "application/json"})
            self.assertTrue(json.loads(connection.getresponse().read())["success"])
        for old, new in (("old", "new"), ("new", "next"), ("next", "third")):
            record = self.promote(old, new)
            self.assertEqual(json.loads(self.request("GET", "/api/status")[1])["data"]["version"], new)
            self.assertTrue(json.loads(self.request("GET", "/api/setup")[1])["data"]["status"])
            self.assertTrue(self.gate.ready(new, self.gate.ports[record["slot"]], record["slot"], "waiting"))
            # 预热实例必须已打开全 Key 失败采集。外网入口不能暴露诊断策略。
            for port, expected in ((self.gate.ports[record["slot"]], "failures-only"), (self.public, None)):
                with contextlib.closing(http.client.HTTPConnection("127.0.0.1", port, timeout=4)) as probe:
                    probe.request("GET", "/health/ready")
                    response = probe.getresponse()
                    self.assertEqual(response.status, 200)
                    self.assertEqual(response.getheader("X-Retail-Capture"), expected)
            self.assertTrue(self.gate.ready(old, self.gate.ports[record["old_slot"]]))
            self.assertTrue(self.gate.retire_when_drained(lambda: contextlib.nullcontext(self.locks),
                                                         new, self.verify, seconds=8))
            self.assertTrue(self.gate.ready(new, self.gate.ports[record["slot"]], record["slot"], "owner"))

    def test_candidate_timeout_leaves_old_serving(self):
        """错误配置和未就绪候选都不能让旧入口停止响应。"""
        with self.assertRaisesRegex(RuntimeError, "release locks"):
            self.gate.promote([], "old", "new", IMAGE, self.image_id, self.verify, revision=self.revision)
        config = self.root / "nginx.conf"
        original = config.read_text()
        config.write_text("worker_shutdown_timeout 1s;\n" + original)
        with self.assertRaisesRegex(RuntimeError, "force-close"):
            self.promote()
        config.write_text(original)
        self.gate.start_seconds = 2
        with concurrent.futures.ThreadPoolExecutor(1) as pool:
            warming = pool.submit(self.promote)
            retail_cutover.wait_for(lambda: self.gate.run("ss", "-Hltn", f"( sport = :{self.gate.ports['green']} )"),
                                    5, "candidate did not start")
            # 候选仍未就绪时，旧库必须已经能读新列；不能依赖切流完成后补表。
            release.prepare_retail_schema(self.root / "data/new-api.db", verify_only=True)
            self.assertEqual(self.request("POST", "/v1/responses"), (200, b"old"))
            self.assertFalse(warming.done())
            with self.assertRaisesRegex(TimeoutError, "candidate not ready"):
                warming.result(6)
        self.assertEqual(self.request("POST", "/v1/responses"), (200, b"old"))
        self.assertFalse(self.gate.pending.exists())
        self.assertEqual(self.gate.owner.read_text(), "blue old\n")

    def test_uncertain_ingress_never_retires_old(self):
        """实际入口验收中断时，两个进程都留在原位且不能拿猜测的版本继续回收。"""
        (self.root / "data/ready").touch()
        with mock.patch.object(self, "verify", side_effect=[None, None, RuntimeError("ingress uncertain")]):
            with self.assertRaisesRegex(RuntimeError, "ingress uncertain"):
                self.promote()
        with self.assertRaisesRegex(RuntimeError, "unconfirmed"):
            self.gate.retire(self.locks, "new", self.verify)
        self.assertTrue(self.gate.ready("old", self.gate.ports["blue"]))
        self.assertEqual(self.request("POST", "/v1/responses"), (200, b"new"))
        with self.assertRaisesRegex(RuntimeError, "versions not confirmed"):
            self.gate.confirm_ingress(self.locks, "new", mock.Mock(return_value={self.public: "new"}))
        before = self.gate.workers()
        record = self.gate.confirm_ingress(self.locks, "new", self.verify)
        self.assertEqual(record["phase"], "draining")
        self.assertFalse(self.gate.workers() - before)
        # 旧 worker 仍在时回收会提前返回，等它退出再验证入口证据缺失的分支。
        previous = {tuple(worker) for worker in record["workers"]}
        retail_cutover.wait_for(lambda: not previous & self.gate.workers(), 5, "workers still draining")
        with self.assertRaisesRegex(RuntimeError, "versions not confirmed"):
            self.gate.retire(self.locks, "new", mock.Mock(return_value={}))
        self.assertTrue(self.gate.ready("old", self.gate.ports["blue"]))
        self.assertTrue(self.gate.retire_when_drained(lambda: contextlib.nullcontext(self.locks), "new", self.verify))

    def test_recover_after_stop_before_task_transfer(self):
        """模拟发布器在旧容器退出后中断，续跑只能把任务移交给已核实的新实例。"""
        (self.root / "data/ready").touch()
        record = self.promote()
        original = release.atomic_text

        def interrupt_owner_write(path, text):
            """模拟文件原子替换前进程退出，仍保留旧任务指针。"""
            if path == self.gate.owner:
                raise InterruptedError("before owner transfer")
            original(path, text)

        with mock.patch.object(release, "atomic_text", side_effect=interrupt_owner_write):
            with self.assertRaisesRegex(InterruptedError, "before owner transfer"):
                self.gate.retire_when_drained(lambda: contextlib.nullcontext(self.locks), "new", self.verify)
        self.assertEqual(self.gate.owner.read_text(), "blue old\n")
        self.assertFalse(self.gate._inspect(record["old_id"])["State"]["Running"])
        self.assertEqual(self.request("POST", "/v1/responses"), (200, b"new"))
        self.assertTrue(self.gate.retire(self.locks, "new", self.verify))
        self.assertEqual(self.gate.owner.read_text(), "green new\n")

    def test_failed_shutdown_blocks_task_transfer(self):
        """旧容器退出码异常时，保留回执和原任务指针，即使新版能提供服务也不能当作正常收尾。"""
        (self.root / "data/ready").touch()
        record = self.promote()
        (self.root / "data/fail-stop").touch()
        with self.assertRaisesRegex(RuntimeError, "did not exit cleanly"):
            self.gate.retire_when_drained(lambda: contextlib.nullcontext(self.locks), "new", self.verify, seconds=8)
        self.assertEqual(self.gate._inspect(record["old_id"])["State"]["ExitCode"], 1)
        self.assertEqual(self.gate.owner.read_text(), "blue old\n")
        self.assertEqual(json.loads(self.gate.pending.read_text())["phase"], "stopping")
        self.assertEqual(self.request("POST", "/v1/responses"), (200, b"new"))


class StreamFinish:
    """用文件信号通知模拟 SSE 请求结束，不在没有流的容器内启动轮询线程。"""

    def wait(self, timeout):
        """由请求线程等到测试端放行，避免精简镜像退出时仍有守护线程访问解释器。"""
        retail_cutover.wait_for(Path("/data/finish").exists, timeout, "stream not released")
        return True


class Container(fixture.ContainerFixture):
    """用共享测试文件控制跨进程的就绪和 SSE 终帧。"""

    def __init__(self):
        """显式释放旧流，避免依赖 Nginx reload 与固定 sleep 的相对时序。"""
        super().__init__()
        self.receipts = Path("/data/dispatches")
        self.stream_open = threading.Event()
        self.finish_stream = StreamFinish()

    @property
    def healthy(self):
        """候选需显式就绪，旧版始终可用。"""
        return self.version == "old" or Path("/data/ready").exists()


if __name__ == "__main__" and sys.argv[1:] == ["serve"]:
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(1 if Path("/data/fail-stop").exists() else 0))
    with fixture.ThreadingHTTPServer(("", 3000), SlotBackend) as backend:
        # 收到 SIGTERM 时等待已进入的测试请求结束，避免在解释器销毁期间退出工作线程。
        backend.daemon_threads = False
        backend.fixture = Container()
        backend.serve_forever()
