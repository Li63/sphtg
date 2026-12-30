from __future__ import annotations

import asyncio
import json
from contextlib import asynccontextmanager
from urllib.parse import urlencode

from app.publishers.baijiahao import _BaijiaServerSaveProbe, _server_body_matches
from app.publishers.baijiahao_page_rules import load_baijiahao_page_rules


BODY = "<p>Complete sample paragraph with stable words.</p>"
TITLE = "Sample title"
COVER = "picproxy.example/cover.png"
RULES = load_baijiahao_page_rules(version="2026-12-06.10")
SAVE_RULE = RULES["actions"]["draft_save"]
COVER_RULE = RULES["fields"]["cover"]["server_readback"]


class FakeRequest:
    method = "POST"

    def __init__(self, form):
        self.post_data = urlencode(form)


class FakeResponse:
    status = 200
    url = "https://baijiahao.baidu.com/pcui/article/save"

    def __init__(self, form, reply):
        self.request = FakeRequest(form)
        self._reply = reply

    async def json(self):
        return self._reply


class FakeButton:
    async def count(self):
        return 1

    async def is_visible(self):
        return True

    async def is_enabled(self):
        return True

    async def click(self, timeout):
        assert timeout == 5000
        if getattr(self, "page", None) and self.page.after_click_url:
            self.page.url = self.page.after_click_url


class FakePage:
    url = "https://baijiahao.baidu.com/builder/rc/edit?type=news&article_id=draft-1"

    def __init__(self, response, *, url=None, after_click_url=None):
        self.response = response
        self.url = url or self.url
        self.after_click_url = after_click_url

    def get_by_role(self, role, name, exact):
        assert (role, name, exact) == ("button", "存草稿", True)
        button = FakeButton()
        button.page = self
        return button

    @asynccontextmanager
    async def expect_response(self, predicate, timeout):
        assert timeout == 15000
        assert predicate(self.response)
        class Info:
            value = asyncio.sleep(0, result=self.response)
        yield Info()


def test_server_save_requires_same_body_and_business_receipt():
    form = {"type": "news", "title": TITLE, "content": BODY, "article_id": "draft-1"}
    probe = _BaijiaServerSaveProbe(BODY, TITLE)
    asyncio.run(probe.save_once(FakePage(FakeResponse(form, {"errno": 0})), SAVE_RULE))
    assert probe.write_payload_match == "1"
    assert probe.write_business_ok == "yes"
    assert probe.article_id == "draft-1"

    broken = _BaijiaServerSaveProbe(BODY, TITLE)
    form["content"] = "<p>Different sample paragraph.</p>"
    try:
        asyncio.run(broken.save_once(FakePage(FakeResponse(form, {"errno": 0})), SAVE_RULE))
    except Exception:
        pass
    else:
        raise AssertionError("partial body must stop")
    assert broken.write_payload_match == "unobserved"

    form["content"] = BODY
    receipt = _BaijiaServerSaveProbe(BODY, TITLE)
    try:
        asyncio.run(receipt.save_once(FakePage(FakeResponse(form, {"errno": 1})), SAVE_RULE))
    except Exception:
        pass
    else:
        raise AssertionError("business rejection must stop")
    assert receipt.write_business_ok == "unobserved"



def test_new_draft_requires_receipt_and_route_identity():
    form = {"type": "news", "title": TITLE, "content": BODY}
    empty_url = "https://baijiahao.baidu.com/builder/rc/edit?type=news"
    saved_url = empty_url + "&article_id=draft-1"
    probe = _BaijiaServerSaveProbe(BODY, TITLE)
    page = FakePage(FakeResponse(form, {"errno": 0, "ret": {"article_id": "draft-1"}}),
                    url=empty_url, after_click_url=saved_url)
    asyncio.run(probe.save_once(page, SAVE_RULE))
    assert probe.article_id == "draft-1"
    for receipt, route in (
        ({"errno": 0}, saved_url),
        ({"errno": 0, "ret": {"article_id": "different"}}, saved_url),
        ({"errno": 0, "ret": {"article_id": "draft-1"}}, empty_url),
        ({"errno": 0, "ret": {"article_id": "draft-1"},
          "data": {"article_id": "different"}}, saved_url),
    ):
        candidate = _BaijiaServerSaveProbe(BODY, TITLE)
        page = FakePage(FakeResponse(form, receipt), url=empty_url,
                        after_click_url=route)
        try:
            asyncio.run(candidate.save_once(page, SAVE_RULE))
        except Exception:
            pass
        else:
            raise AssertionError("new draft identity is ambiguous")
        assert not candidate.article_id


def test_existing_draft_requires_same_post_identity():
    form = {"type": "news", "title": TITLE, "content": BODY,
            "article_id": "other-draft"}
    probe = _BaijiaServerSaveProbe(BODY, TITLE)
    try:
        asyncio.run(probe.save_once(FakePage(FakeResponse(form, {"errno": 0})), SAVE_RULE))
    except Exception:
        pass
    else:
        raise AssertionError("wrong saved draft ID accepted")


def test_server_readback_requires_same_draft_and_full_structure():
    class Read:
        url = "https://baijiahao.baidu.com/pcui/article/edit"
        status = 200

        def __init__(self, article):
            self.article = article

        async def json(self):
            return {"errno": 0, "data": {"article": self.article}}

    article = {
        "article_id": "draft-1", "title": TITLE,
        "content": BODY, "cover_layout": "one",
        "cover_images": json.dumps([{"src": COVER, "extra": "allowed"}]),
    }
    probe = _BaijiaServerSaveProbe(BODY, TITLE)
    asyncio.run(probe.verify_reload_response(Read(article), "draft-1", COVER, COVER_RULE))
    assert probe.reload_read_body_match == "yes"
    assert probe.contract == "confirmed"
    for change in (
        {"article_id": "other-draft"},
        {"title": "other title"},
        {"content": "<p>Incomplete body.</p>"},
        {"cover_layout": "three"},
        {"cover_images": json.dumps([{"src": "different"}])},
        {"cover_images": json.dumps([{"src": COVER}, {"src": "another"}])},
        {"cover_images": json.dumps({"src": COVER})},
        {"cover_images": "not-json"},
        {"cover_images": json.dumps([{"src": COVER + "-suffix"}])},
    ):
        bad = _BaijiaServerSaveProbe(BODY, TITLE)
        try:
            asyncio.run(bad.verify_reload_response(Read({**article, **change}),
                                                    "draft-1", COVER, COVER_RULE))
        except Exception:
            pass
        else:
            raise AssertionError("mismatched persisted draft must stop")
        assert bad.contract == "unconfirmed"


def test_server_body_compares_structure_not_html_bytes():
    assert _server_body_matches("<p>Complete sample paragraph with stable words.</p>", BODY)
    assert not _server_body_matches("<p>Complete sample paragraph with missing words.</p>", BODY)


def test_versioned_server_save_rules_load():
    rules = load_baijiahao_page_rules(version="2026-12-06.10")
    assert rules["fields"]["body"]["write_contract"]["before_submit"] == (
        "exact_model_or_server_saved_same_draft_title_cover_body_structure"
    )
    assert rules["actions"]["draft_save"]["locator_kind"] == "role_button_exact"
    assert rules["fields"]["cover"]["server_readback"] == COVER_RULE
