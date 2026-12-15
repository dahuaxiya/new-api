"""在单写零售站上择时交接。只重试已确认未开始替换的排空，不接触客户请求。"""

from pathlib import Path
import time

from retail_cutover import DIRECT, RetailCutover, switch_retail_backend, wait_for


def wait_for_quiet_window(gate, seconds=20):
    """优先选零售后端空闲的时刻。持续有流量时仍由准入闸门执行严格排空。"""
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        # 此处只是减少排队时长。旧 worker 可能仍在读取请求体，不能凭端口空闲就停机。
        if not gate.run("ss", "-Htn", "state", "established",
                        f"( sport = :{gate.backend_port} or dport = :{gate.backend_port} )").strip():
            return
        time.sleep(0.5)


def release_retail(locks, old_version, new_version, candidate, expected_config, verify):
    """持四把发布锁调用。每轮重新核对线上基线及远端提交，调用方的 verify 失败须抛出异常。"""
    gate = RetailCutover()
    attempts = 3
    for attempt in range(1, attempts + 1):
        wait_for_quiet_window(gate)
        verify()
        try:
            switch_retail_backend(locks, old_version, new_version, candidate, expected_config)
            return attempt
        except TimeoutError as error:
            # 仅允许已恢复直通的排空超时。Compose 启动超时或新版未就绪时绝不能再次执行替换。
            if (str(error) != "active connections; replacement not started" or attempt == attempts
                    or not Path(candidate).is_file() or gate.admission.read_text() != DIRECT
                    or (gate.state / "version").read_text().strip() != old_version or not gate.ready(old_version)):
                raise
            # systemd 仍需把本轮排队的探针送回旧版并退出，不能让下轮请求穿过上轮代理。
            wait_for(lambda: gate.run("systemctl", "show", "--value", "-p", "ActiveState",
                                      gate.unit + ".service").strip() == "inactive",
                     12, "previous admission probes still active")
