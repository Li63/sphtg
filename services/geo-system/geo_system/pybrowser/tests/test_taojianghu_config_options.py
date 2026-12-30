import asyncio
import os

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import ContentRejectedError  # noqa: E402
from app.publishers.taojianghu import TaojianghuPublisher  # noqa: E402
from app.publishers.taojianghu_options import discover_taojianghu_options  # noqa: E402
from app.schemas import Account  # noqa: E402


def test_taojianghu_option_discovery_requires_numeric_topic():
    account = Account(id=1, platform_code="taojianghu")
    with pytest.raises(ContentRejectedError, match="目标板块"):
        asyncio.run(
            discover_taojianghu_options(
                object(), account, field="category_code", topic_id="../editor"
            )
        )


def test_taojianghu_option_discovery_uses_selected_topic(monkeypatch):
    observed = {}

    async def open_editor(self, page, account, article):
        observed["page"] = page
        observed["topic_id"] = account.extra_config.get("topic_id")
        observed["title"] = article.title

    async def discover(self, page):
        assert page is observed["page"]
        return [{"label": "综合", "value": "synthesis"}]

    monkeypatch.setattr(TaojianghuPublisher, "open_editor", open_editor)
    monkeypatch.setattr(TaojianghuPublisher, "_discover_category_options", discover)

    account = Account(
        id=1,
        platform_code="taojianghu",
        extra_config={"topic_id": "old", "category_code": "old"},
    )
    result = asyncio.run(
        discover_taojianghu_options(
            object(), account, field="category_code", topic_id="122601"
        )
    )

    assert observed["topic_id"] == "122601"
    assert result.options == [{"label": "综合", "value": "synthesis"}]
    assert result.applicable is True
    assert result.required is True


def test_taojianghu_verified_topic_falls_back_to_vetted_categories(monkeypatch):
    async def open_editor(self, page, account, article):
        return None

    async def discover(self, page):
        return []

    monkeypatch.setattr(TaojianghuPublisher, "open_editor", open_editor)
    monkeypatch.setattr(TaojianghuPublisher, "_discover_category_options", discover)

    result = asyncio.run(
        discover_taojianghu_options(
            object(),
            Account(id=1, platform_code="taojianghu"),
            field="category_code",
            topic_id="122601",
        )
    )

    assert {item["value"] for item in result.options} >= {"synthesis", "fitment"}
    assert next(item["label"] for item in result.options if item["value"] == "fitment") == "家装"
