"""仅在隔离 Linux 主机运行：真实 Nginx、systemd socket 和一个不调用供应商的零售替身。"""

import concurrent.futures
import contextlib
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import re
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest import mock

import retail_cutover
from retail_cutover import DIRECT, GATED, RetailCutover, atomic_text, wait_for


HERE = Path(__file__).resolve().parent
NGINX = os.environ.get("RETAIL_HANDOFF_TEST_NGINX")


def fixture_gate(root):
    """重建此演练专属的主机配置；systemd 子进程使用同一组无生产数据的回环端口。"""
    gate = RetailCutover()
    gates = json.loads((root / "fixture.json").read_text())
    gate.state = root
    gate.admission = root / "admission.conf"
    gate.probe = root / "probe.conf"
    gate.pidfile = root / "nginx.pid"
    gate.nginx = (gates["nginx"], "-p", str(root), "-c", str(root / "nginx.conf"))
    gate.backend_port, gate.gate_port, gate.unit = gates["backend"], gates["gate"], root.name
    return gate


class Backend(BaseHTTPRequestHandler):
    """只模拟就绪、模型 POST 和长连接；记录收到请求的版本，以便断言没有重放。"""

    def log_message(self, *args):
        """测试日志不保存请求头、URL 查询或正文。"""

    def do_GET(self):
        """提供真实 HTTP/流式边界，长连接由测试显式释放，不靠固定 sleep 判断。"""
        state = self.server.fixture
        if self.path == "/stream":
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            self.wfile.write(b"data: started\n\n")
            self.wfile.flush()
            state.stream_open.set()
            if state.finish_stream.wait(15):
                self.wfile.write(b"data: response.completed\n\n")
            return
        if self.path == "/v1/responses" and self.headers.get("Upgrade", "").lower() == "websocket":
            self.send_response_only(101)
            self.send_header("Upgrade", "websocket")
            self.send_header("Connection", "Upgrade")
            self.send_header("Sec-WebSocket-Accept", "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=")
            self.end_headers()
            # 空的 masked ping 帧不携带业务；收到 pong 才能证明旧连接还可双向使用。
            if self.rfile.read(6) == b"\x89\x80\x00\x00\x00\x00":
                self.wfile.write(b"\x8a\x00")
            return
        body = b""
        status = 200
        if self.path == "/health/ready":
            state.probes.append((self.command, self.headers.get("Authorization"), self.headers.get("Content-Length"),
                                 self.headers.get("X-Luobo-Admission-Probe")))
            status = 200 if state.healthy else 503
        elif self.path == "/api/status":
            body = json.dumps({"success": True, "data": {"site_mode": "retail", "version": state.version}}).encode()
        else:
            status = 404
        self.send_response(status)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        """一次收到的 POST 记一次，用来区分排队后交付与双发。"""
        body = self.rfile.read(int(self.headers["Content-Length"]))
        state = self.server.fixture
        state.calls.append((state.version, body, self.headers.get("Authorization")))
        if getattr(state, "receipts", None):
            with state.receipts.open("a") as output:
                output.write(state.version + "\n")
        self.send_response(200)
        self.end_headers()
        self.wfile.write(state.version.encode())


@unittest.skipUnless(NGINX and sys.platform == "linux" and os.geteuid() == 0, "requires isolated Linux/systemd and test nginx")
class HandoffTest(unittest.TestCase):
    def setUp(self):
        """为每个场景分配独立端口、运行目录和 systemd unit，不触碰系统 Nginx 或现有应用。"""
        directory = tempfile.TemporaryDirectory(prefix="luobo-handoff-test-", dir="/run")
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.root.chmod(0o755)
        with contextlib.ExitStack() as stack:
            ports = []
            for _ in range(3):
                listener = stack.enter_context(socket.socket())
                listener.bind(("127.0.0.1", 0))
                ports.append(listener.getsockname()[1])
        backend, gate_port, self.public = ports
        (self.root / "fixture.json").write_text(json.dumps({"nginx": NGINX, "backend": backend, "gate": gate_port}))
        self.gate = fixture_gate(self.root)
        (self.root / "gate.lock").touch(mode=0o644)
        atomic_text(self.gate.admission, DIRECT)
        atomic_text(self.gate.probe, (HERE / "luobo-retail-release-probe.conf").read_text().replace(":13002/", f":{gate_port}/"))
        self.pool = concurrent.futures.ThreadPoolExecutor(6)
        self.addCleanup(self.pool.shutdown)
        self.stream_open, self.finish_stream = threading.Event(), threading.Event()
        self.addCleanup(self.finish_stream.set)
        self.healthy, self.version, self.calls, self.probes = True, "old", [], []
        self.server = None
        self.start_backend()
        self.addCleanup(self.stop_backend)
        config = f"""pid {self.gate.pidfile};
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
        listen 127.0.0.1:{self.public};
        include {self.gate.probe};
        location / {{
            include {self.gate.admission};
            proxy_pass http://127.0.0.1:{backend};
            proxy_http_version 1.1;
            proxy_buffering off;
            proxy_set_header Upgrade $http_upgrade;
            proxy_set_header Connection $http_connection;
        }}
    }}
}}
"""
        (self.root / "nginx.conf").write_text(config)
        for name in ("retail_cutover.py", "test_retail_cutover.py"):
            shutil.copyfile(HERE / name, self.root / name)
        self.units = []
        self.addCleanup(self.remove_units)
        for suffix in ("service", "socket"):
            unit = Path("/run/systemd/system") / f"{self.gate.unit}.{suffix}"
            contents = (HERE / f"luobo-retail-admission.{suffix}").read_text()
            contents = contents.replace("luobo-retail-admission.socket", self.gate.unit + ".socket")
            contents = contents.replace("127.0.0.1:3002", f"127.0.0.1:{backend}").replace("127.0.0.1:13002", f"127.0.0.1:{gate_port}")
            contents = contents.replace("-I /usr/local/libexec/luobo-retail-cutover.py wait-ready",
                                        f"-B {self.root}/test_retail_cutover.py wait-ready")
            with unit.open("x") as stream:
                stream.write(contents)
            self.units.append(unit)
        self.gate.run("systemctl", "daemon-reload")
        self.gate.run("systemctl", "start", self.gate.unit + ".socket")
        self.gate.run(*self.gate.nginx)
        self.addCleanup(self.stop_nginx)
        wait_for(lambda: self.gate.ready("old"), 3, "fixture backend not ready")
        self.assertEqual(self.request("GET", "/health/ready"), (200, b""))

    def start_backend(self):
        """占用唯一的后端端口；如果旧后端仍在运行，新实例不能启动。"""
        self.server = ThreadingHTTPServer(("127.0.0.1", self.gate.backend_port), Backend)
        self.server.fixture = self
        self.thread = threading.Thread(target=self.server.serve_forever, kwargs={"poll_interval": 0.02}, daemon=True)
        self.thread.start()

    def stop_backend(self):
        """只停止本用例持有的监听器；后续可在同一端口真正重建新版。"""
        if self.server:
            self.server.shutdown()
            self.server.server_close()
            self.thread.join(2)
            self.server = None

    def stop_nginx(self):
        """关闭测试配置自己的 master，不给全机 Nginx 发送信号。"""
        if self.gate.pidfile.exists():
            os.kill(int(self.gate.pidfile.read_text()), signal.SIGTERM)
            wait_for(lambda: not self.gate.pidfile.exists(), 3, "fixture nginx did not exit")

    def remove_units(self):
        """停止并删除本次创建的临时 unit，保留同主机的其他 socket 和服务。"""
        if self.units:
            subprocess.run(["systemctl", "stop", *(unit.name for unit in self.units)], capture_output=True, timeout=8)
            for unit in self.units:
                unit.unlink(missing_ok=True)
            self.gate.run("systemctl", "daemon-reload")

    def request(self, method, path, host="localhost"):
        """从真实 Nginx 入口访问指定的测试虚拟主机；POST 只带可公开的合成测试标记。"""
        with contextlib.closing(http.client.HTTPConnection("127.0.0.1", self.public, timeout=12)) as conn:
            conn.request(method, path, b"fixture" if method == "POST" else None,
                         {"Host": host, "Authorization": "fixture-only", "Connection": "close"})
            response = conn.getresponse()
            return response.status, response.read()

    def queued(self, count=1):
        """等对应数量的 Nginx 子请求真实连上闸门；只看 systemd activating 会把发布器的自检误当成客户。"""
        wait_for(lambda: len(self.gate.run("ss", "-Htn", "state", "established",
                                           f"( dport = :{self.gate.gate_port} )").splitlines()) >= count,
                 4, "nginx requests did not reach the admission queue")

    def wait_for_gated_listener(self, previous):
        """等旧 worker 实际关闭监听套接字；仅看到新 PID 时，旧 worker 仍可能正常接收一个新请求。"""
        def switched():
            """主进程始终持有监听器；只有新 worker 持有、旧 worker 均不持有时再发测试请求。"""
            listening = self.gate.run("ss", "-Hltnp", f"( sport = :{self.public} )")
            owners = set(re.findall(r"\bpid=(\d+),", listening))
            return (self.gate.admission.read_text() == GATED and not any(pid in owners for pid, _ in previous)
                    and any(pid in owners for pid, _ in self.gate.workers() - previous))

        wait_for(switched, 4, "new nginx workers did not take the listener")

    def upgrade(self):
        """建立真正的 HTTP 101 隧道；后续可在原连接上传输 WebSocket ping/pong。"""
        client = socket.create_connection(("127.0.0.1", self.public), timeout=10)
        self.addCleanup(client.close)
        client.sendall(b"GET /v1/responses HTTP/1.1\r\nHost: localhost\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"
                       b"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n")
        data = b""
        while b"\r\n\r\n" not in data:
            received = client.recv(4096)
            self.assertTrue(received)
            data += received
        self.assertIn(b"101 Switching Protocols", data)
        return client

    def test_stream_drains_then_queued_requests_reach_ready_new_version_once(self):
        """旧 SSE 收到终帧，新 POST 和健康检查等至新版就绪；内部探针不带客户凭据或正文。"""
        self.assertEqual(self.request("GET", "/_luobo_retail_release_ready")[0], 404)
        pending_stream = self.pool.submit(self.request, "GET", "/stream")
        self.assertTrue(self.stream_open.wait(3))
        started, allow = threading.Event(), threading.Event()

        def replace():
            """把后端实际停掉并重绑旧端口，故意让新版一开始不就绪。"""
            with self.gate.handoff("old", "new"):
                self.stop_backend()
                self.version, self.healthy = "new", False
                self.start_backend()
                started.set()
                if not allow.wait(5):
                    raise TimeoutError("fixture release not allowed")
                self.healthy = True

        previous = self.gate.workers()
        release = self.pool.submit(replace)
        self.wait_for_gated_listener(previous)
        post = self.pool.submit(self.request, "POST", "/v1/responses?fixture=client-query")
        health = self.pool.submit(self.request, "GET", "/health/ready")
        self.queued(2)
        self.assertFalse(started.is_set())
        self.finish_stream.set()
        self.assertEqual(pending_stream.result(3), (200, b"data: started\n\ndata: response.completed\n\n"))
        self.assertTrue(started.wait(4))
        self.assertFalse(post.done())
        self.assertFalse(health.done())
        self.assertEqual(self.calls, [])
        allow.set()
        release.result(5)
        self.assertEqual(post.result(5), (200, b"new"))
        self.assertEqual(health.result(5), (200, b""))
        self.assertEqual(self.calls, [("new", b"fixture", "fixture-only")])
        gated_probes = [probe for probe in self.probes if probe[-1] == "ready"]
        self.assertEqual(gated_probes, [("GET", None, None, "ready")] * 2)
        self.assertEqual(self.gate.admission.read_text(), DIRECT)
        self.upgrade()

    def test_long_websocket_defers_replacement_without_dropping_client(self):
        """旧 WS 未结束时不换容器；等待中的 POST 仅在旧版执行一次，原 WS 还能回 pong。"""
        client = self.upgrade()
        self.gate.drain_seconds = 2

        def replace():
            """只要仍有活动的旧连接，就不应进入替换区。"""
            with self.gate.handoff("old", "new"):
                self.fail("replaced a live WebSocket backend")

        previous = self.gate.workers()
        release = self.pool.submit(replace)
        self.wait_for_gated_listener(previous)
        post = self.pool.submit(self.request, "POST", "/v1/responses")
        self.queued()
        with self.assertRaisesRegex(TimeoutError, "replacement not started"):
            release.result(6)
        self.assertEqual(post.result(4), (200, b"old"))
        client.sendall(b"\x89\x80\x00\x00\x00\x00")
        self.assertEqual(client.recv(2), b"\x8a\x00")
        self.assertEqual(self.calls, [("old", b"fixture", "fixture-only")])

    def test_wrong_version_stays_gated_even_after_publisher_exits(self):
        """发布进程退出后不能向仍在同端口回答 200 的旧版本发业务；期望版本恢复后才放行。"""
        with self.assertRaisesRegex(RuntimeError, "publisher interrupted"):
            with self.gate.handoff("old", "new"):
                raise RuntimeError("publisher interrupted")
        self.assertEqual(self.gate.admission.read_text(), GATED)
        post = self.pool.submit(self.request, "POST", "/v1/responses")
        self.queued()
        self.assertEqual(self.calls, [])
        self.assertFalse(post.done())
        self.version = "new"
        self.assertEqual(post.result(5), (200, b"new"))
        self.assertEqual(self.calls, [("new", b"fixture", "fixture-only")])

    def test_legacy_unguarded_ingress_refuses_replacement(self):
        """仍有直通旧版的零售入口时，不能跳过首次迁移后继续裸重启。"""
        configuration = self.root / "nginx.conf"
        configuration.write_text(configuration.read_text().replace(f"include {self.gate.admission};", ""))
        with self.assertRaisesRegex(RuntimeError, "unguarded"):
            with self.gate.handoff("old", "new"):
                self.fail("unguarded ingress accepted")
        self.assertEqual(self.request("GET", "/health/ready")[0], 200)

    def test_both_ingresses_wait_when_one_uses_a_shared_location_snippet(self):
        """第二个虚拟主机不能漏装探针；两种线上配置写法均让原始 POST 等新版，不漏发或重复。"""
        config = self.root / "nginx.conf"
        shared = self.root / "shared-proxy.conf"
        shared.write_text(f"include {self.gate.admission};\nproxy_pass http://127.0.0.1:{self.gate.backend_port};\n")
        second = f"""    server {{
        listen 127.0.0.1:{self.public};
        server_name second.test;
        location / {{
            include {shared};
        }}
    }}
"""
        both = config.read_text().rstrip().removesuffix("}") + second + "}\n"
        config.write_text(both)
        with self.assertRaisesRegex(RuntimeError, "virtual host is missing"):
            self.gate.preflight()
        config.write_text(both.replace("server_name second.test;", f"server_name second.test;\n        include {self.gate.probe};"))
        self.gate.route(DIRECT)
        with self.gate.handoff("old", "new"):
            direct = self.pool.submit(self.request, "POST", "/v1/responses", "localhost")
            shared_route = self.pool.submit(self.request, "POST", "/v1/responses", "second.test")
            self.queued(2)
            self.assertEqual(self.calls, [])
            self.version = "new"
        self.assertEqual(direct.result(5), (200, b"new"))
        self.assertEqual(shared_route.result(5), (200, b"new"))
        self.assertEqual(self.calls, [("new", b"fixture", "fixture-only")] * 2)

    def test_existing_access_policy_is_not_replaced(self):
        """正常入口保留已有的拒绝策略；换版不能替换鉴权、短路等候或在 reload 后强断连接。"""
        configuration = self.root / "nginx.conf"
        original = configuration.read_text()
        guarded = original.replace(f"include {self.gate.probe};", f"include {self.gate.probe};\n"
                                   "        auth_request\n            /fixture-authorization;\n"
                                   "        location = /fixture-authorization { internal; return 403; }")
        configuration.write_text(guarded)
        self.gate.route(DIRECT)
        wait_for(lambda: self.request("GET", "/health/ready")[0] == 403, 3, "inherited access policy not enforced")
        with self.assertRaisesRegex(RuntimeError, "existing nginx access policy"):
            with self.gate.handoff("old", "new"):
                self.fail("existing authorization subrequest was replaced")
        self.assertEqual(self.request("GET", "/health/ready")[0], 403)
        for setting, expected in (("satisfy\tany;", "existing nginx access policy"),
                                  ("worker_shutdown_timeout 1s;", "force-close")):
            with self.subTest(setting=setting):
                text = (original.replace("access_log off;", "access_log off; " + setting) if setting.startswith("satisfy")
                        else setting + "\n" + original)
                configuration.write_text(text)
                with self.assertRaisesRegex(RuntimeError, expected):
                    with self.gate.handoff("old", "new"):
                        self.fail("incompatible worker or access policy accepted")
                self.assertEqual(self.gate.admission.read_text(), DIRECT)

    def test_wrong_socket_activation_leaves_the_old_route_untouched(self):
        """socket 在监听但 unit 不等发布锁时，在更改 Nginx 或容器之前停止。"""
        unit = next(unit for unit in self.units if unit.suffix == ".service")
        unit.write_text("\n".join("ExecStartPre=/usr/bin/true" if line.startswith("ExecStartPre=") else line
                                  for line in unit.read_text().splitlines()) + "\n")
        self.gate.run("systemctl", "daemon-reload")
        with self.assertRaisesRegex(TimeoutError, "did not wait on the release lock"):
            with self.gate.handoff("old", "new"):
                self.fail("incompatible systemd unit accepted")
        self.assertEqual(self.gate.admission.read_text(), DIRECT)
        self.assertEqual(self.request("POST", "/v1/responses"), (200, b"old"))

    def test_startup_exhausts_the_shared_budget_without_releasing_traffic(self):
        """排空和就绪共用截止时间；发布器超时也不能把等待中的 POST 发给尚未 ready 的新版。"""
        self.gate.handoff_seconds = 4
        restarting = threading.Event()

        def replace():
            """模拟同端口已换版但依赖尚不可用，保留默认的 30 秒应用就绪时限。"""
            with self.gate.handoff("old", "new"):
                self.version, self.healthy = "new", False
                restarting.set()

        release = self.pool.submit(replace)
        self.assertTrue(restarting.wait(3))
        post = self.pool.submit(self.request, "POST", "/v1/responses")
        self.queued()
        with self.assertRaisesRegex(TimeoutError, "new retail backend not ready"):
            release.result(7)
        self.assertEqual(self.gate.admission.read_text(), GATED)
        self.assertFalse(post.done())
        self.assertEqual(self.calls, [])
        self.healthy = True
        self.assertEqual(post.result(5), (200, b"new"))
        self.assertEqual(self.calls, [("new", b"fixture", "fixture-only")])

    @unittest.skipUnless(os.environ.get("RETAIL_HANDOFF_TEST_IMAGE"), "requires a local Python Docker fixture image")
    def test_publisher_recreates_one_compose_container_behind_nginx(self):
        """执行正式发布器的 Compose 步骤，只替换隔离项目的容器；闸门在新容器就绪前不发模型 POST。"""
        self.stop_backend()
        app = self.root / "compose"
        app.mkdir()
        results = self.root / "synthetic-results"
        results.mkdir()
        config = {"name": self.gate.unit, "services": {"new-api-retail": {
            "image": os.environ["RETAIL_HANDOFF_TEST_IMAGE"],
            "init": True,
            "command": ["python3", "-B", "/fixture/test_retail_cutover.py", "serve-fixture"],
            "ports": [f"127.0.0.1:{self.gate.backend_port}:3000"],
            "volumes": [f"{self.root}:/fixture:ro", f"{results}:/results"],
            "environment": {"VERSION": "old"},
        }}}
        (app / "compose.yaml").write_text(json.dumps(config))
        candidate = app / ".override-new.yaml"
        candidate.write_text(json.dumps({"services": {"new-api-retail": {"environment": {"VERSION": "new"}}}}))
        compose = ("docker", "compose", "--project-directory", str(app))
        self.addCleanup(subprocess.run, [*compose, "down", "--timeout", "2"], check=True, capture_output=True)
        subprocess.run([*compose, "up", "-d", "--no-build", "--pull", "never"], check=True, capture_output=True, timeout=25)
        wait_for(lambda: self.gate.ready("old"), 8, "old container not ready")
        previous = self.gate.run(*compose, "ps", "-q", "new-api-retail").strip()
        self.assertTrue(previous)
        expected = json.loads(self.gate.run(*compose, "-f", str(app / "compose.yaml"), "-f", str(candidate), "config", "--format", "json"))
        filenames = [str(app / f"lock-{idx}") for idx in range(4)]
        with contextlib.ExitStack() as stack:
            locks = [stack.enter_context(open(name, "a")) for name in filenames]
            # 只替换生产固定路径；Nginx reload、systemd 准入锁、Compose 重建均执行真实命令。
            stack.enter_context(mock.patch.object(retail_cutover, "PUBLISH_LOCKS", filenames))
            stack.enter_context(mock.patch.object(retail_cutover, "COMPOSE_DIRECTORY", app))
            stack.enter_context(mock.patch.object(retail_cutover, "RetailCutover", return_value=self.gate))
            release = self.pool.submit(retail_cutover.switch_retail_backend, locks, "old", "new", candidate, expected)

            def replacement_running():
                """容器已经换 ID 但应用仍未通过就绪检查，是验证准入闸门的关键窗口。"""
                current = self.gate.run(*compose, "ps", "-q", "new-api-retail").strip()
                return current and current != previous

            wait_for(replacement_running, 16, "container was not recreated")
            post = self.pool.submit(self.request, "POST", "/v1/responses")
            self.queued()
            self.assertFalse((results / "dispatches").exists())
            self.assertFalse(self.gate.ready("new"))
            (results / "allow-new").touch()
            release.result(8)
            self.assertEqual(post.result(5), (200, b"new"))
            self.assertEqual((results / "dispatches").read_text().splitlines(), ["new"])
            self.assertEqual(self.request("GET", "/health/ready"), (200, b""))


class ContainerFixture:
    """Docker 演练的显式就绪开关和一次一行的合成派发回执；不连接钱包或供应商。"""

    def __init__(self):
        """所有状态只写到本次测试挂载的临时目录。"""
        self.version = os.environ["VERSION"]
        self.calls, self.probes = [], []
        self.receipts = Path("/results/dispatches")

    @property
    def healthy(self):
        """新版的容器已启动，但直到测试主动放行才算依赖就绪。"""
        return self.version == "old" or Path("/results/allow-new").exists()


if __name__ == "__main__":
    if sys.argv[1:] == ["wait-ready"]:
        fixture_gate(HERE).wait_ready()
    elif sys.argv[1:] == ["serve-fixture"]:
        with ThreadingHTTPServer(("", 3000), Backend) as backend:
            backend.fixture = ContainerFixture()
            backend.serve_forever()
    else:
        unittest.main()
