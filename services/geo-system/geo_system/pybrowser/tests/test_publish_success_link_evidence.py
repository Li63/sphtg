from __future__ import annotations

import json
import sys
from pathlib import Path

import pytest

from app.api.publish import _normalize_success_evidence
from app.errors import UnknownError
from app.publish_evidence import (
    _is_reliable_post_id,
    _load_contract,
    canonical_platform_url,
    stable_post_id_from_url,
    stable_success_evidence,
)
from app.schemas import PublishResult


_CONTRACT = json.loads(
    (Path(__file__).resolve().parents[3] / "contracts" / "selfmedia-success-evidence.json")
    .read_text(encoding="utf-8")
)


_ARTICLE_LINKS = {
    "baijiahao": "https://baijiahao.baidu.com/s?id=123456789",
    "bilibili": "https://www.bilibili.com/opus/998877",
    "csdn": "https://blog.csdn.net/user/article/details/123456",
    "douyin": "https://www.douyin.com/note/735000001",
    "douyin_article": "https://www.douyin.com/note/735000002",
    "eastmoney": "https://caifuhao.eastmoney.com/news/202610120001",
    "jianshu": "https://www.jianshu.com/p/abc123",
    "lieju": "https://www.lieju.com/1/98765432.html",
    "netease": "https://www.163.com/dy/article/ABC123.html",
    "qiehao": "https://new.qq.com/rain/a/20261012A01ABC00",
    "smzdm": "https://post.smzdm.com/p/a1b2c3/",
    "sohu": "https://www.sohu.com/a/123456_98765",
    "taojianghu": "https://jianghu.taobao.com/detail/1001_2002",
    "topnews": "https://www.topnews.cn/article/local-accepted-1",
    "tonghuashun": "https://t.10jqka.com.cn/pid_123456789.shtml",
    "toutiao": "https://www.toutiao.com/item/735000003/",
    "weixin_mp": "https://mp.weixin.qq.com/s?__biz=x&mid=123456&idx=1&sn=abc",
    "xiaohongshu": "https://www.xiaohongshu.com/explore/66abcdef1234567890abcdef",
    "yidian": "https://www.yidianzixun.com/article/yd-real-49",
    "zhihu": "https://zhuanlan.zhihu.com/p/123456789",
}


@pytest.mark.parametrize("platform_code,url", _ARTICLE_LINKS.items())
def test_all_20_modes_accept_only_article_specific_canonical_links(
    platform_code: str, url: str
) -> None:
    canonical = canonical_platform_url(platform_code, url)
    assert canonical
    assert canonical_platform_url(platform_code, canonical) == canonical
    evidence, canonical = stable_success_evidence(platform_code, "", url)
    assert evidence
    assert canonical


def test_shared_success_evidence_contract_exactly_covers_20_modes() -> None:
    assert _CONTRACT["schema"] == "geo/selfmedia-success-evidence@1"
    assert set(_CONTRACT["platforms"]) == set(_ARTICLE_LINKS)
    assert set(_CONTRACT["too_short_urls"]) == set(_ARTICLE_LINKS)
    assert set(_CONTRACT["id_policies"]) == set(_ARTICLE_LINKS)
    assert set(_CONTRACT["url_id_patterns"]) == set(_ARTICLE_LINKS)
    assert {"done", "submitted"} <= set(_CONTRACT["placeholder_ids"])


@pytest.mark.parametrize(
    "platform_code,policy", _CONTRACT["id_policies"].items(), ids=_CONTRACT["id_policies"]
)
def test_platform_id_rules_are_entirely_contract_driven(
    platform_code: str, policy: dict
) -> None:
    minimum = int(policy["min_length"])
    maximum = int(policy["max_length"])
    pattern = str(policy["pattern"])
    assert minimum >= 3
    assert maximum >= minimum
    seed = "1" if pattern == "[0-9]+" else "a"
    assert _is_reliable_post_id(seed * minimum, platform_code)
    assert not _is_reliable_post_id(seed * (minimum - 1), platform_code)
    assert not _is_reliable_post_id(seed * (maximum + 1), platform_code)
    assert not _is_reliable_post_id((seed * minimum) + "/", platform_code)
    for placeholder in _CONTRACT["placeholder_ids"]:
        assert not _is_reliable_post_id(placeholder, platform_code)


def test_url_length_and_fragment_policy_come_from_contract() -> None:
    maximum = int(_CONTRACT["url_policy"]["max_length"])
    assert canonical_platform_url("topnews", "https://www.topnews.cn/article/abc#detail") == ""
    assert canonical_platform_url(
        "topnews", "https://www.topnews.cn/article/" + "a" * maximum
    ) == ""


def test_frozen_bundle_loads_contract_from_meipass(monkeypatch, tmp_path: Path) -> None:
    bundled = tmp_path / "contracts" / "selfmedia-success-evidence.json"
    bundled.parent.mkdir()
    bundled.write_text(json.dumps(_CONTRACT), encoding="utf-8")
    monkeypatch.setattr(sys, "_MEIPASS", str(tmp_path), raising=False)
    path, loaded = _load_contract()
    assert path == bundled
    assert loaded["schema"] == "geo/selfmedia-success-evidence@1"


@pytest.mark.parametrize(
    "spec_name", ["geo_pybrowser.spec", "geo_pybrowser_stdio.spec"]
)
def test_pyinstaller_specs_bundle_success_evidence_contract(spec_name: str) -> None:
    spec = (Path(__file__).resolve().parents[1] / spec_name).read_text(encoding="utf-8")
    assert "selfmedia-success-evidence.json" in spec
    assert 'datas.append((_success_evidence_contract, "contracts"))' in spec


@pytest.mark.parametrize(
    "platform_code,rule", _CONTRACT["platforms"].items(), ids=_CONTRACT["platforms"]
)
def test_python_canonical_rules_consume_shared_contract(platform_code: str, rule: dict) -> None:
    assert int(rule["min_token_length"]) >= 3
    for url in rule["valid_urls"]:
        assert canonical_platform_url(platform_code, url), (platform_code, url)
    for url in rule["invalid_urls"]:
        assert canonical_platform_url(platform_code, url) == "", (platform_code, url)
    short = _CONTRACT["too_short_urls"][platform_code]
    assert canonical_platform_url(platform_code, short) == "", (platform_code, short)


@pytest.mark.parametrize(
    "platform_code,url",
    [
        ("toutiao", "https://mp.toutiao.com/profile_v4/graphic/articles"),
        ("csdn", "https://mp.csdn.net/mp_blog/manage/article"),
        ("qiehao", "https://om.qq.com/main/management/articleManage"),
        ("topnews", "https://mp.topnews.cn/#/scriptWrite"),
        ("yidian", "https://mp.yidianzixun.com/#/ArticleManual/original/publish"),
        ("tonghuashun", "https://t.10jqka.com.cn/newcircle/creation/"),
        ("zhihu", "https://zhuanlan.zhihu.com/write"),
    ],
)
def test_editor_and_management_pages_are_never_success_links(
    platform_code: str, url: str
) -> None:
    assert canonical_platform_url(platform_code, url) == ""
    assert stable_success_evidence(platform_code, "published", url) == ("", "")


@pytest.mark.parametrize(
    "platform_code,url",
    [
        ("lieju", "https://www.lieju.com/member/manage?id=98765432"),
        ("topnews", "https://mp.topnews.cn/#/article/detail/local-accepted-1"),
        ("yidian", "https://mp.yidianzixun.com/#/ArticleManual/detail/yd-real-49"),
    ],
)
def test_management_detail_routes_are_not_article_links(
    platform_code: str, url: str
) -> None:
    assert canonical_platform_url(platform_code, url) == ""


@pytest.mark.parametrize(
    "placeholder",
    ["true", "false", "success", "succeeded", "accepted", "ok", True, False],
)
def test_placeholder_ids_never_satisfy_success_contract(placeholder) -> None:
    evidence, canonical = stable_success_evidence("topnews", placeholder, "")
    assert evidence == canonical == ""


@pytest.mark.parametrize(
    "result",
    [
        PublishResult(platform_post_id="response-id-123"),
        PublishResult(url=_ARTICLE_LINKS["yidian"]),
        PublishResult(submission_receipt="publish_api_accepted"),
        PublishResult(submission_receipt="scoped_success_ui"),
        PublishResult(submission_receipt="post_submit_content_list"),
    ],
)
def test_non_navigation_evidence_cannot_confirm_success(result: PublishResult) -> None:
    with pytest.raises(UnknownError, match="页面跳转证据"):
        _normalize_success_evidence("yidian", result)


def test_loaded_article_navigation_normalizes_observed_url_only() -> None:
    result = PublishResult(
        submission_receipt="post_submit_navigation",
        navigation_target_kind="article",
        navigation_page_source="same_tab",
        url=_ARTICLE_LINKS["yidian"],
        platform_post_id="stale-api-id",
    )
    _normalize_success_evidence("yidian", result)
    assert result.platform_post_id == "url:" + _ARTICLE_LINKS["yidian"]
    assert result.url == _ARTICLE_LINKS["yidian"]


def test_url_marker_must_exactly_match_the_supplied_canonical_url() -> None:
    first = "https://www.yidianzixun.com/article/yd-real-111"
    second = "https://www.yidianzixun.com/article/yd-real-222"
    assert stable_success_evidence("yidian", "url:" + first, second) == ("", "")
    result = PublishResult(
        submission_receipt="post_submit_navigation",
        navigation_target_kind="article", navigation_page_source="same_tab",
        platform_post_id="url:" + first, url=second,
    )
    _normalize_success_evidence("yidian", result)
    assert result.platform_post_id == "url:" + second


def test_long_canonical_link_on_navigation_remains_valid() -> None:
    url = "https://www.topnews.cn/article/" + "a" * 180
    result = PublishResult(
        submission_receipt="post_submit_navigation",
        navigation_target_kind="article", navigation_page_source="new_tab",
        url=url, platform_post_id="published",
    )
    _normalize_success_evidence("topnews", result)
    assert result.platform_post_id == "url:" + canonical_platform_url("topnews", url)
    assert result.url == canonical_platform_url("topnews", url)


def test_non_article_navigation_discards_old_id_url_and_preview() -> None:
    result = PublishResult(
        submission_receipt="post_submit_navigation",
        navigation_target_kind="submitted_list", navigation_page_source="same_tab",
        platform_post_id="yd-real-49",
        url=_ARTICLE_LINKS["yidian"],
        preview_url="https://mp.yidianzixun.com/#/ArticleManual/original/publish",
    )
    _normalize_success_evidence("yidian", result)
    assert result.platform_post_id == result.url == result.preview_url == ""


def test_article_navigation_without_article_link_is_unknown() -> None:
    result = PublishResult(
        submission_receipt="post_submit_navigation",
        navigation_target_kind="article", navigation_page_source="same_tab",
        platform_post_id="published", url="",
        preview_url="https://mp.topnews.cn/#/scriptWrite",
    )
    with pytest.raises(UnknownError, match="跳转文章页"):
        _normalize_success_evidence("topnews", result)


def test_tonghuashun_share_url_pid_is_case_sensitive() -> None:
    url = "https://t.10jqka.com.cn/m/post/articleShare/articleshare.html?PID=999&pid=123"
    assert stable_post_id_from_url("tonghuashun", url) == "123"
