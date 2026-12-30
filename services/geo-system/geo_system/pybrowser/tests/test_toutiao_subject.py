"""The desktop hand-off accepts only a visible Toutiao manager account ID."""

import asyncio
import hashlib

import pytest

from app.toutiao_subject import (
    _ACCOUNT_LINK, _EDITOR_ACCOUNT_LINK, hash_toutiao_subject,
    read_toutiao_editor_subject, read_toutiao_subject,
)


class Link:
    def __init__(self, href: str, visible: bool = True):
        self.href = href
        self.visible = visible

    async def is_visible(self):
        return self.visible

    async def get_attribute(self, name):
        assert name == "href"
        return self.href


class Links:
    def __init__(self, links):
        self.links = links

    async def count(self):
        return len(self.links)

    def nth(self, index):
        return self.links[index]


class Page:
    def __init__(self, url, links, selector=_ACCOUNT_LINK):
        self.url = url
        self.links = links
        self.selector = selector

    def locator(self, selector):
        # A work-list, recommendation, or footer link cannot supply identity.
        assert selector == self.selector
        return Links(self.links)


_MANAGE = "https://mp.toutiao.com/profile_v4/manage/content/all?enter_from=left_menu"
_ACCOUNT = "https://www.toutiao.com/c/user/1234567890123456/?enter_from=mp_profile"


@pytest.mark.parametrize(
    ("page_url", "links", "expected"),
    [
        (_MANAGE, [Link(_ACCOUNT)], "1234567890123456"),
        ("https://mp.toutiao.com/profile_v4/manage/draft", [Link(_ACCOUNT)], "1234567890123456"),
        (_MANAGE, [], ""),
        (_MANAGE, [Link(_ACCOUNT, visible=False)], ""),
        (_MANAGE, [Link(_ACCOUNT), Link(_ACCOUNT)], ""),
        (_MANAGE, [Link(_ACCOUNT) for _ in range(9)], ""),
        (_MANAGE, [Link(_ACCOUNT, visible=False), Link(_ACCOUNT)], "1234567890123456"),
        (_MANAGE, [Link("https://evil.example/c/user/1234567890123456/")], ""),
        (_MANAGE, [Link("https://toutiao.com.evil.example/c/user/1234567890123456/")], ""),
        (_MANAGE, [Link("https://www.toutiao.com/c/user/nickname/")], ""),
        (_MANAGE, [Link("https://www.toutiao.com/c/user/0123456789/")], ""),
        (_MANAGE, [Link("https://www.toutiao.com/c/user/1234567890123456/\n")], ""),
        (_MANAGE, [Link("https://www.toutiao.com/c/user/1234567890123456/other")], ""),
        (_MANAGE, [Link("https://mp.toutiao.com/c/user/1234567890123456/")], ""),
        ("https://mp.toutiao.com/profile_v4/graphic/publish", [Link(_ACCOUNT)], ""),
        ("https://mp.toutiao.com/profile_v4/index", [Link(_ACCOUNT)], ""),
        ("https://evil.example/profile_v4/manage/content/all", [Link(_ACCOUNT)], ""),
        ("http://mp.toutiao.com/profile_v4/manage/content/all", [Link(_ACCOUNT)], ""),
    ],
)
def test_subject_requires_unique_visible_official_manager_link(page_url, links, expected):
    assert asyncio.run(read_toutiao_subject(Page(page_url, links))) == expected


def test_page_exception_does_not_expose_private_data():
    class BrokenPage:
        url = _MANAGE

        def locator(self, _selector):
            raise RuntimeError("private account details")

    assert asyncio.run(read_toutiao_subject(BrokenPage())) == ""


@pytest.mark.parametrize(
    ("page_url", "links", "expected"),
    [
        ("https://mp.toutiao.com/profile_v4/graphic/publish", [Link(_ACCOUNT)], "1234567890123456"),
        ("https://mp.toutiao.com/profile_v4/graphic/publish", [Link(_ACCOUNT, False)], ""),
        ("https://mp.toutiao.com/profile_v4/graphic/publish", [Link(_ACCOUNT), Link(_ACCOUNT)], ""),
        ("https://mp.toutiao.com/profile_v4/graphic/publish", [Link("https://evil.example/c/user/1234567890123456/")], ""),
        (_MANAGE, [Link(_ACCOUNT)], ""),
        ("https://mp.toutiao.com/profile_v4/graphic/publish-copy", [Link(_ACCOUNT)], ""),
    ],
)
def test_editor_subject_requires_unique_visible_official_link(page_url, links, expected):
    page = Page(page_url, links, _EDITOR_ACCOUNT_LINK)
    assert asyncio.run(read_toutiao_editor_subject(page)) == expected


def test_toutiao_subject_hash_rejects_non_numeric_identity():
    assert hash_toutiao_subject("1234567890123456") == hashlib.sha256(
        b"toutiao\x001234567890123456"
    ).hexdigest()
    assert hash_toutiao_subject("0123") == ""
    assert hash_toutiao_subject("123/") == ""


def test_editor_subject_page_error_stays_unverified():
    class BrokenPage:
        @property
        def url(self):
            raise RuntimeError("private account details")

    assert asyncio.run(read_toutiao_editor_subject(BrokenPage())) == ""
