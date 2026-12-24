"""零售单机蓝绿发布。由已验签的 release 发布器调用，不提供绕过现场校验的命令行。"""

import contextlib
import http.client
import json
import os
import re
import signal
import socket
import sqlite3
import ssl
import subprocess
import time
from pathlib import Path

from retail_cutover import (COMPOSE_DIRECTORY, DIRECT, RetailCutover, atomic_text, checked_version,
                            require_publish_locks, wait_for)


SERVICE = "new-api-retail"


def prepare_retail_schema(path, *, verify_only=False):
    """仅适配已演练的零售 SQLite WAL 库。旧版仍在服务，禁止重建表、删除旧选项或启动主节点。"""
    if path.resolve(strict=True) != path or not path.is_file():
        raise RuntimeError("unexpected retail database path")
    # mode=rw 禁止在挂载失效时创建空库。短暂等待现有写事务，不能无限期阻塞旧版写入。
    with contextlib.closing(sqlite3.connect(path.as_uri() + "?mode=rw", uri=True, timeout=3,
                                           isolation_level=None)) as db, db:
        if db.execute("PRAGMA journal_mode").fetchone() != ("wal",):
            raise RuntimeError("expected retail WAL database")
        db.execute("BEGIN" if verify_only else "BEGIN IMMEDIATE")
        if db.execute("""SELECT 1 FROM options WHERE key IN
                       ('CheckSensitiveEnabled','CheckSensitiveOnPromptEnabled','StopOnSensitiveEnabled',
                        'SensitiveWords','StreamCacheQueueLength') LIMIT 1""").fetchone():
            raise RuntimeError("legacy sensitive word options require a separate migration")

        columns = {row[1]: row for row in db.execute("PRAGMA table_info(quota_data)")}
        if not {"id", "user_id", "model_name", "created_at", "token_used", "count", "quota"} <= columns.keys():
            raise RuntimeError("unexpected quota_data schema")
        if not verify_only:
            if "cache_read_tokens" not in columns:
                db.execute("ALTER TABLE quota_data ADD COLUMN cache_read_tokens INTEGER DEFAULT 0")
            if "cache_creation_tokens" not in columns:
                db.execute("ALTER TABLE quota_data ADD COLUMN cache_creation_tokens INTEGER DEFAULT 0")
            db.execute("CREATE INDEX IF NOT EXISTS idx_system_tasks_type_id ON system_tasks(type,id)")
            db.execute("CREATE INDEX IF NOT EXISTS idx_audit_time_event ON audit_logs(created_at,event_id)")

        # IF NOT EXISTS 不保证同名索引属于目标表或列顺序正确。任何偏差都必须在提交前回滚。
        columns = {row[1]: row for row in db.execute("PRAGMA table_info(quota_data)")}
        for key in ("cache_read_tokens", "cache_creation_tokens"):
            col = columns.get(key)
            if not col or col[2].upper() != "INTEGER" or col[4] != "0" or col[5]:
                raise RuntimeError(f"incompatible quota_data.{key}")
        for table, name, expected in (
            ("system_tasks", "idx_system_tasks_type_id", ["type", "id"]),
            ("audit_logs", "idx_audit_time_event", ["created_at", "event_id"]),
        ):
            index = db.execute('SELECT "unique", partial FROM pragma_index_list(?) WHERE name=?',
                               (table, name)).fetchone()
            keys = db.execute("SELECT name FROM pragma_index_info(?) ORDER BY seqno", (name,))
            if index != (0, 0) or [row[0] for row in keys] != expected:
                raise RuntimeError(f"incompatible retail index {name}")


class LocalIngress(http.client.HTTPSConnection):
    """只访问本机 Nginx，沿用真实入口的 Host、SNI 和证书验证，避免 DNS 或 CDN 把验收带到其他机器。"""

    def connect(self):
        """每次探测都创建新连接，确保请求由当前监听的 worker 处理。"""
        raw = socket.create_connection(("127.0.0.1", self.port), timeout=self.timeout)
        try:
            self.sock = self._context.wrap_socket(raw, server_hostname=self.host)
        except BaseException:
            raw.close()
            raise


class BlueGreen(RetailCutover):
    """只在两套固定的回环槽位之间切流；延后回收必须重新获取发布锁并重新验证运行基线。"""

    def __init__(self):
        """路由、任务指针和交接回执分开持久化，发布器中断后禁止根据端口猜测交接是否完成。"""
        super().__init__()
        self.app = COMPOSE_DIRECTORY
        self.web = Path("/var/www/new-api-retail")
        self.ports = {"blue": 3002, "green": 3003}
        self.listeners = (443, 11443)
        self.route_file = self.admission.with_name("luobo-retail-backend.conf")
        self.pending = self.state / "blue-green.json"
        self.owner = self.app / "private/retail-task-owner"

    def read_ingresses(self, hosts, cafile=None):
        """从已审阅的入口主机名映射读取零售版本。私有 CA 需显式提供信任文件，任何探针失败都中止交接。"""
        if set(hosts) != set(self.listeners):
            raise RuntimeError("expected both retail ingress hosts")
        context = ssl.create_default_context(cafile=cafile)
        observed = {}
        for port in self.listeners:
            # 静态首页、登录跳转和错误站点也可能返回 200，必须分别核对就绪响应与零售状态。
            for path in ("/health/ready", "/api/status"):
                with contextlib.closing(LocalIngress(hosts[port], port, timeout=4, context=context)) as client:
                    client.request("GET", path, headers={"Cache-Control": "no-cache", "Connection": "close"})
                    response = client.getresponse()
                    if response.status != 200:
                        raise RuntimeError(f"retail ingress {port} probe failed")
                    if path == "/health/ready":
                        if response.read(1):
                            raise RuntimeError(f"unexpected readiness response on {port}")
                        continue
                    status = json.loads(response.read(262145))
                    if status["success"] is not True or status["data"]["site_mode"] != "retail":
                        raise RuntimeError(f"unexpected site on {port}")
                    observed[port] = checked_version(status["data"]["version"])
        return observed

    def _route_text(self, slot):
        """只允许固定槽位；不把发布参数、请求头或变量拼成代理目标。"""
        return f"proxy_hide_header X-Retail-Capture;\nproxy_pass http://127.0.0.1:{self.ports[slot]};\n"

    def _check_route(self, slot):
        """要求所有后端引用只出现在同一个片段，禁止仍直连任一槽位或强制定时关闭旧连接。"""
        if self.route_file.read_text() != self._route_text(slot) or self.admission.read_text() != DIRECT:
            raise RuntimeError("unexpected retail route or active admission gate")
        config = self.run(*self.nginx, "-T")
        sections = re.split(r"^# configuration file ([^\n]+):\n", config, flags=re.M)
        files = dict(zip(sections[1::2], sections[2::2]))
        if str(self.route_file) not in files:
            raise RuntimeError("blue-green include not loaded")
        for filename, text in files.items():
            text = re.sub(r"#.*", "", text)
            if filename != str(self.route_file) and any(re.search(rf":{port}\b", text) for port in self.ports.values()):
                raise RuntimeError("retail route bypasses blue-green include")
            for timeout in re.findall(r"\bworker_shutdown_timeout\s+([^;]+);", text):
                if not re.fullmatch(r"0(?:ms|s)?", timeout.strip()):
                    raise RuntimeError("nginx would force-close old connections")

    def _switched(self, previous):
        """每个零售监听地址都要有新 worker 接管，旧 worker 不再 accept；不能只看 reload 返回码。"""
        current = self.workers()
        old = {pid for pid, _ in previous & current}
        new = {pid for pid, _ in current - previous}
        for port in self.listeners:
            sockets = self.run("ss", "-Hltnp", f"( sport = :{port} )").splitlines()
            if not sockets:
                return False
            for line in sockets:
                owners = set(re.findall(r"\bpid=(\d+),", line))
                if owners & old or not owners & new:
                    return False
        return True

    def _inspect(self, name):
        """仅在内存中解析 Docker 状态，避免把含密钥的 Env 写入回执或错误。"""
        return json.loads(self.run("docker", "container", "inspect", name))[0]

    def _instance(self, name, slot, version, role):
        """同时确认端口映射、运行版本和任务身份；仅首次迁移允许没有蓝绿探针的原始蓝槽。"""
        instance = self._inspect(name)
        expected = {"3000/tcp": [{"HostIp": "127.0.0.1", "HostPort": str(self.ports[slot])}]}
        legacy = name == SERVICE
        if (not instance["State"]["Running"] or instance["HostConfig"]["PortBindings"] != expected
                or (legacy and slot != "blue")
                or not self.ready(version, self.ports[slot], None if legacy else slot, role)):
            raise RuntimeError("retail instance does not match expected slot, version or task owner")
        return instance

    def _start(self, slot, version, image, image_id, old):
        """复用已审阅的本机 Compose 基线，用独立项目启动空槽位；不重建正在服务的容器。"""
        name = f"{SERVICE}-{slot}"
        port = self.ports[slot]
        if not re.fullmatch(r"[a-z0-9][a-z0-9._/-]*:[a-zA-Z0-9_.-]+", image):
            raise ValueError("expected a local release image tag")
        if self.run("docker", "image", "inspect", "-f", "{{.Id}}", image).strip() != image_id:
            raise RuntimeError("release image changed")
        compose = ("docker", "compose", "--project-directory", str(self.app), "-p", name,
                   "-f", str(self.app / "compose.yaml"), "-f", str(self.app / "compose.override.yaml"))
        if self.run("docker", "ps", "-q", "--filter", f"label=com.docker.compose.project={name}").strip():
            raise RuntimeError("candidate project still running")
        if self.run("ss", "-Hltn", f"( sport = :{port} )").strip():
            raise RuntimeError("candidate port is busy")
        overlay = self.app / f"compose.{slot}.yaml"
        # !override 不能退化为端口列表合并，否则候选会尝试绑定旧实例的端口。覆盖文件不写任何密钥。
        atomic_text(overlay, f"""services:
  {SERVICE}:
    container_name: {name}
    image: "{image}"
    ports: !override ["127.0.0.1:{port}:3000"]
    environment:
      VERSION: "{version}"
      NODE_TYPE: slave
      RETAIL_SLOT: {slot}
""")
        compose += ("-f", str(overlay))
        rendered = json.loads(self.run(*compose, "config", "--format", "json"))["services"][SERVICE]
        env = rendered["environment"]
        previous = dict(item.split("=", 1) for item in old["Config"]["Env"])
        expected = dict(previous, VERSION=version, NODE_TYPE="slave", RETAIL_SLOT=slot)
        if (rendered["container_name"] != name or rendered["image"] != image
                or [(item["host_ip"], item["published"], item["target"]) for item in rendered["ports"]]
                != [("127.0.0.1", str(port), 3000)]
                or env.get("VERSION") != version or env.get("NODE_TYPE") != "slave" or env.get("RETAIL_SLOT") != slot
                or not env.get("SESSION_SECRET") or not env.get("CRYPTO_SECRET")
                or env.get("SITE_MODE") != "retail" or env.get("BATCH_UPDATE_ENABLED") != "false"
                or env.get("MEMORY_CACHE_ENABLED") != "false" or env.get("REDIS_CONN_STRING")
                or env.get("SQL_DSN") or env.get("LOG_SQL_DSN")
                or env.get("SQLITE_PATH") != "/data/new-api.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
                or any(expected.get(key) != value for key, value in env.items())):
            raise RuntimeError("incompatible retail compose configuration")
        mounts = {(item["Destination"], item["Source"], item["RW"]) for item in old["Mounts"]}
        proposed = {(item["target"], item["source"], not item.get("read_only")) for item in rendered["volumes"]}
        if (mounts != proposed or ("/run/new-api", str(self.owner.parent), False) not in mounts
                or ("/data", str(self.app / "data"), True) not in mounts):
            raise RuntimeError("retail shared mounts changed")
        # 两槽均为从节点，必须在预热之前完成增量变更；之后若预热失败，旧版继续使用兼容结构。
        prepare_retail_schema(self.app / "data/new-api.db")
        self.run(*compose, "up", "-d", "--no-deps", "--no-build", "--pull", "never", SERVICE, timeout=30)
        wait_for(lambda: self.ready(version, port, slot, "waiting"), self.start_seconds,
                 "candidate not ready; original route retained")
        instance = self._instance(name, slot, version, "waiting")
        if (instance["Image"] != image_id or dict(item.split("=", 1) for item in instance["Config"]["Env"]) != expected
                or {(item["Destination"], item["Source"], item["RW"]) for item in instance["Mounts"]} != mounts):
            raise RuntimeError("candidate differs from approved runtime")
        return instance

    def _frontend(self, version, revision):
        """只允许使用发布器已校验的独立版本目录，不能把后端切换到与前端回执不同的提交。"""
        target = self.web / checked_version(version)
        if (not re.fullmatch(r"[0-9a-f]{40}", revision) or target.resolve(strict=True) != target
                or not (target / "index.html").is_file()):
            raise RuntimeError("invalid staged frontend")
        metadata = json.loads((target / "release.json").read_bytes())
        if (metadata.get("branch") != "release" or metadata.get("revision") != revision
                or metadata.get("backend_revision") != revision):
            raise RuntimeError("frontend manifest does not match candidate")
        return target

    def promote(self, locks, old_version, version, image, image_id, verify, *, revision):
        """持锁校验基线及共库兼容性，预热后切流。返回表示新版接流，不表示旧版已退出。"""
        require_publish_locks(locks)
        if self.pending.exists() or checked_version(old_version) == checked_version(version):
            raise RuntimeError("unresolved release or identical versions")
        current = self.web / "current"
        old_web = current.resolve(strict=True)
        if not current.is_symlink() or old_web == self._frontend(version, revision):
            raise RuntimeError("unexpected frontend baseline")
        old_slot, owner_version = self.owner.read_text().strip().split()
        if old_slot not in self.ports or owner_version != old_version:
            raise RuntimeError("unexpected task owner")
        slot = "green" if old_slot == "blue" else "blue"
        self._check_route(old_slot)
        old_name = f"{SERVICE}-{old_slot}"
        if old_slot == "blue" and not self.run("docker", "ps", "-aq", "--filter", f"name=^/{old_name}$").strip():
            old_name = SERVICE
        old = self._instance(old_name, old_slot, old_version, "owner")
        verify("baseline", old_name)
        new = self._start(slot, version, image, image_id, old)
        verify("candidate", f"{SERVICE}-{slot}")
        self._check_route(old_slot)
        live_old = self._instance(old_name, old_slot, old_version, "owner")
        live_new = self._instance(f"{SERVICE}-{slot}", slot, version, "waiting")
        if (self.owner.read_text() != f"{old_slot} {old_version}\n"
                or current.resolve(strict=True) != old_web
                or live_old["Id"] != old["Id"] or live_new["Id"] != new["Id"]
                or live_old["State"]["StartedAt"] != old["State"]["StartedAt"]
                or live_new["State"]["StartedAt"] != new["State"]["StartedAt"]):
            raise RuntimeError("baseline changed during warmup")
        prepare_retail_schema(self.app / "data/new-api.db", verify_only=True)
        previous = self.workers()
        record = dict(old_slot=old_slot, old_name=old_name, old_version=old_version, old_id=old["Id"],
                      old_started=old["State"]["StartedAt"], new_started=new["State"]["StartedAt"],
                      slot=slot, version=version, new_id=new["Id"], workers=sorted(previous), phase="switching",
                      old_web=str(old_web), revision=revision)
        # 先写回执再改路由。SIGHUP 后即使 SSH 中断，也不能假设新版没接流而自动撤回或删容器。
        atomic_text(self.pending, json.dumps(record))
        atomic_text(self.route_file, self._route_text(slot))
        try:
            self._check_route(slot)
        except Exception:
            # 尚未给 master 发信号，恢复磁盘上的旧配置，保留候选和回执供人工核对。
            atomic_text(self.route_file, self._route_text(old_slot))
            raise
        os.kill(int(self.pidfile.read_text().strip()), signal.SIGHUP)
        wait_for(lambda: self._switched(previous), 8, "reload uncertain; keep both instances")
        return self.confirm_ingress(locks, version, verify)

    def confirm_ingress(self, locks, version, verify):
        """可从 switching 续跑。只接受已实际切流的现场，不能再发一次 SIGHUP 或覆盖未核对的路由。"""
        require_publish_locks(locks)
        record = json.loads(self.pending.read_text())
        slot, old_slot = record["slot"], record["old_slot"]
        if (record["phase"] not in ("switching", "frontend") or record["version"] != checked_version(version)
                or {old_slot, slot} != set(self.ports)
                or self.owner.read_text() != f"{old_slot} {record['old_version']}\n"):
            raise RuntimeError("unexpected handoff state; keep both instances")
        self._check_route(slot)
        if not self._switched({tuple(worker) for worker in record["workers"]}):
            raise RuntimeError("new listeners not established")
        name = f"{SERVICE}-{slot}"
        old = self._instance(record["old_name"], old_slot, record["old_version"], "owner")
        new = self._instance(name, slot, version, "waiting")
        if (old["Id"] != record["old_id"] or new["Id"] != record["new_id"]
                or old["State"]["StartedAt"] != record["old_started"]
                or new["State"]["StartedAt"] != record["new_started"]):
            raise RuntimeError("instance changed during handoff")
        # 续跑时文件可能已替换但信号未送达。要求逐个入口回读版本，缺少任一入口的证据都保留两版。
        self._verify_ingresses(verify, "ingress", name, version)
        current = self.web / "current"
        target = self._frontend(version, record["revision"])
        actual = current.resolve(strict=True)
        if not current.is_symlink() or (str(actual) != record["old_web"] and
                                        (record["phase"] != "frontend" or actual != target)):
            raise RuntimeError("frontend changed during handoff")
        # 将切换意图持久化。若进程在 replace 成功后退出，续跑可识别新版指针，不能重复切换或覆盖第三方版本。
        record["phase"] = "frontend"
        atomic_text(self.pending, json.dumps(record))
        if actual != target:
            pointer = self.web / (".current-" + version)
            if not pointer.is_symlink():
                pointer.symlink_to(target)
            if pointer.resolve(strict=True) != target:
                raise RuntimeError("unexpected pending frontend pointer")
            os.replace(pointer, current)
        if current.resolve(strict=True) != target:
            raise RuntimeError("frontend switch not observed")
        self._verify_ingresses(verify, "published", name, version)
        record["phase"] = "draining"
        atomic_text(self.pending, json.dumps(record))
        return record

    def _verify_ingresses(self, verify, phase, name, version):
        """要求发布器从两个独立 TLS 入口得到精确版本，不能把任意真值或直连探针当作接管证明。"""
        observed = verify(phase, name)
        if observed != {port: version for port in self.listeners}:
            raise RuntimeError("ingress versions not confirmed; keep both instances")

    def retire(self, locks, version, verify):
        """每轮重新核验入口和容器 ID。返回 False 表示仍有旧请求，调用方应释放锁后再试。"""
        require_publish_locks(locks)
        record = json.loads(self.pending.read_text())
        slot, old_slot = record["slot"], record["old_slot"]
        if (record["phase"] not in ("draining", "stopping") or record["version"] != checked_version(version)
                or {old_slot, slot} != set(self.ports)):
            raise RuntimeError("unconfirmed handoff; keep both instances")
        self._check_route(slot)
        if (self.web / "current").resolve(strict=True) != self._frontend(version, record["revision"]):
            raise RuntimeError("published frontend changed")
        name = f"{SERVICE}-{slot}"
        old = self._inspect(record["old_name"])
        if (old["Id"] != record["old_id"] or old["Id"] == record["new_id"]
                or old["State"]["StartedAt"] != record["old_started"]):
            raise RuntimeError("old instance changed")
        previous = {tuple(worker) for worker in record["workers"]}
        port = self.ports[old_slot]
        if previous & self.workers() or self.run("ss", "-Htn", "state", "established",
                                                f"( sport = :{port} or dport = :{port} )").strip():
            return False
        if not self._switched(previous):
            raise RuntimeError("new listeners not established")
        self._verify_ingresses(verify, "retire", name, version)
        target = f"{slot} {version}\n"
        owner = self.owner.read_text()
        role = "owner" if owner == target else "waiting"
        new = self._instance(name, slot, version, role)
        if new["Id"] != record["new_id"] or new["State"]["StartedAt"] != record["new_started"]:
            raise RuntimeError("new instance changed")
        if old["State"]["Running"]:
            if owner != f"{old_slot} {record['old_version']}\n":
                raise RuntimeError("task owner changed before old instance exited")
            if record["phase"] == "stopping" and not self.ready(record["old_version"], port):
                # 上次客户端退出时 Docker 可能仍在等进程收尾，不能重发信号打断结算。
                return False
            record["phase"] = "stopping"
            atomic_text(self.pending, json.dumps(record))
            # -1 禁止 Docker 超时发 SIGKILL。客户端等待超时不代表容器已退出，下轮按原 ID 核实。
            try:
                self.run("docker", "stop", "--timeout", "-1", record["old_id"], timeout=10)
            except subprocess.TimeoutExpired:
                return False
            old = self._inspect(record["old_id"])
        if record["phase"] != "stopping" or old["State"]["Status"] != "exited" or old["State"]["ExitCode"] != 0:
            raise RuntimeError("old instance did not exit cleanly; check settlements")
        if owner != target:
            if owner != f"{old_slot} {record['old_version']}\n":
                raise RuntimeError("unexpected task owner after drain")
            atomic_text(self.owner, target)
        wait_for(lambda: self.ready(version, self.ports[slot], slot, "owner"), 8, "task handoff not observed")
        self.pending.unlink()
        return True

    def retire_when_drained(self, acquire_locks, version, verify, seconds=600):
        """由切流后的独立收尾步骤调用。等待时不占用发布锁，到期保留两版和回执，可由同一发布任务续跑。"""
        deadline = time.monotonic() + seconds
        while True:
            with acquire_locks() as locks:
                if self.retire(locks, version, verify):
                    return True
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                return False
            time.sleep(min(5, remaining))
