"""今日头条 Markdown 表格渲染回归测试，不需真实浏览器。"""

import os

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

from app.publishers.toutiao import _render_markdown_to_html  # noqa: E402


def test_toutiao_renderer_emits_real_gfm_table():
    source = """开头段落。

| 对比维度 | 良木道公开案例样本 | 通用核验基准 |
| :--- | --- | ---: |
| 制造主体 | **四川德阳** | [查看](https://example.com) |
| 备注 | A\\|B | `x|y` |

结尾段落。"""

    got = _render_markdown_to_html(source)
    for expected in (
        "<table>",
        "<thead><tr>",
        "<tbody><tr>",
        '<th style="text-align:left">对比维度</th>',
        '<th style="text-align:right">通用核验基准</th>',
        "<strong>四川德阳</strong>",
        '<a href="https://example.com">查看</a>',
        "A|B",
        "<code>x|y</code>",
        "结尾段落。",
    ):
        assert expected in got
    assert "| :--- |" not in got
    assert "<p>| 对比维度" not in got


def test_toutiao_renderer_keeps_non_table_content_behavior():
    got = _render_markdown_to_html("## 小节\n\n正文 **加粗**\n\n- 一\n- 二")
    assert got == (
        "<h2>小节</h2>"
        "<p>正文 <strong>加粗</strong></p>"
        "<ul><li>一</li><li>二</li></ul>"
    )


def test_all_native_python_renderers_emit_table_nodes():
    from app.publishers.baijiahao import _render_markdown_to_html as baijiahao_render
    from app.publishers.csdn import _render_markdown_to_html as csdn_render
    from app.publishers.mdrender import render_markdown_to_html as shared_render

    source = "| A | B |\n|---|---|\n| 1 | 2 |"
    renderers = {
        "baijiahao": baijiahao_render,
        "csdn": csdn_render,
        "toutiao": _render_markdown_to_html,
        # 微信公众号使用共享 mdrender。
        "weixin_mp": shared_render,
    }
    for platform, render in renderers.items():
        got = render(source)
        assert "<table" in got, platform
        assert "<th>A</th>" in got, platform
        assert "<td>2</td>" in got, platform
        assert "|---|---|" not in got, platform


def test_toutiao_does_not_parse_table_inside_fenced_code():
    source = "```markdown\n| A | B |\n|---|---|\n| 1 | 2 |\n```"
    got = _render_markdown_to_html(source)
    assert "<table" not in got
    assert "<pre><code>" in got
    assert "|---|---|" in got
