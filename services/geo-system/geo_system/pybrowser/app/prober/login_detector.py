"""Read-only rule-driven login detection for desktop and server runtimes.

This module deliberately contains no message input, send, probe, publishing, or
debug-dump capability. Desktop login remains independent of metric execution.
"""

from __future__ import annotations

from urllib.parse import urlsplit

from . import common
from .rule import Rule


_EFFECTIVE_TEXT_HELPER_JS = r"""
        function effectiveText(root) {
            var parts=[], walker=document.createTreeWalker(root, 4);
            while (walker.nextNode()) {
                var textNode=walker.currentNode, raw=String(textNode.nodeValue||'');
                if (!raw.trim()) continue;
                var range=document.createRange();
                range.selectNodeContents(textNode);
                var r=range.getBoundingClientRect();
                var left=Math.max(0,r.left), top=Math.max(0,r.top);
                var right=Math.min(window.innerWidth||document.documentElement.clientWidth,r.right);
                var bottom=Math.min(window.innerHeight||document.documentElement.clientHeight,r.bottom);
                if (r.width<=0 || r.height<=0 || right<=left || bottom<=top) continue;
                var visible=true;
                for (var n=textNode.parentElement;n&&n.nodeType===1;n=n.parentElement) {
                    var cs=getComputedStyle(n), opacity=parseFloat(cs.opacity||'1');
                    if (cs.display==='none' || cs.visibility==='hidden' ||
                        cs.visibility==='collapse' || cs.contentVisibility==='hidden' ||
                        opacity<=0.01 || n.hidden || n.hasAttribute('inert') ||
                        (n.getAttribute('aria-hidden')||'').trim().toLowerCase()==='true') {
                        visible=false; break;
                    }
                    var clips=/(hidden|clip|auto|scroll)/.test(String(cs.overflowX||''))+
                        /(hidden|clip|auto|scroll)/.test(String(cs.overflowY||''));
                    if (clips) {
                        var ar=n.getBoundingClientRect();
                        left=Math.max(left,ar.left); top=Math.max(top,ar.top);
                        right=Math.min(right,ar.right); bottom=Math.min(bottom,ar.bottom);
                        if (right<=left || bottom<=top) { visible=false; break; }
                    }
                }
                if (visible) parts.push(raw);
            }
            return parts.join(' ');
        }
"""


async def _has_visible_text(
    page, texts: list[str], mode: str, min_w: int, min_h: int
) -> bool:
    if not texts:
        return False
    min_w = min_w if min_w > 0 else 1
    min_h = min_h if min_h > 0 else 1
    allow_contains = "true" if mode == "contains" else "false"
    script = (
        "(function(){ try {"
        + common._EFFECTIVE_VISIBILITY_HELPER_JS
        + common._EFFECTIVE_ACTIONABILITY_HELPER_JS
        + _EFFECTIVE_TEXT_HELPER_JS
        + f" var minW={min_w}, minH={min_h}; var allowContains={allow_contains};"
        f" var targets={common._arr(texts)}.map(function(s){{return (s||'').replace(/\\s+/g,'').trim();}});"
        " var nodes=document.querySelectorAll('button, a, [role=\"button\"], [role=\"link\"], input[type=\"button\"], input[type=\"submit\"]');"
        " for(var i=0;i<nodes.length;i++){ var n=nodes[i];"
        "  if(!effectiveVisible(n) || !effectiveActionable(n)) continue;"
        "  if(n.children&&n.children.length>4) continue;"
        "  var raw=(n.tagName==='INPUT')?String(n.value||''):effectiveText(n);"
        "  var t=raw.replace(/\\s+/g,'').trim(); if(!t) continue;"
        "  for(var j=0;j<targets.length;j++){ if(!targets[j]) continue;"
        "   var hit=(t===targets[j])||(allowContains&&t.indexOf(targets[j])>=0&&t.length<targets[j].length+6);"
        "   if(!hit) continue; var r=n.getBoundingClientRect();"
        "   if(r.width>=minW&&r.height>=minH) return true; } }"
        " return false; } catch(e){ return false; } })()"
    )
    return await common.eval_bool(page, script)


async def _has_visible_selector(
    page, selectors: list[str], min_w: int, min_h: int
) -> bool:
    if not selectors:
        return False
    min_w = min_w if min_w > 0 else 1
    min_h = min_h if min_h > 0 else 1
    script = (
        "(function(){ try {"
        + common._EFFECTIVE_VISIBILITY_HELPER_JS
        + f" var minW={min_w}, minH={min_h}; var sels={common._arr(selectors)};"
        " for(var i=0;i<sels.length;i++){ var list;"
        "  try { list=document.querySelectorAll(sels[i]); } catch(e) { continue; }"
        "  for(var j=0;j<list.length;j++){ if(!effectiveVisible(list[j])) continue;"
        "   var r=list[j].getBoundingClientRect();"
        "   if(r.width>=minW&&r.height>=minH) return true; } }"
        " return false; } catch(e){ return false; } })()"
    )
    return await common.eval_bool(page, script)


async def _has_nav_text(page, texts: list[str], min_w: int, min_h: int) -> bool:
    """Read exact text in Yuanbao's top-left navigation, excluding chat history."""
    if not texts:
        return False
    min_w = min_w if min_w > 0 else 1
    min_h = min_h if min_h > 0 else 1
    script = (
        "(function(){ try {"
        + common._EFFECTIVE_VISIBILITY_HELPER_JS
        + f" var targets={common._arr(texts)}.map(function(s){{return (s||'').replace(/\\s+/g,'').trim();}});"
        " var walker=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);"
        " while(walker.nextNode()){"
        "  var node=walker.currentNode, value=(node.nodeValue||'').replace(/\\s+/g,'').trim();"
        "  if(value!=='未登录' && value!=='登录' && value!=='登入') continue;"
        "  var el=node.parentElement;"
        "  if(!el || el.closest('[role=\"dialog\"],[aria-modal=\"true\"],[data-message-id],[class*=\"history\"],[class*=\"recent\"],[class*=\"message\"]')) continue;"
        "  var range=document.createRange(); range.selectNodeContents(node);"
        "  var r=range.getBoundingClientRect();"
        "  var inChrome=(r.top<innerHeight*0.25 || r.bottom>innerHeight*0.8) && (r.left<innerWidth*0.33 || r.right>innerWidth*0.67);"
        "  if(!inChrome || r.width<1 || r.height<1 || !effectiveVisible(el)) continue;"
        "  var hit=document.elementFromPoint(r.left+r.width/2,r.top+r.height/2);"
        "  if(hit && (hit===el || el.contains(hit) || hit.contains(el))) return false;"
        " }"
        " walker=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);"
        " while(walker.nextNode()){"
        "  var node=walker.currentNode, value=(node.nodeValue||'').replace(/\\s+/g,'').trim();"
        "  if(targets.indexOf(value)<0) continue;"
        "  var el=node.parentElement;"
        "  if(!el || el.closest('[role=\"dialog\"],[aria-modal=\"true\"],[data-message-id],[class*=\"history\"],[class*=\"recent\"],[class*=\"message\"]')) continue;"
        "  var range=document.createRange(); range.selectNodeContents(node);"
        "  var r=range.getBoundingClientRect();"
        "  if(r.width<"
        + str(min_w)
        + " || r.height<"
        + str(min_h)
        + " || r.left<0 || r.top<0 || r.left>=Math.min(420,innerWidth*0.4) || r.top>=Math.min(260,innerHeight*0.3)) continue;"
        "  if(!effectiveVisible(el)) continue;"
        "  var hit=document.elementFromPoint(r.left+r.width/2,r.top+r.height/2);"
        "  if(hit && (hit===el || el.contains(hit) || hit.contains(el))) return true;"
        " } return false; } catch(e){ return false; } })()"
    )
    return await common.eval_bool(page, script)


async def _eval_login_rule(page, rule) -> bool:
    kind = rule.kind
    if kind == "no_text":
        return not await _has_visible_text(
            page, rule.texts, "equal", rule.min_width, rule.min_height
        )
    if kind == "has_text":
        return await _has_visible_text(
            page, rule.texts, rule.match or "equal", rule.min_width, rule.min_height
        )
    if kind == "has_nav_text":
        return await _has_nav_text(page, rule.texts, rule.min_width, rule.min_height)
    if kind == "has_visible":
        return await _has_visible_selector(
            page, rule.selectors, rule.min_width, rule.min_height
        )
    if kind == "not_on_url":
        current = await common.current_url(page)
        if not current:
            return True
        try:
            current_path = (urlsplit(current).path or "").lower()
            prefix_path = (urlsplit(rule.url_prefix or "").path or "").lower()
        except (TypeError, ValueError):
            return True
        if not prefix_path:
            return True
        return not current_path.startswith(prefix_path)
    return False


async def _eval_login_check(page, config) -> bool:
    has_dsl = bool(config.all_of or config.any_of)
    if config.all_of:
        for rule in config.all_of:
            if not await _eval_login_rule(page, rule):
                return False
    if config.any_of:
        for rule in config.any_of:
            if await _eval_login_rule(page, rule):
                break
        else:
            return False
    if has_dsl:
        # When both groups are present they are conjunctive: every all_of rule
        # and at least one any_of rule must pass. This matches the shared Go
        # contract instead of silently ignoring any_of after all_of succeeds.
        return True
    if config.js:
        try:
            return await common.eval_bool(page, config.js)
        except Exception:  # noqa: BLE001 page transitions are retried by polling
            return False
    return False


async def detect_logged_in_by_rule(page, rule: Rule) -> bool:
    """Evaluate only explicit, read-only login predicates from a platform rule."""
    config = getattr(rule, "login_check", None)
    if config is not None and not config.is_empty():
        try:
            return await _eval_login_check(page, config)
        except Exception:  # noqa: BLE001 transient renderer state means not yet logged in
            return False
    script = (rule.logged_in_check_js or "").strip()
    if script:
        try:
            return await common.eval_bool(page, script)
        except Exception:  # noqa: BLE001 transient renderer state means not yet logged in
            return False
    return False


async def has_explicit_logged_out_evidence(page, rule: Rule) -> bool:
    """Return true only for a violated explicit negative login predicate.

    A missing positive selector is ambiguous during SPA hydration.  In contrast,
    a visible actionable login control covered by ``no_text`` or a URL covered by
    ``not_on_url`` is direct pre-dispatch evidence that credentials are unusable.
    """
    config = getattr(rule, "login_check", None)
    if config is None or config.is_empty():
        return False
    for predicate in config.all_of:
        if predicate.kind not in ("no_text", "not_on_url"):
            continue
        if predicate.kind == "not_on_url" and not predicate.url_prefix.strip():
            continue
        try:
            if not await _eval_login_rule(page, predicate):
                return True
        except Exception:  # noqa: BLE001 navigation transitions are inconclusive
            continue

    # A failed negative predicate inside any_of is not sufficient while a
    # replacement branch succeeds. Only when the whole alternative group is
    # false may its direct negative evidence classify the account as logged out.
    any_results: list[tuple[object, bool]] = []
    for predicate in config.any_of:
        try:
            result = await _eval_login_rule(page, predicate)
        except Exception:  # noqa: BLE001 navigation transitions are inconclusive
            continue
        if result:
            return False
        any_results.append((predicate, result))
    for predicate, result in any_results:
        if result or predicate.kind not in ("no_text", "not_on_url"):
            continue
        if predicate.kind == "not_on_url" and not predicate.url_prefix.strip():
            continue
        return True
    return False


async def has_visible_login_challenge(page, rule: Rule) -> bool:
    """Passive success veto for visible login, QR, or modal UI.

    This is deliberately separate from logged-out classification: an arbitrary
    visible modal blocks collection until it disappears, but does not by itself
    expire an account. All probes are DOM reads and never focus or click.
    """
    config = getattr(rule, "login_check", None)
    configured_texts: list[str] = []
    if config is not None:
        for predicate in [*config.all_of, *config.any_of]:
            if predicate.kind == "no_text":
                configured_texts.extend(predicate.texts)
    login_texts = list(dict.fromkeys([*configured_texts, "登录", "登入"]))
    if await _has_visible_text(page, login_texts, "equal", 1, 1):
        return True

    challenge_selectors = [
        *list(getattr(rule, "qrcode_selectors", []) or []),
        'dialog[open], [role="dialog"], [aria-modal="true" i]',
    ]
    return await _has_visible_selector(
        page, challenge_selectors, 1, 1
    )
