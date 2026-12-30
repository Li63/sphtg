import pytest

from app.publish_evidence import stable_success_evidence


@pytest.mark.parametrize(
    ("platform", "url", "expected_id", "expected_url"),
    [
        ("toutiao", "https://WWW.TOUTIAO.COM/article/123456", "123456", "https://www.toutiao.com/article/123456"),
        ("csdn", "https://blog.csdn.net/example/article/details/234567", "234567", "https://blog.csdn.net/example/article/details/234567"),
        ("baijiahao", "https://baijiahao.baidu.com/s?z=2&id=345678&a=1", "345678", "https://baijiahao.baidu.com/s?a=1&id=345678&z=2"),
        ("jianshu", "https://www.jianshu.com/p/abcDEF123", "abcDEF123", "https://www.jianshu.com/p/abcDEF123"),
        ("sohu", "https://www.sohu.com/a/456789_100001", "456789_100001", "https://www.sohu.com/a/456789_100001"),
    ],
)
def test_five_platform_success_evidence_matrix(
    platform: str,
    url: str,
    expected_id: str,
    expected_url: str,
) -> None:
    assert stable_success_evidence(platform, "", url) == (expected_id, expected_url)


def test_direct_url_fallback_is_explicit_and_auditable() -> None:
    url = "https://blog.csdn.net/example/article/details/review-token"
    assert stable_success_evidence("csdn", "", url) == ("url:" + url, url)


@pytest.mark.parametrize(
    ("platform", "post_id", "url"),
    [
        ("csdn", "", ""),
        ("csdn", "", "https://evil.test/article/details/123456"),
        ("jianshu", "url:https://www.jianshu.com/p/other", "https://www.jianshu.com/p/abc123"),
    ],
)
def test_empty_unsafe_and_mismatched_evidence_is_rejected(
    platform: str,
    post_id: str,
    url: str,
) -> None:
    assert stable_success_evidence(platform, post_id, url)[0] == ""


def test_stable_id_or_valid_article_url_is_enough() -> None:
    assert stable_success_evidence("csdn", "234567", "") == ("234567", "")
    assert stable_success_evidence("csdn", "234567", "https://blog.csdn.net/manage/article") == ("234567", "")
    assert stable_success_evidence("sohu", "other-id", "https://www.sohu.com/a/456789_100001") == ("other-id", "")
    url = "https://blog.csdn.net/example/article/details/review-token"
    assert stable_success_evidence("csdn", "unbound-id", url) == ("url:" + url, url)
