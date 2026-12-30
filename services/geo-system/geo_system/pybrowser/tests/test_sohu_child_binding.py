"""Simulated Sohu login capture: account chooser is read-only and isolated."""
import asyncio
import json
from types import SimpleNamespace

from app.sohu_child_binding import read_sohu_child_id

PARENT = json.dumps({"id": 123, "name": "parent", "status": 1})


class Reply:
    url = "https://mp.sohu.com/mpbp/bp/account/listV2"
    request = SimpleNamespace(method="GET")
    status = 200
    def __init__(self, groups): self.groups = groups
    async def json(self): return {"code": 8800000, "data": {"data": self.groups}}


class Watch:
    def __init__(self, reply): self.reply = reply
    async def __aenter__(self): return self
    async def __aexit__(self, *_): return False
    @property
    async def value(self): return self.reply


class Probe:
    def __init__(self, reply): self.reply = reply; self.closed = False; self.visited = []; self.url = ""
    def expect_response(self, predicate, **_):
        assert predicate(self.reply)
        return Watch(self.reply)
    async def goto(self, url, **_): self.visited.append(url); self.url = url
    async def close(self): self.closed = True


class Editor:
    def __init__(self, groups):
        self.probe = Probe(Reply(groups))
        self.context = SimpleNamespace(new_page=self.new_page)
        self.visited = []
    async def new_page(self): return self.probe


def group(parent=123, child=456, name="target"):
    return {"accountInfos": [{"id": parent, "nickName": "parent", "status": 1}],
            "managerAccounts": [], "authorAccounts": [{"id": child, "nickName": name}]}


def test_child_id_from_same_parent_group_and_temporary_tab():
    editor = Editor([group()])
    assert asyncio.run(read_sohu_child_id(editor, PARENT, "target")) == "456"
    assert editor.visited == []
    assert editor.probe.closed
    assert editor.probe.visited == ["https://mp.sohu.com/accountSelect"]


def test_wrong_group_or_duplicate_child_stays_unbound():
    for groups in ([group(name="other"), group(parent=789)],
                   [group(), group(parent=789, child=999)],
                   [group(), group(parent=789, child=999, name="target")]):
        editor = Editor(groups)
        assert asyncio.run(read_sohu_child_id(editor, PARENT, "target")) == ""
        assert editor.probe.closed


def test_chooser_redirect_never_binds_child():
    editor = Editor([group()])
    async def diverted(url, **_):
        editor.probe.visited.append(url)
        editor.probe.url = "https://mp.sohu.com/login"
    editor.probe.goto = diverted
    assert asyncio.run(read_sohu_child_id(editor, PARENT, "target")) == ""
    assert editor.probe.closed
