import os

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.errors import ContentRejectedError  # noqa: E402
from app.publishers import formkit as fk  # noqa: E402
from app.publishers import registry  # noqa: E402
from app.schemas import Account, Article  # noqa: E402


NEW_CODES = {"taojianghu", "eastmoney", "topnews", "lieju", "yidian", "tonghuashun"}


def test_registry_discovers_new_publishers():
    registry.autodiscover()
    assert NEW_CODES <= set(registry.known())
    for code in NEW_CODES:
        assert registry.get(code).code == code


def test_eastmoney_removes_external_links_but_keeps_anchor_text():
    source = "阅读[官方说明](https://example.com/doc)，以及<a href='https://x.test'>风险提示</a>，裸链 https://x.test/a。"
    got = fk.without_external_links(fk.without_images(source + "![图](https://x.test/a.jpg)"))
    assert "https://" not in got
    assert "官方说明" in got
    assert "风险提示" in got
    assert "![" not in got


def test_tags_are_deduplicated_and_limited():
    assert fk.split_tags("AI，工具,AI；经验,问答,第五,第六", limit=5) == [
        "AI",
        "工具",
        "经验",
        "问答",
        "第五",
    ]


def test_required_account_config_is_strict():
    account = Account(id=1, platform_code="taojianghu")
    with pytest.raises(ContentRejectedError):
        fk.config(account, "topic_id", required=True)


def test_taojianghu_practical_category_mapping():
    from app.publishers.taojianghu import _PRACTICAL_CATEGORY_LABELS

    assert _PRACTICAL_CATEGORY_LABELS["fitment"] == "家装"


def test_lieju_image_policy_keeps_at_most_two(tmp_path):
    cover = tmp_path / "cover.jpg"
    body1 = tmp_path / "body1.jpg"
    body2 = tmp_path / "body2.jpg"
    for path in (cover, body1, body2):
        path.write_bytes(b"image")
    article = Article(
        title="合格标题",
        cover_local_path=str(cover),
        inline_images={"one": str(body1), "two": str(body2)},
    )
    assert fk.local_image_paths(article, limit=2) == [str(cover), str(body1)]


def test_submit_response_extracts_accepted_id():
    ok, post_id = fk._json_success_and_id('{"code":0,"data":{"articleId":12345}}')
    assert ok is True
    assert post_id == "12345"
    failed, _ = fk._json_success_and_id('{"code":1001,"message":"内容违规"}')
    assert failed is False
    pending, pending_id = fk._json_success_and_id('{"code":0,"status":"pending","data":{"id":"draft-9"}}')
    assert pending is True
    assert pending_id == "draft-9"


def test_submit_response_extracts_yidian_doc_id_keys():
    assert fk._json_success_and_id('{"code":0,"docid":"doc-lower"}') == (
        True,
        "doc-lower",
    )
    assert fk._json_success_and_id('{"code":0,"data":{"docId":"doc-camel"}}') == (
        True,
        "doc-camel",
    )
    assert fk._json_success_and_id('{"code":0,"data":{"doc_id":"doc-snake"}}') == (
        True,
        "doc-snake",
    )
