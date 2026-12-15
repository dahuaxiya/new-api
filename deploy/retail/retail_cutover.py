"""零售发布的单实例交接。只暂缓 Nginx 的空就绪子请求，不代理或重放客户请求。"""

import contextlib
import fcntl
import http.client
import json
import os
from pathlib import Path
import re
import signal
import socket
import subprocess
import sys
import tempfile
import time


DIRECT = "# Retail release admission inactive.\n"
GATED = "auth_request /_luobo_retail_release_ready;\n"
UNIT = "luobo-retail-admission"
COMPOSE_DIRECTORY = Path("/opt/new-api-retail")
PUBLISH_LOCKS = (
    "/opt/new-api/.backend-release.lock",
    "/opt/new-api-retail/.backend-release.lock",
    "/var/www/new-api/.frontend-release.lock",
    "/var/www/new-api-retail/.frontend-release.lock",
)


def checked_version(version):
    """版本是已校验镜像的 VERSION 标签，不允许空标签或用通配符放行任意后端。"""
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]{0,119}", version):
        raise ValueError("invalid retail version")
    return version


def atomic_text(path, text):
    """在同目录原子发布完整配置；断电重启时闸门仍须知道允许哪个版本。"""
    with tempfile.NamedTemporaryFile(dir=path.parent, mode="w", delete=False) as stream:
        temporary = Path(stream.name)
        try:
            stream.write(text)
            stream.flush()
            os.fchmod(stream.fileno(), 0o644)
            os.fsync(stream.fileno())
            os.replace(temporary, path)
            directory = os.open(path.parent, os.O_RDONLY)
            try:
                os.fsync(directory)
            finally:
                os.close(directory)
        finally:
            temporary.unlink(missing_ok=True)


def wait_for(predicate, seconds, message):
    """只等到明确的交接条件成立；超时交给调用方恢复或停止，不强杀旧连接。"""
    deadline = time.monotonic() + seconds
    while True:
        if predicate():
            return
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError(message)
        time.sleep(min(remaining, 0.1))


class RetailCutover:
    """在已持有发布锁的主机上协调 Nginx 与唯一的业务容器，不负责选取或构建镜像。"""

    def __init__(self):
        """固定生产入口和只读探测地址；客户参数不能指定探测目标。"""
        self.state = Path("/var/lib/luobo-retail-admission")
        self.admission = Path("/etc/nginx/snippets/luobo-retail-admission.conf")
        self.probe = self.admission.with_name("luobo-retail-release-probe.conf")
        self.pidfile = Path("/run/nginx.pid")
        self.nginx = ("nginx",)
        self.backend_port = 3002
        self.gate_port = 13002
        self.unit = UNIT
        self.drain_seconds = 8
        self.start_seconds = 30
        self.handoff_seconds = 45

    def run(self, *args, timeout=8):
        """只执行参数数组；调用方可以缩短剩余时限。Nginx 和 Compose 配置可能有凭据，失败不打印正文。"""
        result = subprocess.run(args, capture_output=True, timeout=timeout, check=False)
        if result.returncode:
            raise RuntimeError(f"{Path(args[0]).name} preflight failed ({result.returncode})")
        return result.stdout.decode()

    def ready(self, version, port=None, slot=None, role=None):
        """直连指定回环端口，核实依赖、站点和精确版本；双实例还必须证明任务归属。"""
        conn = http.client.HTTPConnection("127.0.0.1", port or self.backend_port, timeout=1)
        try:
            conn.request("GET", "/health/ready")
            health = conn.getresponse()
            if health.status != 200 or health.read(1):
                return False
            if slot and (health.getheader("X-Retail-Slot") != slot or health.getheader("X-Retail-Tasks") != role):
                return False
            conn.request("GET", "/api/status")
            response = conn.getresponse()
            if response.status != 200:
                return False
            status = json.loads(response.read(262145))
            return (status["success"] is True and status["data"]["site_mode"] == "retail"
                    and status["data"]["version"] == version)
        except (OSError, http.client.HTTPException, ValueError, TypeError, KeyError):
            return False
        finally:
            conn.close()

    def workers(self):
        """按主进程及 Linux 启动时钟识别 worker；PID 被重用不能算旧 worker 还在。"""
        master = int(self.pidfile.read_text().strip())
        children = Path(f"/proc/{master}/task/{master}/children").read_text().split()
        workers = set()
        for child in children:
            base = Path("/proc") / child
            try:
                if (base / "cmdline").read_bytes().startswith(b"nginx: worker process"):
                    birth = (base / "stat").read_text().rsplit(") ", 1)[1].split()[19]
                    workers.add((child, birth))
            except FileNotFoundError:
                continue
        if not workers:
            raise RuntimeError("no running nginx workers")
        return workers

    def route(self, mode):
        """原子更换准入配置并等待新一代 worker 出现；nginx -t 本身不代表接管成功。"""
        previous = self.workers()
        atomic_text(self.admission, mode)
        self.run(*self.nginx, "-t")
        os.kill(int(self.pidfile.read_text().strip()), signal.SIGHUP)
        wait_for(lambda: self.workers() - previous, 5, "nginx reload not observed")
        return previous

    def preflight(self):
        """拒绝旧直通配置、未就绪的 socket 或上次尚在转发的探针，不能静默降级为裸重启。"""
        if self.admission.read_text() != DIRECT:
            raise RuntimeError("previous handoff unresolved; verify the recorded version before resuming")
        for suffix, required in (("socket", "active"), ("service", "inactive")):
            if self.run("systemctl", "show", "--value", "-p", "ActiveState",
                        self.unit + "." + suffix).strip() != required:
                raise RuntimeError("admission socket not ready or previous probes still active")
        config = self.run(*self.nginx, "-T")
        include = f"include {self.admission};"
        backend = f"proxy_pass http://127.0.0.1:{self.backend_port};"
        sections = re.split(r"^# configuration file ([^\n]+):\n", config, flags=re.M)
        files = dict(zip(sections[1::2], sections[2::2]))
        origins = set()
        for filename, section in files.items():
            lines = [line.split("#", 1)[0].strip() for line in section.splitlines()]
            lines = [line for line in lines if line]
            # Nginx 指令可以跨行，也可以多条挤在一行；这些限制不能依赖部署模板里的空格和缩进。
            for match in re.finditer(r"(?:^|(?<=[;{}]))\s*(auth_request|satisfy|worker_shutdown_timeout)\s+([^;]+);",
                                     "\n".join(lines), re.M):
                directive, value = match[1], match[2].strip().strip("'\"")
                if (directive == "satisfy" and value == "any") or (directive == "auth_request" and value != "off"):
                    raise RuntimeError("existing nginx access policy is incompatible with a release gate")
                if directive == "worker_shutdown_timeout" and not re.fullmatch(r"0(?:ms|s)?", value):
                    # 平滑 reload 也会触发此定时器；恢复旧路由不能撤销对旧 SSE/WS 的定时强制关闭。
                    raise RuntimeError("nginx is configured to force-close old workers")
            for index, line in enumerate(lines):
                if re.search(rf":{self.backend_port}\b", line):
                    # 只支持经核对的显式入口；还在变量、upstream 或其他写法中引用该端口时，不猜覆盖范围。
                    if line != backend or not index or lines[index - 1] != include:
                        raise RuntimeError("unguarded retail backend route")
                    origins.add(filename)
        covered = set()
        for filename, section in files.items():
            for server in re.split(r"(?m)^\s*server\s*\{\s*(?:#.*)?$", section)[1:]:
                directives = {line.split("#", 1)[0].strip() for line in server.splitlines()}
                used = {source for source in origins if f"include {source};" in directives}
                if backend in directives:
                    used.add(filename)
                if used and f"include {self.probe};" not in directives:
                    raise RuntimeError("retail virtual host is missing the internal admission probe")
                covered.update(used)
        if not origins or origins != covered:
            raise RuntimeError("unverified retail nginx include layout")
        expected_probe = f"proxy_pass http://127.0.0.1:{self.gate_port}/health/ready;"
        probe_lines = {line.strip() for line in self.probe.read_text().splitlines()}
        for directive in ("location = /_luobo_retail_release_ready {", "internal;", "auth_request off;",
                          "proxy_method GET;", "proxy_pass_request_body off;",
                          "proxy_pass_request_headers off;", 'proxy_set_header Content-Length "";',
                          "proxy_cache off;", "proxy_intercept_errors off;", "proxy_next_upstream off;", expected_probe):
            if directive not in probe_lines:
                raise RuntimeError("unexpected admission probe configuration")

    def verify_waiter(self, guard):
        """先用空探针激活真实 socket，确认 systemd 的启动进程确实在等本次锁，避免装错 unit 仍切容器。"""
        stat = os.fstat(guard.fileno())
        inode = f"{os.major(stat.st_dev):02x}:{os.minor(stat.st_dev):02x}:{stat.st_ino}"
        # TCP 建连本身就能激活 socket；不发送 HTTP，避免稍后向新版转发一个客户端早已关闭的请求。
        with socket.create_connection(("127.0.0.1", self.gate_port), timeout=2):
            def waiting_for_this_release():
                """只认 ExecStartPre 的 PID 对当前文件 inode 的阻塞共享锁，服务处于 activating 本身不够。"""
                pid = self.run("systemctl", "show", "--value", "-p", "ControlPID", self.unit + ".service").strip()
                return pid != "0" and any(
                    line.split()[1:7] == ["->", "FLOCK", "ADVISORY", "READ", pid, inode]
                    for line in Path("/proc/locks").read_text().splitlines())

            wait_for(waiting_for_this_release, 4, "socket activation did not wait on the release lock")

    def wait_ready(self):
        """供 systemd 的 ExecStartPre 使用。即使发布 SSH 中断，也只放行已记录版本的空探针。"""
        with (self.state / "gate.lock").open("rb") as guard:
            fcntl.flock(guard, fcntl.LOCK_SH)
            version = checked_version((self.state / "version").read_text().strip())
            wait_for(lambda: self.ready(version), self.start_seconds, "pinned retail backend not ready")

    @contextlib.contextmanager
    def handoff(self, old_version, new_version):
        """排空旧 worker 后交出替换截止时刻；失败时保留所钉版本，不猜测容器是否还能回滚。"""
        checked_version(old_version)
        checked_version(new_version)
        if old_version == new_version:
            raise ValueError("handoff requires distinguishable runtime versions")
        with (self.state / "gate.lock").open("rb") as guard:
            fcntl.flock(guard, fcntl.LOCK_EX | fcntl.LOCK_NB)
            self.preflight()
            if not self.ready(old_version):
                raise RuntimeError("old retail backend does not match release baseline")
            atomic_text(self.state / "version", old_version + "\n")
            # 从 socket 激活前就共用一个截止时刻，给 55 秒的入口超时留下再次验版本、唤醒探针的余量。
            deadline = time.monotonic() + self.handoff_seconds
            self.verify_waiter(guard)
            try:
                old_workers = self.route(GATED)

                def drained():
                    """旧 worker 可能还在收请求体或持有 WS；仅查一瞬间的钱包预留或 TCP 数不足以排空。"""
                    if old_workers & self.workers():
                        return False
                    return not self.run("ss", "-Htn", "state", "established",
                                        f"( sport = :{self.backend_port} or dport = :{self.backend_port} )").strip()

                wait_for(drained, min(self.drain_seconds, deadline - time.monotonic()),
                         "active connections; replacement not started")
                if time.monotonic() >= deadline:
                    raise TimeoutError("handoff deadline exceeded; replacement not started")
            except BaseException:
                # 还没有进入替换步骤；旧版仍健康时恢复正常路由，不中断旧连接或丢弃排队的请求。
                if self.ready(old_version):
                    self.route(DIRECT)
                raise
            # 先保存唯一允许的版本，再交给调用方切镜像。进程在任何一行退出都不能放行未核验的新版。
            atomic_text(self.state / "version", new_version + "\n")
            yield deadline
            wait_for(lambda: self.ready(new_version), min(self.start_seconds, deadline - time.monotonic()),
                     "new retail backend not ready; gate retained")
        # 验过新版就先释放锁，已有请求不必再等一次 Nginx reload。外层的发布锁仍在，不会交叠换版。
        self.route(DIRECT)


def require_publish_locks(locks):
    """两个发布模式共用同一组锁，必须按后端、前端顺序持有真实文件，不能只匹配文件名。"""
    if len(locks) != len(PUBLISH_LOCKS):
        raise RuntimeError("existing backend and frontend release locks required")
    for handle, filename in zip(locks, PUBLISH_LOCKS):
        if not os.path.samestat(os.fstat(handle.fileno()), os.stat(filename)):
            raise RuntimeError("unexpected release lock or order")
        fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)


def switch_retail_backend(locks, old_version, new_version, candidate, expected_config):
    """仅替换已验证的零售 Compose 服务。调用方负责 release 远端 SHA、祖先、镜像摘要与发布回执。"""
    require_publish_locks(locks)
    app = COMPOSE_DIRECTORY
    if (app / "private/retail-task-owner").exists():
        raise RuntimeError("blue-green installed; single-container replacement forbidden")
    candidate = Path(candidate)
    if candidate.parent != app or candidate.is_symlink() or not candidate.is_file():
        raise RuntimeError("expected a staged override in the retail compose directory")
    if candidate.name != ".override-" + checked_version(new_version) + ".yaml":
        raise RuntimeError("override does not belong to this release")
    name = "new-api-retail"
    if expected_config["services"][name]["environment"]["VERSION"] != new_version:
        raise RuntimeError("candidate version does not match compose configuration")
    gate = RetailCutover()
    compose = ("docker", "compose", "--project-directory", str(app))
    rendered = gate.run(*compose, "-f", str(app / "compose.yaml"), "-f", str(candidate), "config", "--format", "json")
    if json.loads(rendered) != expected_config:
        raise RuntimeError("staged compose configuration changed")
    with gate.handoff(old_version, new_version) as deadline:
        os.replace(candidate, app / "compose.override.yaml")
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("handoff deadline exceeded; verify the staged override")
        if json.loads(gate.run(*compose, "config", "--format", "json", timeout=min(8, remaining))) != expected_config:
            raise RuntimeError("activated compose configuration changed")
        # 不拉取、不构建、不启动其他服务。CLI 超时不能证明 Docker 没执行，保留新版闸门待核实。
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError("handoff deadline exceeded; container replacement not invoked")
        subprocess.run([*compose, "up", "-d", "--no-deps", "--no-build", "--pull", "never", name],
                       check=True, capture_output=True, timeout=min(25, remaining))


if __name__ == "__main__":
    if sys.argv[1:] != ["wait-ready"]:
        sys.exit("usage: retail_cutover.py wait-ready (systemd only)")
    RetailCutover().wait_ready()
