import asyncio

from app.baijia_profile import BaijiaAuthorObserver, probe_baijiahao_author


class _Page:
    def __init__(self, result=None, error=None):
        self.result = result
        self.error = error

    async def evaluate(self, _script):
        if self.error:
            raise self.error
        return self.result

    def on(self, _event, callback):
        self.callback = callback

    def remove_listener(self, _event, callback):
        assert self.callback == callback
        self.callback = None


class _Response:
    def __init__(self, url, payload, status=200):
        self.url = url
        self.payload = payload
        self.status = status

    async def json(self):
        return self.payload


def test_baijia_profile_only_accepts_fixed_states_and_author_name():
    assert asyncio.run(probe_baijiahao_author(_Page({"state": "found", "name": "  真实作者  "}))) == (
        "真实作者", "found"
    )
    assert asyncio.run(probe_baijiahao_author(_Page({"state": "login_rejected", "name": "伪造作者"}))) == (
        "", "login_rejected"
    )
    assert asyncio.run(probe_baijiahao_author(_Page({"state": "other", "name": "伪造作者"}))) == (
        "", "invalid_response"
    )
    assert asyncio.run(probe_baijiahao_author(_Page(error=RuntimeError("credential=secret")))) == (
        "", "page_error"
    )


def test_baijia_observer_prefers_page_authenticated_response_over_rejected_fetch():
    async def scenario():
        page = _Page({"state": "business_rejected"})
        observer = BaijiaAuthorObserver(page)
        page.callback(_Response(
            "https://baijiahao.baidu.com/user-ui/cms/settingInfo",
            {"errno": 0, "data": {"name": "平台作者"}},
        ))
        assert await probe_baijiahao_author(page, observer) == ("平台作者", "found")
        observer.close()
        assert page.callback is None

    asyncio.run(scenario())


def test_baijia_observer_rejects_foreign_and_conflicting_author_responses():
    async def scenario():
        page = _Page({"state": "business_rejected"})
        observer = BaijiaAuthorObserver(page)
        page.callback(_Response(
            "https://other.example/user-ui/cms/settingInfo",
            {"errno": 0, "data": {"name": "伪造作者"}},
        ))
        page.callback(_Response(
            "https://baijiahao.baidu.com/user-ui/cms/settingInfo",
            {"errno": 10001401, "data": {"name": "伪造作者"}},
        ))
        assert await probe_baijiahao_author(page, observer) == ("", "business_rejected")
        page.callback(_Response(
            "https://baijiahao.baidu.com/user-ui/cms/settingInfo",
            {"errno": 0, "data": {"name": "作者甲"}},
        ))
        page.callback(_Response(
            "https://baijiahao.baidu.com/user-ui/cms/settingInfo",
            {"errno": 0, "data": {"name": "作者乙"}},
        ))
        assert await probe_baijiahao_author(page, observer) == ("", "ambiguous")
        observer.close()

    asyncio.run(scenario())
