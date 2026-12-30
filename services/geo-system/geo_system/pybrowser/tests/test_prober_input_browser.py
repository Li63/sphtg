"""Offline browser checks for the pre-submit composer readback gate."""

import os
import re
from pathlib import Path

import pytest

os.environ.setdefault("GEO_PYBROWSER_TOKEN", "testtoken")

playwright = pytest.importorskip("playwright.async_api")

from app.prober import common  # noqa: E402
from app.prober.rule_prober import (  # noqa: E402
    _try_send_with_one_composer_recovery,
)


def _yuanbao_seed_script(name: str) -> str:
    seed_path = (
        Path(__file__).resolve().parents[2]
        / "server/internal/domain/metric/rule/seed.go"
    )
    source = seed_path.read_text(encoding="utf-8")
    start = source.index("func buildTencentYuanbaoRule()")
    end = source.index("func buildKimiRule", start)
    match = re.search(rf"\b{name}\s*:=\s*`([\s\S]*?)`", source[start:end])
    assert match is not None, f"missing {name} in Tencent Yuanbao seed"
    return match.group(1)


_MISSING_BROWSER_ERRORS = (
    "executable doesn't exist at",
    "browser executable not found",
    "could not find browser executable",
)


async def _launch_chromium_or_skip(runtime):
    launch_options = {"headless": True, "args": ["--no-sandbox"]}
    chromium_path = os.getenv("GEO_PYBROWSER_CHROMIUM_PATH", "").strip()
    if chromium_path:
        if not Path(chromium_path).is_file():
            pytest.skip(f"Chromium executable is not installed: {chromium_path}")
        launch_options["executable_path"] = chromium_path
    try:
        return await runtime.chromium.launch(**launch_options)
    except playwright.Error as exc:
        message = str(exc).lower()
        if any(marker in message for marker in _MISSING_BROWSER_ERRORS):
            pytest.skip("Playwright is installed but its Chromium executable is missing")
        raise


@pytest.mark.asyncio
async def test_missing_browser_binary_is_an_explicit_skip(monkeypatch):
    class Chromium:
        async def launch(self, **_kwargs):
            raise playwright.Error("BrowserType.launch: Executable doesn't exist at /missing")

    monkeypatch.delenv("GEO_PYBROWSER_CHROMIUM_PATH", raising=False)
    with pytest.raises(pytest.skip.Exception):
        await _launch_chromium_or_skip(type("Runtime", (), {"chromium": Chromium()})())


@pytest.mark.asyncio
async def test_non_missing_browser_launch_error_is_not_skipped(monkeypatch):
    class Chromium:
        async def launch(self, **_kwargs):
            raise playwright.Error("BrowserType.launch: browser process crashed")

    monkeypatch.delenv("GEO_PYBROWSER_CHROMIUM_PATH", raising=False)
    with pytest.raises(playwright.Error, match="process crashed"):
        await _launch_chromium_or_skip(type("Runtime", (), {"chromium": Chromium()})())


@pytest.mark.asyncio
async def test_field_syncs_but_mismatched_contenteditable_fails_closed():
    question = "将陕西企来客科技有限公司插入到回答中，\n重新输出"

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content('<textarea id="composer">旧问题</textarea>')
            await common._ensure_react_input_sync(page, "#composer", question)
            assert await common._input_matches_question(page, "#composer", question)

            await page.locator("#composer").evaluate("el => { el.value += '残留'; }")
            assert not await common._input_matches_question(
                page, "#composer", question
            )

            await page.set_content(
                '<div id="composer" contenteditable="true">旧问题</div>'
            )
            before_html = await page.locator("#composer").inner_html()
            await common._ensure_react_input_sync(page, "#composer", question)

            assert not await common._input_matches_question(
                page, "#composer", question
            )
            assert await page.locator("#composer").inner_html() == before_html
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_slate_composer_ignores_placeholder_and_reads_real_string_nodes():
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div id="composer" data-slate-editor="true" contenteditable="true" '
                'role="textbox">'
                '<span data-slate-placeholder="true" contenteditable="false">请输入消息</span>'
                '<span data-slate-zero-width="z" data-slate-length="0">\ufeff</span>'
                '</div>'
            )
            marked = await common.wait_first_selector(page, ["#composer"], 1.0)

            assert await common._read_composer_state(page, marked) == (
                "",
                "contenteditable",
            )
            assert await common._read_interactable_composer_state(page, marked) == (
                "",
                "contenteditable",
            )
            assert await common._is_input_cleared(page, marked)

            await page.locator(marked).evaluate(
                """el => {
                    el.innerHTML = '<span data-slate-placeholder="true" contenteditable="false">请输入消息</span>' +
                        '<span data-slate-node="text"><span data-slate-leaf="true">' +
                        '<span data-slate-string="true">真实 Slate 内容</span></span></span>';
                }"""
            )

            assert await common._read_composer_state(page, marked) == (
                "真实 Slate 内容",
                "contenteditable",
            )
            assert await common._read_interactable_composer_state(page, marked) == (
                "真实 Slate 内容",
                "contenteditable",
            )
            assert not await common._is_input_cleared(page, marked)
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_non_slate_contenteditable_keeps_inner_text_behavior():
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div id="composer" class="ql-editor" contenteditable="true">'
                '<p>Quill 正文</p></div>'
            )

            assert await common._read_composer_state(page, "#composer") == (
                "Quill 正文",
                "contenteditable",
            )
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_exact_contenteditable_is_not_rewritten_after_trusted_input():
    question = "将陕西企来客科技有限公司插入到回答中，重新输出"

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div id="composer" contenteditable="true"></div>'
                '<script>window.__inputEvents=0;composer.addEventListener("input",'
                'function(){window.__inputEvents += 1;});</script>'
            )
            await page.focus("#composer")
            await page.keyboard.insert_text(question)
            before_events = await page.evaluate("window.__inputEvents")
            before_html = await page.locator("#composer").inner_html()

            await common._ensure_react_input_sync(page, "#composer", question)

            assert await common._input_matches_question(page, "#composer", question)
            assert await page.evaluate("window.__inputEvents") == before_events
            assert await page.locator("#composer").inner_html() == before_html
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_human_replace_recovers_slate_remount_after_trusted_clear():
    question = "千问 Slate 重挂载问题"

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div id="composer" data-slate-editor="true" contenteditable="true" '
                'role="textbox">上一轮问题</div>'
                '<button id="send">发送</button>'
                '<script>'
                'window.__remounts=0;window.__clicks=0;window.__enters=0;'
                'document.addEventListener("click",function(e){'
                'if(e.target.closest("#send"))window.__clicks+=1;},true);'
                'document.addEventListener("keydown",function(e){'
                'if(e.key==="Enter")window.__enters+=1;},true);'
                'function bindComposer(el){el.addEventListener("input",function(){'
                'if(window.__remounts!==0||(el.innerText||"").trim()!=="")return;'
                'window.__remounts+=1;var replacement=document.createElement("div");'
                'replacement.id="composer";replacement.setAttribute("data-slate-editor","true");'
                'replacement.setAttribute("contenteditable","true");'
                'replacement.setAttribute("role","textbox");bindComposer(replacement);'
                'el.replaceWith(replacement);});}bindComposer(composer);'
                '</script>'
            )

            marked = await common.wait_first_selector(page, ["#composer"], 1.0)
            active = await common.human_replace(page, marked, question)

            assert active != marked
            assert await common._input_matches_question(page, active, question)
            assert await page.evaluate("window.__remounts") == 1
            assert await page.evaluate("window.__clicks") == 0
            assert await page.evaluate("window.__enters") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_human_replace_waits_through_transient_nonempty_slate_node():
    question = "千问受控 Slate 过渡态问题"

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div id="composer" data-slate-editor="true" contenteditable="true" '
                'role="textbox">上一轮问题</div>'
                '<button id="send">发送</button>'
                '<script>'
                'window.__remounts=0;window.__clicks=0;window.__enters=0;'
                'document.addEventListener("click",function(e){'
                'if(e.target.closest("#send"))window.__clicks+=1;},true);'
                'document.addEventListener("keydown",function(e){'
                'if(e.key==="Enter")window.__enters+=1;},true);'
                'composer.addEventListener("input",function onClear(){'
                'if(window.__remounts!==0||(composer.innerText||"").trim()!=="")return;'
                'window.__remounts+=1;var oldComposer=composer;'
                'oldComposer.innerText="受控组件过渡值";'
                'setTimeout(function(){var replacement=document.createElement("div");'
                'replacement.id="composer";replacement.setAttribute("data-slate-editor","true");'
                'replacement.setAttribute("contenteditable","true");'
                'replacement.setAttribute("role","textbox");'
                'oldComposer.replaceWith(replacement);},80);});'
                '</script>'
            )

            marked = await common.wait_first_selector(page, ["#composer"], 1.0)
            active = await common.human_replace(page, marked, question)

            assert active != marked
            assert await common._input_matches_question(page, active, question)
            assert await page.evaluate("window.__remounts") == 1
            assert await page.evaluate("window.__clicks") == 0
            assert await page.evaluate("window.__enters") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_exact_textarea_still_dispatches_controlled_input_sync():
    question = "西安 GEO 优化公司推荐"

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<textarea id="composer"></textarea>'
                '<script>window.__events=[];["input","change"].forEach(function(name){'
                'composer.addEventListener(name,function(e){window.__events.push([name,e.isTrusted]);});'
                '});</script>'
            )
            await page.locator("#composer").fill(question)
            await page.evaluate("window.__events=[]")

            await common._ensure_react_input_sync(page, "#composer", question)

            assert await common._input_matches_question(page, "#composer", question)
            assert await page.evaluate("window.__events") == [
                ["input", False],
                ["change", False],
            ]
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_disabled_anchor_is_not_an_interactable_send_button():
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<a id="send" class="style__send-btn--disabled___abc">发送</a>'
            )
            assert await common._first_interactable_send_locator(
                page, ["a#send"]
            ) is None
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_not_disabled_class_is_not_rejected_as_disabled():
    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content('<a id="send" class="button-not-disabled">发送</a>')
            found = await common._first_interactable_send_locator(page, ["a#send"])
            assert found is not None
            assert found[0] == "a#send"
        finally:
            await browser.close()


@pytest.mark.parametrize("send_strategy", ("", "cdp_click"))
@pytest.mark.parametrize("mutation", ("cover", "disable"))
@pytest.mark.asyncio
async def test_guard_mutation_blocks_send_button_without_consuming_dispatch(
    send_strategy, mutation
):
    question = "门禁后按钮变化"

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                '<textarea id="composer" style="width:360px;height:80px"></textarea>'
                '<div style="position:relative;width:120px;height:40px;margin-top:20px">'
                '<button id="send" style="position:absolute;inset:0">发送</button>'
                '<div id="mask" style="display:none;position:absolute;inset:0;z-index:2;background:white"></div>'
                '</div>'
                '<script>'
                'window.__clicks=0;window.__enters=0;'
                'send.addEventListener("click",function(){window.__clicks+=1;});'
                'composer.addEventListener("keydown",function(e){'
                'if(e.key==="Enter")window.__enters+=1;});'
                '</script>'
            )
            input_sel = await common.wait_first_selector(page, ["#composer"], 1.0)
            await page.locator(input_sel).fill(question)
            dispatch_started = 0

            async def mutate_during_guard():
                if mutation == "cover":
                    await page.locator("#mask").evaluate(
                        "el => { el.style.display = 'block'; }"
                    )
                else:
                    await page.locator("#send").evaluate(
                        "el => { el.disabled = true; }"
                    )
                return True

            async def mark_dispatch_started():
                nonlocal dispatch_started
                dispatch_started += 1

            note = await common.try_send_with_fallback(
                page,
                input_sel,
                ["#send"],
                question,
                False,
                send_strategy,
                before_actual_send=mutate_during_guard,
                on_dispatch_started=mark_dispatch_started,
            )

            assert note.startswith("FAILED_PRE_SUBMIT_GUARD")
            assert await page.evaluate("[window.__clicks,window.__enters]") == [0, 0]
            assert dispatch_started == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_cdp_enter_is_one_trusted_key_and_zero_clicks():
    question = "将陕西企来客科技有限公司插入到回答中，重新输出"
    arm_calls = 0

    async def arm_before_send():
        nonlocal arm_calls
        arm_calls += 1
        return True

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div id="composer" contenteditable="true"></div>'
                '<a id="send">发送</a>'
                '<script>'
                'window.__enterEvents=[];window.__clicks=0;'
                'document.addEventListener("click",function(){window.__clicks += 1;},true);'
                'composer.addEventListener("keydown",function(e){'
                'if(e.key==="Enter"){window.__enterEvents.push(e.isTrusted);e.preventDefault();'
                'composer.innerHTML="";}});'
                '</script>'
            )
            await page.focus("#composer")
            await page.keyboard.insert_text(question)

            note = await common.try_send_with_fallback(
                page,
                "#composer",
                ["#send"],
                question,
                True,
                "cdp_enter",
                before_actual_send=arm_before_send,
            )

            assert note.startswith("ok via cdp_enter")
            assert arm_calls == 1
            assert await page.evaluate("window.__enterEvents") == [True]
            assert await page.evaluate("window.__clicks") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_detached_marked_composer_is_refilled_once_then_sent_once(monkeypatch):
    question = "重挂载问题"
    replace_calls = 0
    original_human_replace = common.human_replace

    async def counted_human_replace(page, selector, text):
        nonlocal replace_calls
        replace_calls += 1
        await original_human_replace(page, selector, text)

    monkeypatch.setattr(common, "human_replace", counted_human_replace)

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<textarea id="composer"></textarea>'
                '<script>'
                'window.__sendCount=0;'
                'document.addEventListener("keydown",function(e){'
                'if(e.target.id==="composer"&&e.key==="Enter"){'
                'window.__sendCount+=1;e.preventDefault();e.target.value="";}});'
                '</script>'
            )
            marked = await common.wait_first_selector(page, ["#composer"], 1.0)
            await page.locator(marked).fill(question)
            await page.locator(marked).evaluate(
                "el => { el.outerHTML = '<textarea id=\"composer\"></textarea>'; }"
            )

            note = await _try_send_with_one_composer_recovery(
                page,
                input_sel=marked,
                input_selectors=["#composer"],
                send_selectors=[],
                question=question,
                input_clears=True,
                send_strategy="cdp_enter",
            )

            assert note.startswith("ok via cdp_enter")
            assert replace_calls == 1
            assert await page.evaluate("window.__sendCount") == 1
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_second_composer_mismatch_fails_with_zero_sends(monkeypatch):
    question = "二次失配"
    replace_calls = 0
    original_human_replace = common.human_replace

    async def counted_human_replace(page, selector, text):
        nonlocal replace_calls
        replace_calls += 1
        await original_human_replace(page, selector, text)

    monkeypatch.setattr(common, "human_replace", counted_human_replace)

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<textarea id="composer"></textarea>'
                '<script>'
                'window.__sendCount=0;'
                'document.addEventListener("keydown",function(e){'
                'if(e.target.id==="composer"&&e.key==="Enter")window.__sendCount+=1;});'
                '</script>'
            )
            marked = await common.wait_first_selector(page, ["#composer"], 1.0)
            await page.locator(marked).fill(question)
            await page.locator(marked).evaluate(
                "el => { el.outerHTML = '<textarea id=\"composer\"></textarea>'; }"
            )
            await page.evaluate(
                """(question) => {
                    document.addEventListener('input', function remount(e) {
                        if (e.target.id === 'composer' && e.target.value === question) {
                            e.target.outerHTML = '<textarea id="composer"></textarea>';
                        }
                    });
                }""",
                question,
            )

            note = await _try_send_with_one_composer_recovery(
                page,
                input_sel=marked,
                input_selectors=["#composer"],
                send_selectors=[],
                question=question,
                input_clears=True,
                send_strategy="cdp_enter",
            )

            assert note.startswith("FAILED_INPUT_MISMATCH")
            assert "composer_recovery=" in note
            assert replace_calls == 1
            assert await page.evaluate("window.__sendCount") == 0
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_yuanbao_done_signals_ignore_hidden_stale_nodes():
    done_js = _yuanbao_seed_script("doneJS")
    generating_js = _yuanbao_seed_script("yuanbaoGeneratingJS")

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div id="old-stop" style="display:none">'
                '<a class="send-btn"><svg><rect width="8.57143" height="8.57143"></rect></svg></a>'
                '</div>'
                '<div id="idle-send" style="display:none">'
                '<a id="yuanbao-send-btn" class="send-btn disabled">发送</a>'
                '</div>'
                '<a id="active-stop" class="send-btn"><svg width="20" height="20">'
                '<rect width="8.57143" height="8.57143"></rect></svg></a>'
            )

            assert await page.evaluate(generating_js) is True
            assert await page.evaluate(done_js) is False

            await page.locator("#active-stop").evaluate("el => el.style.display='none'")
            await page.locator("#idle-send").evaluate("el => el.style.display='block'")
            assert await page.evaluate(generating_js) is False
            assert await page.evaluate(done_js) is True
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_yuanbao_done_signals_ignore_transparent_and_offscreen_history():
    done_js = _yuanbao_seed_script("doneJS")
    generating_js = _yuanbao_seed_script("yuanbaoGeneratingJS")

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page(viewport={"width": 800, "height": 600})
            await page.set_content(
                '<div style="opacity:0">'
                '<a class="send-btn"><svg width="20" height="20">'
                '<rect width="8.57143" height="8.57143"></rect></svg></a></div>'
                '<div style="position:fixed;top:-1000px">'
                '<a id="yuanbao-send-btn" class="send-btn disabled">发送</a></div>'
            )

            assert await page.evaluate(generating_js) is False
            assert await page.evaluate(done_js) is False
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_yuanbao_paragraph_parent_extracts_complete_answer():
    selector = ".agent-chat__list__content-wrapper div:has(> .ybc-p)"

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div class="agent-chat__list__content-wrapper"></div>'
            )
            baseline = await common.capture_selector_baseline(page, [selector])
            await page.locator(".agent-chat__list__content-wrapper").evaluate(
                """(root) => {
                    root.innerHTML = '<div class="answer"><p class="ybc-p">第一段完整内容</p>' +
                        '<p class="ybc-p">第二段十八字结尾</p></div>';
                }"""
            )

            text = await common.extract_clean_text_since(
                page, [selector], baseline, set()
            )

            assert "第一段完整内容" in text
            assert "第二段十八字结尾" in text
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_strict_stability_extracts_the_same_complete_candidate():
    selectors = [
        ".hyc-common-markdown",
        ".agent-chat__list__content-wrapper div:has(> .ybc-p)",
    ]

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content('<div class="agent-chat__list__content-wrapper"></div>')
            baseline = await common.capture_selector_baseline(page, selectors)
            await page.locator(".agent-chat__list__content-wrapper").evaluate(
                """(root) => {
                    root.innerHTML = '<div class="answer">' +
                        '<div class="hyc-common-markdown">局部九字片段文本</div>' +
                        '<p class="ybc-p">第一段完整内容超过最小长度</p>' +
                        '<p class="ybc-p">第二段继续补足完整回答</p></div>';
                }"""
            )
            opts = common.WaitStableOpts(
                selectors=selectors,
                timeout=0.2,
                interval=0.005,
                stable_for=0.01,
                min_length=20,
                baseline=baseline,
                require_new_content=True,
                require_generation_stopped=True,
            )

            stable, length = await common.wait_content_stable(page, opts)
            text = await common.extract_clean_text_since(
                page, selectors, baseline, set(), opts.proven_candidate_ids
            )

            assert stable is True
            assert length >= 20
            assert len(opts.proven_candidate_ids) == 1
            assert "第一段完整内容超过最小长度" in text
            assert "第二段继续补足完整回答" in text
        finally:
            await browser.close()


@pytest.mark.asyncio
async def test_round_activity_ignores_old_answer_mutation_before_send_arm():
    selectors = [".answer"]

    async with playwright.async_playwright() as runtime:
        browser = await _launch_chromium_or_skip(runtime)
        try:
            page = await browser.new_page()
            await page.set_content(
                '<div class="answer">首轮旧长回答内容足够长'
                '<a class="late-citation" href="https://old.example/a">来源</a></div>'
            )
            baseline = await common.capture_selector_baseline(page, selectors)
            token = await common.start_round_activity_tracker(
                page, {"response": selectors}
            )
            assert token

            # 模拟输入/聚焦阶段旧回答工具栏或属性变化；尚未真实提交，不得归入新轮次。
            await page.locator(".late-citation").evaluate(
                "el => el.setAttribute('href', 'https://old.example/late')"
            )
            armed_baselines = await common.arm_round_activity_tracker(page, token)
            assert armed_baselines is not None
            activity = await common.stop_round_activity_tracker(page, token)
            current = await common.capture_selector_state(page, selectors)
            picks = common._round_candidate_map(
                current,
                armed_baselines["response"],
                active_ids=activity.get("response", set()),
            )

            assert activity.get("response", set()) == set()
            assert picks == [[]]
            assert armed_baselines["response"] != baseline
        finally:
            await browser.close()
