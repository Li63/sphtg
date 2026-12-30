from __future__ import annotations

import atexit
import logging
import os
import platform
import shutil
import socket
import subprocess
import time
from pathlib import Path
from typing import IO, Any
from urllib.parse import urlparse

from .config import BIN_DIR, DATA_DIR, LIVEKIT_URL

logger = logging.getLogger("process_manager")


def _parse_livekit_host_port(url: str = LIVEKIT_URL) -> tuple[str, int]:
    parsed = urlparse(url)
    host = parsed.hostname or "127.0.0.1"
    port = parsed.port or (443 if parsed.scheme == "wss" else 7880)
    return host, port


def is_port_listening(host: str, port: int, timeout: float = 0.25) -> bool:
    try:
        with socket.create_connection((host, port), timeout=timeout):
            return True
    except OSError:
        return False


def find_livekit_binary() -> Path | None:
    """Locate local livekit-server executable across Windows / macOS / Linux."""
    is_win = platform.system().lower().startswith("win")
    candidates: list[Path] = []
    if is_win:
        candidates.append(BIN_DIR / "livekit-server.exe")
        candidates.append(BIN_DIR / "livekit-server")
    else:
        candidates.append(BIN_DIR / "livekit-server")
        candidates.append(BIN_DIR / "livekit-server.exe")

    for cand in candidates:
        if cand.is_file():
            return cand

    which_path = shutil.which("livekit-server")
    if which_path:
        return Path(which_path)

    if not is_win:
        for fallback in (Path("/opt/homebrew/bin/livekit-server"), Path("/usr/local/bin/livekit-server")):
            if fallback.is_file():
                return fallback
    return None


class LiveKitProcessManager:
    """
    Cross-platform managed subprocess wrapper for local `livekit-server --dev`.
    Ensures clean termination on FastAPI lifespan shutdown and Python process exit (Windows + macOS).
    """

    def __init__(self, url: str = LIVEKIT_URL) -> None:
        self.url = url
        self.host, self.port = _parse_livekit_host_port(url)
        self._proc: subprocess.Popen[Any] | None = None
        self._log_file: IO[str] | None = None
        self._managed: bool = False
        self._binary_path: Path | None = None
        self._last_error: str = ""
        self._atexit_registered: bool = False

    def is_local_target(self) -> bool:
        return self.host in ("127.0.0.1", "localhost", "::1")

    def start(self) -> dict[str, Any]:
        self._binary_path = find_livekit_binary()
        if not self.is_local_target():
            return self.status()

        if is_port_listening(self.host, self.port):
            logger.info("LiveKit port %s:%s already listening, reusing existing instance", self.host, self.port)
            return self.status()

        if self._proc is not None and self._proc.poll() is None:
            return self.status()

        if self._binary_path is None:
            self._last_error = "未找到 livekit-server 可执行文件，当前以网页直出音频模式运行"
            logger.info(self._last_error)
            return self.status()

        DATA_DIR.mkdir(parents=True, exist_ok=True)
        log_path = DATA_DIR / "livekit.log"
        try:
            self._log_file = log_path.open("a", encoding="utf-8", errors="replace")
            kwargs: dict[str, Any] = {
                "stdout": self._log_file,
                "stderr": subprocess.STDOUT,
                "cwd": str(DATA_DIR),
            }
            if os.name == "nt":
                creation_flags = getattr(subprocess, "CREATE_NEW_PROCESS_GROUP", 0) | getattr(
                    subprocess, "CREATE_NO_WINDOW", 0
                )
                kwargs["creationflags"] = creation_flags
            else:
                kwargs["start_new_session"] = True

            cmd = [str(self._binary_path), "--dev", "--bind", "127.0.0.1"]
            self._proc = subprocess.Popen(cmd, **kwargs)
            self._managed = True
            self._last_error = ""

            if not self._atexit_registered:
                atexit.register(self.stop)
                self._atexit_registered = True

            # Wait briefly for port to become ready
            deadline = time.monotonic() + 2.5
            while time.monotonic() < deadline:
                if self._proc.poll() is not None:
                    self._last_error = f"livekit-server 提前退出 (code={self._proc.returncode})"
                    logger.warning(self._last_error)
                    self._close_log_handle()
                    self._proc = None
                    self._managed = False
                    break
                if is_port_listening(self.host, self.port, timeout=0.15):
                    logger.info("Managed livekit-server started (pid=%s) at %s:%s", self._proc.pid, self.host, self.port)
                    break
                time.sleep(0.15)
        except Exception as exc:
            self._last_error = f"启动 livekit-server 失败: {exc}"
            logger.warning(self._last_error)
            self._close_log_handle()
            self._proc = None
            self._managed = False

        return self.status()

    def stop(self) -> None:
        proc = self._proc
        self._proc = None
        self._managed = False
        if proc is not None:
            try:
                if proc.poll() is None:
                    logger.info("Stopping managed livekit-server (pid=%s)...", proc.pid)
                    proc.terminate()
                    try:
                        proc.wait(timeout=3.0)
                    except subprocess.TimeoutExpired:
                        logger.warning("livekit-server did not exit gracefully, killing pid=%s", proc.pid)
                        proc.kill()
                        try:
                            proc.wait(timeout=2.0)
                        except subprocess.TimeoutExpired:
                            pass
            except Exception as exc:
                logger.debug("Error while stopping livekit-server: %s", exc)
        self._close_log_handle()

    def _close_log_handle(self) -> None:
        if self._log_file is not None:
            try:
                self._log_file.close()
            except Exception:
                pass
            self._log_file = None

    def status(self) -> dict[str, Any]:
        binary = self._binary_path or find_livekit_binary()
        proc_running = self._proc is not None and self._proc.poll() is None
        return {
            "binary_found": binary is not None,
            "binary_path": str(binary) if binary else "",
            "managed": self._managed and proc_running,
            "pid": self._proc.pid if proc_running and self._proc else None,
            "port_listening": is_port_listening(self.host, self.port, timeout=0.15),
            "last_error": self._last_error,
        }
