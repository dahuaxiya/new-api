"""验证只在排空失败且旧路由恢复后重试，绝不重复执行已开始的切换。"""

from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch

import retail_safe_release as release


class SafeReleaseTest(unittest.TestCase):
    """使用临时版本文件区分旧版恢复与已开始替换两种状态。"""

    def setUp(self):
        """不连接真实主机，保留生产代码中的文件和就绪检查。"""
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.gate = release.RetailCutover()
        self.gate.state = Path(directory.name)
        self.gate.admission = self.gate.state / "admission"
        self.gate.admission.write_text(release.DIRECT)
        (self.gate.state / "version").write_text("old")
        self.candidate = self.gate.state / "candidate"
        self.candidate.touch()
        self.gate.ready = Mock(return_value=True)
        self.gate.run = Mock(side_effect=lambda command, *args: "inactive" if command == "systemctl" else "")
        self.verify = Mock()
        self.timeout = TimeoutError("active connections; replacement not started")
        self.switch = Mock()
        for item in (patch.object(release, "RetailCutover", return_value=self.gate),
                     patch.object(release, "switch_retail_backend", self.switch)):
            item.start()
            self.addCleanup(item.stop)

    def publish(self):
        """复用同一组候选文件和校验回调，统计真正进入交接的次数。"""
        return release.release_retail([], "old", "new", self.candidate, {}, self.verify)

    def test_reverify_after_drain(self):
        """重试前须再次验证，远端变化后禁止进入第二次交接。"""
        self.switch.side_effect = [self.timeout, None]
        self.verify.side_effect = [None, RuntimeError("changed")]
        with self.assertRaisesRegex(RuntimeError, "changed"):
            self.publish()
        self.assertEqual(self.switch.call_count, 1)

    def test_retry_once_then_success(self):
        """旧版恢复可用后允许第二个窗口，并在成功后立即退出。"""
        self.switch.side_effect = [self.timeout, None]
        self.assertEqual(self.publish(), 2)
        self.assertEqual(self.verify.call_count, 2)

    def test_persistent_stream_defers(self):
        """持续长连接耗尽次数后退出，不能改用强制停机。"""
        self.switch.side_effect = self.timeout
        with self.assertRaises(TimeoutError):
            self.publish()
        self.assertEqual(self.switch.call_count, 3)

    def test_started_replacement_never_retries(self):
        """新版未就绪或版本已切换均不可重试。"""
        self.switch.side_effect = TimeoutError("new retail backend not ready; gate retained")
        with self.assertRaises(TimeoutError):
            self.publish()
        self.assertEqual(self.switch.call_count, 1)
        (self.gate.state / "version").write_text("new")
        self.switch.side_effect = self.timeout
        with self.assertRaises(TimeoutError):
            self.publish()
        self.assertEqual(self.switch.call_count, 2)
