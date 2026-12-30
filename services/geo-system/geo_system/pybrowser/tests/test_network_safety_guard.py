from __future__ import annotations

import socket

import pytest

from conftest import _guard_browser_launch_kwargs


def test_external_dns_and_socket_destinations_are_blocked() -> None:
    with pytest.raises(RuntimeError, match="blocked DNS lookup"):
        socket.getaddrinfo("mp.toutiao.com", 443)
    with pytest.raises(RuntimeError, match="non-loopback destination"):
        socket.create_connection(("203.0.113.7", 443), timeout=0.01)


def test_loopback_network_and_browser_launch_remain_available() -> None:
    listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    listener.bind(("127.0.0.1", 0))
    listener.listen(1)
    client = socket.create_connection(listener.getsockname(), timeout=1)
    accepted, _ = listener.accept()
    accepted.close()
    client.close()
    listener.close()

    guarded = _guard_browser_launch_kwargs({"args": ["--start-maximized"]})
    assert "--start-maximized" in guarded["args"]
    assert "--proxy-server=http://127.0.0.1:9" in guarded["args"]
    assert any(str(arg).startswith("--host-resolver-rules=") for arg in guarded["args"])
