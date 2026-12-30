"""抖音(creator.douyin.com / 抖音创作者中心)图文 publisher(真站校准 2026-06-28)。

平台形态(真站实测,viewer 登录 account 27):
  - 登录态:sessionid/sessionid_ss/sid_tt/sid_guard/uid_tt/ttwid + passport_* 等(字节体系)。
    已登录 = creator.douyin.com/creator-micro/home。
  - 创作者中心「新的创作」给两条图文路:
    ① 发布文章(default-tab=5):点「我要发文」进 /creator-micro/content/post/article?...media_type=article
       —— 文章标题(≤30,input.semi-input)+ 文章摘要(≤30,可选)+ 文章正文(TipTap ProseMirror,≤8000)
       + 文章头图(可选,有/无,上传图片或AI生成)。**最贴合本系统生成的长文文章**。
    ② 发布图文(default-tab=3):点「上传图文」→ 图片优先笔记(图片必需,标题+描述+话题)。
  - 反爬强(字节滑块/指纹);本服务靠常驻指纹 + viewer 登录态 cookie。

当前实现:**两路径均已真站校准 + 真发实证**(2026-06-28,account 27):
  - _publish_article:create_v2 status_code:0、item_id=7656313451597319434(已发布);
  - _publish_imagetext:已发布(作品管理确证)。两路径同 _click_publish_and_extract(create_v2 判成败)。
铁律:dry_run 把标题/摘要/正文/封面填好,**停在「发布」前绝不真发**;真发只点一次、以提交 API 响应判成败;
内容填充 fail-closed(选择器未命中即 raise,绝不真发空内容)。
"""

from __future__ import annotations

import asyncio
import base64
import contextlib
import hashlib
import json
import re
import unicodedata
from dataclasses import replace
from datetime import datetime, timezone
from pathlib import PurePath
from typing import TYPE_CHECKING
from urllib.parse import unquote_plus, urlsplit

from .. import imageutil
from ..errors import (
    ContentRejectedError,
    FormatRepairExhaustedError,
    LoginRequiredError,
    PlatformDownError,
    UnknownError,
)
from ..logging import get_logger
from ..publish_evidence import stable_success_evidence
from ..publish_protocol import SUBMIT_STATE_FINAL_STARTED
from ..schemas import Account, Article, PublishOpts, PublishResult
from ..portal_markdown import render_publish_body_html
from . import browserkit as bk
from . import formkit as fk
from .healthcheck import check_authenticated_shell
from . import mdrender
from . import registry
from .base import OnStep
from .scaffold import ScaffoldPublisher

if TYPE_CHECKING:
    from playwright.async_api import Page

_log = get_logger("publishers.douyin")

_HOME_URL = "https://creator.douyin.com/creator-micro/home"
_AUTH_COOKIE_NAMES = {"sessionid", "sessionid_ss", "sid_tt"}
_ARTICLE_ENTRY_URL = "https://creator.douyin.com/creator-micro/content/upload?default-tab=5"
_IMAGETEXT_ENTRY_URL = "https://creator.douyin.com/creator-micro/content/upload?default-tab=3"
DESKTOP_EDITOR_RULE = {
    "douyin_article": {
        "hosts": ("creator.douyin.com",),
        "paths": ("/creator-micro/content/post/article",),
        "title": ("input.semi-input[placeholder*='文章标题']",),
        "body": (".tiptap.ProseMirror[contenteditable='true']",),
        "final": ("button:has-text('发布')",),
        "final_labels": ("发布",),
        "blocked_final_labels": ("发布文章", "确认发布", "立即发布"),
        "blocked_final": ("button:has-text('发布文章')", "button:has-text('确认发布')"),
    },
    "douyin": {
        "hosts": ("creator.douyin.com",),
        "paths": ("/creator-micro/content/upload",),
        "title": ("input[placeholder*='标题']", "input.semi-input[placeholder*='标题']"),
        "body": (".editor-kit-container [contenteditable='true'][data-placeholder*='描述']",),
        "entry": ("input[data-geo-imagetext-upload='1']",),
        "final": ("button:has-text('发布')",),
        "final_labels": ("发布",),
        "blocked_final_labels": ("发布图文", "发布作品", "确认发布", "立即发布"),
        "blocked_final": ("button:has-text('发布图文')", "button:has-text('发布作品')"),
    },
}

# 文章编辑器选择器(Semi Design + TipTap)。
_ART_TITLE_SEL = "input[data-geo-article-title='1']"
_ART_SUMMARY_SEL = "input[data-geo-article-summary='1']"
_ARTICLE_BODY_SELECTORS = (
    ".tiptap.ProseMirror[contenteditable='true']",
    ".ProseMirror[contenteditable='true']",
)
_ARTICLE_BODY_MARKER = "data-geo-douyin-article-body"
_IMAGETEXT_BODY_SELECTORS = (
    ".editor-kit-container [contenteditable='true'][data-placeholder*='描述']",
    ".editor-kit-container [contenteditable='true'][data-placeholder*='正文']",
    ".editor-kit-container [contenteditable='true'][aria-label*='描述']",
    ".editor-kit-container [contenteditable='true'][role='textbox']",
    "textarea[placeholder*='描述']",
    "textarea[placeholder*='正文']",
)
_IMAGETEXT_BODY_MARKER = "data-geo-douyin-imagetext-body"
_IMAGETEXT_MEDIA_MARKER = "data-geo-douyin-imagetext-media"
_IMAGETEXT_UPLOAD_SEL = "input[data-geo-imagetext-upload='1']"

_DOUYIN_MANAGE_SUBMISSION_STATE_JS = r"""(expectedTitle)=>{
    const normalize=(value)=>(value||'').normalize('NFKC').replace(/\s+/gu,' ').trim();
    const expected=normalize(expectedTitle);
    const visible=(element)=>{
        if(!element||!element.isConnected)return false;
        const style=getComputedStyle(element);
        if(style.display==='none'||style.visibility==='hidden'||style.opacity==='0')return false;
        const rect=element.getBoundingClientRect();
        return rect.width>0&&rect.height>0;
    };
    const stripInteractive=(element)=>{
        const clone=element.cloneNode(true);
        for(const ctrl of clone.querySelectorAll('button,[role="button"],[class*="action"],[class*="operate"],[class*="menu"],[class*="tool"]')){
            ctrl.remove();
        }
        return clone;
    };
    const exactMatchHeading=(element)=>{
        if(!expected||!element)return false;
        const raw=normalize(element.innerText||element.textContent||'');
        if(raw===expected)return true;
        const cleaned=stripInteractive(element);
        return normalize(cleaned.textContent||'')===expected;
    };
    if(document.readyState!=='complete')return {ready:false,blocked:false,matched:false};
    const visibleText=normalize(document.body&&document.body.innerText||'');
    const login=['扫码登录','手机号登录','验证码登录','登录后继续']
        .some((text)=>visibleText.includes(text));
    const challenge=['请完成安全验证','拖动滑块','验证后继续']
        .some((text)=>visibleText.includes(text));
    if(login||challenge)return {ready:true,blocked:true,matched:false};

    // 真站作品卡标题类名带构建 hash，例如 creator-work-card__heading-Q3lDeQ。
    for(const heading of document.querySelectorAll('[class*="creator-work-card__heading"]')){
        if(!visible(heading))continue;
        if(exactMatchHeading(heading)){
            return {ready:true,blocked:false,matched:true,source:'heading'};
        }
    }

    // 类名漂移时只回退到可见作品卡内的标题节点，且仍要求 NFKC 精确相等。
    const cardSelectors=[
        '[class*="creator-work-card"]',
        '[class*="work-card"]',
        '[class*="content-list"] [class*="item"]',
        '[class*="manage"] [class*="item"]',
        'main [role="listitem"]',
        'main article',
    ];
    const cards=new Set();
    for(const selector of cardSelectors){
        for(const element of document.querySelectorAll(selector))cards.add(element);
    }
    for(const card of cards){
        if(!visible(card))continue;
        const titleNodes=card.querySelectorAll('h1,h2,h3,h4,[class*="heading"],[class*="title"]');
        for(const node of titleNodes){
            if(visible(node)&&exactMatchHeading(node)){
                return {ready:true,blocked:false,matched:true,source:'list-block'};
            }
        }
    }
    return {ready:true,blocked:false,matched:false};
}"""

# 标题/摘要(Semi 受控 input):原生 value setter + input/change。
_FILL_INPUT_JS = r"""(args)=>{const el=document.querySelector(args[0]); if(!el)return '__noel__'; const proto=Object.getPrototypeOf(el); const d=Object.getOwnPropertyDescriptor(proto,'value'); const set=d&&d.set; el.focus(); if(set)set.call(el,args[1]); else el.value=args[1]; el.dispatchEvent(new Event('input',{bubbles:true})); el.dispatchEvent(new Event('change',{bubbles:true})); return el.value||'';}"""
# 正文 TipTap ProseMirror。
_CLEAR_BODY_JS = r"""(sel)=>{
    const e=document.querySelector(sel);if(!e)return false;
    try{
        const active=document.activeElement;
        if(active&&active!==e&&e.contains(active)&&typeof active.blur==='function')active.blur();
        e.focus();
        try{
            const editor=e.editor;
            if(editor&&editor.commands&&typeof editor.commands.clearContent==='function')
                editor.commands.clearContent(true);
        }catch(x){}
        const selectEditor=()=>{
            const selection=getSelection(),range=document.createRange();
            range.selectNodeContents(e);selection.removeAllRanges();selection.addRange(range);
        };
        try{selectEditor();document.execCommand('selectAll',false,null);document.execCommand('delete',false,null);}catch(x){}
        // ProseMirror atom nodes are contenteditable=false and can survive both
        // selectAll/delete paths. Remove only Douyin's image atoms and their
        // cursor widgets, then notify the editor of the deletion.
        for(const node of e.querySelectorAll('.react-renderer.node-image,.node-image,[data-type="image-widget"]'))
            node.remove();
        for(const image of e.querySelectorAll('img')){
            const atom=image.closest('.react-renderer.node-image,.node-image');
            if(atom)atom.remove();else image.remove();
        }
        for(const caption of e.querySelectorAll('[class*="imageDescription"] textarea,.node-image textarea'))
            caption.remove();
        try{selectEditor();document.execCommand('selectAll',false,null);document.execCommand('delete',false,null);}catch(x){}
        e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContentBackward'}));
        e.dispatchEvent(new Event('change',{bubbles:true}));
        return true;
    }catch(x){return false;}
}"""
_BODY_CLEAR_STATE_JS = r"""(sel)=>{
    const e=document.querySelector(sel);if(!e)return {found:false};
    const text=(e.innerText||e.textContent||'').replace(/[\u200b\u200c\u200d\ufeff\s]/g,'');
    return {
        found:true,
        text_length:text.length,
        image_count:e.querySelectorAll('img').length,
        node_image_count:e.querySelectorAll('.node-image').length,
        image_widget_count:e.querySelectorAll('[data-type="image-widget"]').length,
        caption_count:e.querySelectorAll('[class*="imageDescription"] textarea,.node-image textarea').length,
    };
}"""
_PROSEMIRROR_MODEL_WRITE_JS = r"""(args)=>{
    const [sel,html]=args,el=document.querySelector(sel);
    if(!el)return false;
    // Douyin exposes the TipTap instance on the DOM node as `editor`.
    // Its commands parse HTML into the actual ProseMirror document.
    try{
        const editor=el.editor;
        if(editor&&editor.commands&&typeof editor.commands.setContent==='function')
            return editor.commands.setContent(html,{emitUpdate:true})!==false;
    }catch(e){return false;}
    let view=null;
    try{view=el.pmViewDesc&&el.pmViewDesc.view;}catch(e){}
    if(!view){
        for(const key of Object.getOwnPropertyNames(el)){
            try{const v=el[key];if(v&&v.state&&v.dispatch&&v.state.schema){view=v;break;}}catch(e){}
        }
    }
    if(!view)return false;
    try{
        const parser=view.someProp&&(view.someProp('clipboardParser')||view.someProp('domParser'));
        if(!parser||(!parser.parseSlice&&!parser.parse))return false;
        const box=document.createElement('div');box.innerHTML=html;
        const slice=parser.parseSlice?parser.parseSlice(box):parser.parse(box).slice(0);
        view.dispatch(view.state.tr.replaceSelection(slice).scrollIntoView());
        view.focus();return true;
    }catch(e){return false;}
}"""
_INSERT_BODY_HTML_JS = r"""(args)=>{const [sel,html]=args,e=document.querySelector(sel);if(!e)return false;e.focus();const s=getSelection(),r=document.createRange();r.selectNodeContents(e);r.collapse(false);s.removeAllRanges();s.addRange(r);try{return document.execCommand('insertHTML',false,html)===true;}catch(x){return false;}}"""
_DOUYIN_ARTICLE_CANONICAL_HTML_JS = r"""(sel)=>{
    const editor=document.querySelector(sel);if(!editor)return '';
    const copy=editor.cloneNode(true);
    // Douyin decorates each image with an editor-only "编辑图片" control.
    for(const container of copy.querySelectorAll('[class*="imageContainer"]')){
        if(!container.querySelector('img'))continue;
        for(const leaf of container.querySelectorAll('*')){
            if(!leaf.children.length&&(leaf.textContent||'').trim()==='编辑图片')leaf.remove();
        }
    }
    // TipTap wraps list-item text in <p> and appends empty cursor blocks.
    for(const paragraph of copy.querySelectorAll('li > p'))
        paragraph.replaceWith(...paragraph.childNodes);
    for(const paragraph of copy.querySelectorAll('p')){
        if(paragraph.querySelector('br.ProseMirror-trailingBreak')&&
            !(paragraph.textContent||'').replace(/[\u200b\u200c\u200d\ufeff]/g,'').trim()&&
            !paragraph.querySelector('img'))paragraph.remove();
    }
    return copy.innerHTML;
}"""
_ARTICLE_PASTE_VERIFY_TIMEOUT = 3.0
_ARTICLE_PASTE_VERIFY_INTERVAL = 0.2


def _body_clear_state_is_empty(state: object) -> bool:
    if not isinstance(state, dict) or state.get("found") is not True:
        return False
    return all(
        state.get(field) == 0
        for field in (
            "text_length",
            "image_count",
            "node_image_count",
            "image_widget_count",
            "caption_count",
        )
    )


def _article_structure_mismatch_reason(
    expected: bk.StructureSummary, actual: bk.StructureSummary
) -> str:
    """Return one reviewed readback stage without retaining article content."""
    if (
        actual.text_length != expected.text_length
        or actual.text_fingerprint != expected.text_fingerprint
    ):
        return "readback.douyin_article.text_mismatch"
    if (
        actual.image != expected.image
        or actual.image_order_fingerprint != expected.image_order_fingerprint
        or actual.image_anchor_fingerprint != expected.image_anchor_fingerprint
    ):
        return "readback.douyin_article.image_mismatch"
    if (
        actual.heading != expected.heading
        or actual.heading_level_fingerprint != expected.heading_level_fingerprint
        or actual.heading_fingerprint != expected.heading_fingerprint
    ):
        return "readback.douyin_article.heading_mismatch"
    if (
        actual.paragraph != expected.paragraph
        or actual.paragraph_fingerprint != expected.paragraph_fingerprint
    ):
        return "readback.douyin_article.paragraph_mismatch"
    if (
        actual.list_item != expected.list_item
        or actual.list_fingerprint != expected.list_fingerprint
    ):
        return "readback.douyin_article.list_mismatch"
    if actual.bold != expected.bold or actual.bold_fingerprint != expected.bold_fingerprint:
        return "readback.douyin_article.bold_mismatch"
    return "readback.douyin_article.structure_mismatch"


_ARTICLE_MODE_JS = r"""()=>{
    const visible=e=>!!e&&e.offsetParent!==null;
    document.querySelectorAll("input[data-geo-article-title='1']").forEach(e=>e.removeAttribute('data-geo-article-title'));
    document.querySelectorAll("input[data-geo-article-summary='1']").forEach(e=>e.removeAttribute('data-geo-article-summary'));
    const title=[...document.querySelectorAll("input.semi-input[placeholder*='文章标题']")].find(visible);
    const body=[...document.querySelectorAll(".tiptap.ProseMirror,.ProseMirror[contenteditable='true']")].find(visible);
    if(!(title&&body&&body.getAttribute('contenteditable')!=='false'))return false;
    title.setAttribute('data-geo-article-title','1');
    const summary=[...document.querySelectorAll("input.semi-input[placeholder*='摘要']")].find(visible);
    if(summary)summary.setAttribute('data-geo-article-summary','1');
    return true;
}"""
_ARTICLE_COVER_STATE_JS = r"""()=>{
    const title=[...document.querySelectorAll('span')].find(e=>
        (e.textContent||'').trim()==='封面设置'&&e.className?.includes('title-content'));
    const section=title?.parentElement?.parentElement?.parentElement;
    if(!section)return {ok:false,reason:'cover-section-missing'};
    const imgs=[...section.querySelectorAll('img')].filter(im=>{
        const src=im.currentSrc||im.src||'';
        return /^https?:\/\//.test(src)&&/(tos|byteimg|p\d+-|douyin|snssdk)/i.test(src);
    });
    if(imgs.length!==1)return {ok:false,reason:'cover-image-count',count:imgs.length};
    return {ok:imgs[0].naturalWidth>0,reason:'cover-image',url:imgs[0].currentSrc||imgs[0].src};
}"""
_MARK_IMAGETEXT_UPLOAD_JS = r"""()=>{
    document.querySelectorAll("input[data-geo-imagetext-upload='1']").forEach(e=>e.removeAttribute('data-geo-imagetext-upload'));
    const articleTitle=/media_type=article|\/article(?:[/?#]|$)/i.test(location.href)||
        [...document.querySelectorAll("input.semi-input[placeholder*='文章标题']")]
        .some(e=>e.offsetParent!==null);
    if(articleTitle)return {ok:false,reason:'article-mode'};
    const inputs=[...document.querySelectorAll("input[type='file']")].filter(e=>{
        if(e.disabled||!e.isConnected)return false;
        const accept=(e.getAttribute('accept')||'').toLowerCase();
        return accept.includes('image')&&!accept.includes('video');
    });
    if(!inputs.length)return {ok:false,reason:'no-image-input'};
    const scored=inputs.map((e,index)=>{
        const context=((e.parentElement&&e.parentElement.textContent)||'').slice(0,120);
        let score=0;
        if(e.multiple)score+=100;
        if(e.offsetParent!==null)score+=20;
        if(/上传图文|上传图片|添加图片/.test(context))score+=30;
        if(/封面|头图/.test(context))score-=50;
        return {e,index,score};
    }).sort((a,b)=>b.score-a.score||a.index-b.index);
    const best=scored[0];
    if(!best||(!best.e.multiple&&best.score<30))return {ok:false,reason:'cover-input-only'};
    best.e.setAttribute('data-geo-imagetext-upload','1');
    return {ok:true,multiple:!!best.e.multiple,score:best.score};
}"""
_PASTE_IMG_JS = r"""(args)=>{
    const sel=args[0],b64=args[1],mime=args[2],name=args[3];
    const el=document.querySelector(sel); if(!el)return false;
    const arr=Uint8Array.from(atob(b64),c=>c.charCodeAt(0));
    const f=new File([arr],name,{type:mime}); const dt=new DataTransfer(); dt.items.add(f);
    const ev=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true});
    try{Object.defineProperty(ev,'clipboardData',{value:dt});}catch(e){}
    el.focus(); el.dispatchEvent(ev); return true;
}"""
_MARK_SEEN_JS = r"""(sel)=>{const e=document.querySelector(sel); if(!e)return false; e.querySelectorAll('img').forEach(im=>im.setAttribute('data-geo-seen','1')); return true;}"""
_READ_NEW_IMG_JS = r"""(sel)=>{const e=document.querySelector(sel); if(!e)return ''; const im=[...e.querySelectorAll('img:not([data-geo-seen])')].find(x=>{const s=x.src||''; return /^https?:/.test(s)&&!s.startsWith('blob:')&&!s.startsWith('data:');}); return im?(im.src||''):'';}"""

# 上传探针只读已校准上传 input 所属的媒体容器，不统计页面其他 img。
_CALIBRATE_IMAGETEXT_MEDIA_JS = r"""()=>{
    const marker='data-geo-douyin-imagetext-media';
    const input=document.querySelector("input[data-geo-imagetext-upload='1']");
    if(!input||!input.isConnected)return {ok:false,reason:'upload-input-missing'};
    const marked=[...document.querySelectorAll('['+marker+']')].filter(e=>e.isConnected&&e.contains(input));
    if(marked.length===1)return {ok:true,reused:true};
    document.querySelectorAll('['+marker+']').forEach(e=>e.removeAttribute(marker));
    const candidates=[];let node=input.parentElement;
    for(let depth=0;node&&depth<8&&node!==document.body&&node!==document.documentElement;depth++,node=node.parentElement){
        const text=(node.textContent||'').slice(0,240),cls=String(node.className||'');
        const semantic=/上传图文|上传图片|添加图片|图文|image|upload|material/i.test(text+' '+cls);
        if(semantic&&node.querySelectorAll("input[type='file']").length===1)candidates.push({node,depth});
    }
    if(!candidates.length)return {ok:false,reason:'media-container-missing'};
    candidates.sort((a,b)=>a.depth-b.depth)[0].node.setAttribute(marker,'1');
    return {ok:true};
}"""
# Uploading an image moves Douyin from /content/upload to /content/post/image.
# That SPA transition removes the file input and the marker above. On the post
# editor, use the smallest gallery that declares the exact number of added
# images; never fall back to the unrelated cover or right-side preview images.
_CALIBRATE_POST_IMAGETEXT_MEDIA_JS = r"""()=>{
    if(!/\/creator-micro\/content\/post\/image(?:[/?#]|$)/i.test(location.pathname))
        return {ok:false,reason:'not-post-editor'};
    if([...document.querySelectorAll("input.semi-input[placeholder*='文章标题']")]
        .some(e=>e.offsetParent!==null))return {ok:false,reason:'article-mode'};
    const marker='data-geo-douyin-imagetext-media';
    const media=im=>{const s=im.currentSrc||im.src||'';
        return /^https?:\/\//.test(s)&&/(tos|byteimg|p\d+-|douyin|snssdk)/i.test(s);};
    const candidates=[...document.querySelectorAll('div')].filter(e=>
        e.offsetParent!==null&&/已添加\s*\d+\s*张图片/.test(e.textContent||'')&&
        [...e.querySelectorAll('img')].some(media));
    const leaves=candidates.filter(e=>!candidates.some(other=>other!==e&&e.contains(other)));
    if(leaves.length!==1)return {ok:false,reason:'gallery-ambiguous',count:leaves.length};
    const root=leaves[0],match=(root.textContent||'').match(/已添加\s*(\d+)\s*张图片/);
    const expected=match?+match[1]:0;
    const images=[...root.querySelectorAll('img')].filter(media);
    if(expected<1||images.length!==expected)
        return {ok:false,reason:'gallery-count-mismatch',expected,actual:images.length};
    document.querySelectorAll('['+marker+']').forEach(e=>e.removeAttribute(marker));
    root.setAttribute(marker,'1');
    return {ok:true,mode:'post-editor',count:images.length};
}"""
_IMG_UPLOAD_DONE_JS = r"""()=>{
    const root=document.querySelector("[data-geo-douyin-imagetext-media='1']");
    if(!root)return {state:'invalid',reason:'media-container-missing',sequence:[]};
    const nodes=[...root.querySelectorAll('div,span')];
    const cancel=nodes.find(e=>e.offsetParent!==null&&/取消上传/.test(e.textContent||''));
    if(cancel){
        const m=(cancel.textContent||'').match(/(\d+)\s*\/\s*(\d+)/);
        return {state:'uploading',done:m?+m[1]:0,total:m?+m[2]:0,sequence:[]};
    }
    const seen=new Set(),sequence=[];
    root.querySelectorAll('img').forEach(im=>{
        const url=im.currentSrc||im.src||'';
        if(!/^https?:\/\//.test(url)||!/(tos|byteimg|p\d+-|douyin|snssdk)/i.test(url))return;
        const explicit=['data-id','data-key','data-uri','data-resource-id','data-material-id']
            .map(k=>im.getAttribute(k)||'').find(Boolean)||'';
        let canonical='';try{const u=new URL(url);canonical=u.origin+u.pathname;}catch(e){}
        const stableId=explicit||canonical;
        if(!stableId||seen.has(stableId))return;
        seen.add(stableId);sequence.push({stable_id:stableId,url});
    });
    return {state:'done',resolved:sequence.length,sequence};
}"""

# 图文编辑器可能恢复上次草稿的图片。只点击带明确「删除/移除」语义的图片卡片控件，
# 不猜测无文案 SVG；无法证明旧图已清空时由 Python 侧 fail-closed。
_RESET_IMAGETEXT_IMAGES_JS = r"""()=>{
    const container=document.querySelector("[data-geo-douyin-imagetext-media='1']");
    if(!container)return {ok:false,before:-1,clicked:0,reason:'media-container-missing'};
    const isMedia=im=>{const s=im.currentSrc||im.src||'';return /^https?:\/\//.test(s)&&/(tos|byteimg|p\d+-|douyin|snssdk)/i.test(s);};
    const images=[...container.querySelectorAll('img')].filter(isMedia);
    let clicked=0;
    for(const im of images){
        let root=im;
        for(let i=0;i<7&&root&&container.contains(root);i++){
            const controls=[...root.querySelectorAll('button,[role=button],[aria-label],[title]')];
            const del=controls.find(e=>/删除|移除|remove|delete/i.test(((e.textContent||'')+' '+(e.getAttribute('aria-label')||'')+' '+(e.getAttribute('title')||'')).trim()));
            if(del){try{del.click();clicked++;}catch(e){}break;}
            if(root===container)break;
            root=root.parentElement;
        }
    }
    const input=document.querySelector("input[data-geo-imagetext-upload='1']");
    if(input){try{input.value='';}catch(e){}}
    return {ok:true,before:images.length,clicked};
}"""

_IMAGETEXT_DESC_SEL = f'[{_IMAGETEXT_BODY_MARKER}="1"]'
_CLEAR_IMAGETEXT_TEXT_JS = r"""(sel)=>{const e=document.querySelector(sel);if(!e)return false;e.focus();if(e.tagName==='TEXTAREA'){const p=Object.getPrototypeOf(e),d=Object.getOwnPropertyDescriptor(p,'value');if(d&&d.set)d.set.call(e,'');else e.value='';}else{try{document.execCommand('selectAll',false,null);document.execCommand('delete',false,null);}catch(x){e.textContent='';}}e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'deleteContentBackward'}));e.dispatchEvent(new Event('change',{bubbles:true}));return true;}"""
_SET_IMAGETEXT_TEXT_JS = r"""(args)=>{const e=document.querySelector(args[0]);if(!e)return false;e.focus();if(e.tagName==='TEXTAREA'){const p=Object.getPrototypeOf(e),d=Object.getOwnPropertyDescriptor(p,'value');if(d&&d.set)d.set.call(e,args[1]);else e.value=args[1];}else{e.textContent=args[1];}e.dispatchEvent(new InputEvent('input',{bubbles:true,inputType:'insertText',data:args[1]}));e.dispatchEvent(new Event('change',{bubbles:true}));return true;}"""
_PASTE_IMAGETEXT_TEXT_JS = r"""(args)=>{const e=document.querySelector(args[0]);if(!e)return false;e.focus();const dt=new DataTransfer();dt.setData('text/plain',args[1]);const ev=new ClipboardEvent('paste',{bubbles:true,cancelable:true,clipboardData:dt});try{Object.defineProperty(ev,'clipboardData',{value:dt});}catch(x){}e.dispatchEvent(ev);return true;}"""
_INSERT_IMAGETEXT_TEXT_JS = r"""(args)=>{const e=document.querySelector(args[0]);if(!e)return false;e.focus();try{return document.execCommand('insertText',false,args[1])===true;}catch(x){return false;}}"""

# 真实发布端点(真站实测):图文/文章都走 POST /web/api/media/aweme/create_v2/。
# ⚠ 绝不能宽松匹配 challengesug?source=challenge_create(话题联想)或 aweme/draft(草稿自动保存),
# 否则会把话题联想/草稿当成发布成功(假阳)。只认明确的 create_vN 路径。
_PUBLISH_API_RE = re.compile(r"/web/api/media/aweme/create_v\d+/?$", re.I)


def _is_create_v2_response_url(value: str) -> bool:
    try:
        parsed = urlsplit(value or "")
    except ValueError:
        return False
    return (
        parsed.scheme == "https"
        and parsed.netloc.lower() == "creator.douyin.com"
        and parsed.path.rstrip("/") == "/web/api/media/aweme/create_v2"
    )


def _is_final_publish_response(response) -> bool:
    """判断响应是否属于最终发布写请求，而不是同路径读取或后台保存。"""

    request = getattr(response, "request", None)
    method = str(getattr(request, "method", "") or "").upper()
    if method != "POST":
        return False
    url = str(getattr(response, "url", "") or "")
    try:
        parsed = urlsplit(url)
    except ValueError:
        return False
    if (
        parsed.scheme != "https"
        or parsed.hostname != "creator.douyin.com"
        or not _PUBLISH_API_RE.fullmatch(parsed.path)
    ):
        return False
    query = parsed.query
    payload = unquote_plus(
        query + " " + str(getattr(request, "post_data", "") or "")
    ).lower()
    action_key = r"(?:action|method|operation|op|command|cmd|type)"
    assignment = rf"{action_key}[\"']?\s*[:=]\s*[\"']?"
    if re.search(
        assignment + r"(?:draft|save[_-]?draft|autosave|upload|material)\b",
        payload,
    ):
        return False
    # create_vN 本身是平台明确的最终创建 action；若载荷另带 action，则只接受
    # publish/create/submit，防止同一路径将来复用给后台动作。
    action = re.search(assignment + r"([a-z0-9_.-]+)", payload)
    if action is not None:
        return bool(re.search(r"(?:publish|create|submit|release)", action.group(1)))
    return True


class DouyinPublisher(ScaffoldPublisher):
    """抖音 publisher;一个类两种模式,按 code 注册成两个独立平台:
    douyin=发布图文(图片优先),douyin_article=发布文章(长文)。"""

    editor_url = _HOME_URL

    async def classify_post_submit_navigation(
        self, page: "Page", article: Article
    ) -> str | None:
        direct = await bk.classify_loaded_article_page(
            page, article.title or "", self.code
        )
        if direct is not None:
            return direct

        # The management-list receipt is causal evidence only for the exact
        # editor tab that dispatched this attempt's verified final click.
        if (
            page is not self._final_submit_source_page
            or not self._final_submit_source_was_editor
            or not self._post_submit_api_accepted
            or not _valid_post_submit_item_id(self._post_submit_item_id, self.code)
        ):
            return None
        try:
            parsed = urlsplit(str(getattr(page, "url", "") or ""))
        except ValueError:
            return None
        if (
            parsed.scheme != "https"
            or parsed.netloc.lower() != "creator.douyin.com"
            or parsed.path.rstrip("/") != "/creator-micro/content/manage"
        ):
            return None

        limit = 30 if self._mode == "article" else 55
        submitted = _normalized_submission_title(self._submitted_title)
        if not submitted:
            submitted = _normalized_submission_title(
                (article.title or "").strip()[:limit]
            )
        if not submitted:
            return None
        state = await bk.eval_script(
            page,
            None,
            default=None,
            _arg=submitted,
            _func=_DOUYIN_MANAGE_SUBMISSION_STATE_JS,
            timeout=2.0,
        )
        if (
            isinstance(state, dict)
            and state.get("ready") is True
            and state.get("blocked") is False
            and state.get("matched") is True
        ):
            return "submitted_list"
        return None

    def __init__(self, mode: str = "imagetext") -> None:
        normalized = (mode or "").strip().lower()
        if normalized in {"article", "douyin_article"}:
            self._mode = "article"
        elif normalized in {"imagetext", "douyin"}:
            self._mode = "imagetext"
        else:
            raise ValueError(f"unsupported Douyin publish mode: {mode!r}")
        self.code = "douyin_article" if self._mode == "article" else "douyin"
        self.name = "抖音文章" if self._mode == "article" else "抖音图文"
        self._log = get_logger(f"publishers.{self.code}")
        self._imagetext_media_mapping: tuple[tuple[str, str], ...] = ()
        self._body_write_result: bk.BodyWriteResult | None = None
        self._final_submit_source_page: object | None = None
        self._final_submit_source_was_editor = False
        self._submitted_title = ""
        self._post_submit_api_accepted = False
        self._post_submit_item_id = ""

    def desktop_editor_url(self, account: Account) -> str:
        return _ARTICLE_ENTRY_URL if self._mode == "article" else _IMAGETEXT_ENTRY_URL

    async def publish(
        self, page: "Page", account: Account, article: Article,
        opts: PublishOpts, on_step: "OnStep | None" = None,
    ) -> PublishResult:
        if opts.desktop_execution:
            raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")
        return await super().publish(page, account, article, opts, on_step)

    async def desktop_prepare_editor(self, page: "Page", account: Account) -> None:
        raise PlatformDownError("桌面真实浏览器输入尚未完成，已在打开编辑器前停止")

    @staticmethod
    def _media_identity_sequence(state: object) -> tuple[str, ...] | None:
        """Return an unambiguous, ordered identity sequence from the calibrated container."""
        if not isinstance(state, dict) or state.get("state") != "done":
            return None
        raw = state.get("sequence")
        if not isinstance(raw, list):
            return None
        identities: list[str] = []
        for item in raw:
            if not isinstance(item, dict):
                return None
            identity = str(item.get("stable_id") or "").strip()
            url = str(item.get("url") or "").strip()
            if not identity or not re.match(r"^https?://", url, re.I):
                return None
            identities.append(identity)
        if len(set(identities)) != len(identities):
            return None
        return tuple(identities)

    async def _calibrate_imagetext_media(self, page: "Page") -> None:
        post_probe = await bk.eval_script(
            page, None, default=None, _arg=None, _func=_CALIBRATE_POST_IMAGETEXT_MEDIA_JS,
        )
        if isinstance(post_probe, dict) and post_probe.get("ok"):
            return
        if isinstance(post_probe, dict) and post_probe.get("reason") != "not-post-editor":
            raise PlatformDownError(
                "抖音图文发布页图片列表无法唯一校准，已阻止发布",
                detail=f"probe={post_probe}",
            )
        upload_probe = await bk.eval_script(
            page, None, default=None, _arg=None, _func=_MARK_IMAGETEXT_UPLOAD_JS,
        )
        if not isinstance(upload_probe, dict) or not upload_probe.get("ok"):
            reason = upload_probe.get("reason") if isinstance(upload_probe, dict) else "invalid-result"
            raise PlatformDownError(
                "抖音图文无法重新校准图片上传控件，已阻止发布",
                detail=f"reason={reason}",
            )
        result = await bk.eval_script(
            page, None, default=None, _arg=None, _func=_CALIBRATE_IMAGETEXT_MEDIA_JS,
        )
        if not isinstance(result, dict) or not result.get("ok"):
            reason = result.get("reason") if isinstance(result, dict) else "invalid-result"
            raise PlatformDownError(
                "抖音图文无法唯一校准本次上传媒体容器，已阻止发布",
                detail=f"reason={reason}",
            )

    async def _read_imagetext_media_sequence(self, page: "Page") -> tuple[str, ...] | None:
        state = await bk.eval_script(
            page, None, default=None, _arg=None, _func=_IMG_UPLOAD_DONE_JS,
        )
        return self._media_identity_sequence(state)

    async def _validate_imagetext_media(self, page: "Page") -> None:
        if not self._imagetext_media_mapping:
            raise PlatformDownError("抖音图文缺少本次上传图片身份映射，已阻止发布")
        await self._calibrate_imagetext_media(page)
        actual = await self._read_imagetext_media_sequence(page)
        expected = tuple(identity for _, identity in self._imagetext_media_mapping)
        if actual is None or actual != expected:
            raise PlatformDownError(
                "抖音图文图片身份或顺序不一致，疑似旧草稿、未知图片或重排，已阻止发布",
                detail=f"expected={expected!r}, actual={actual!r}",
            )

    async def check_health(self, page: "Page", account: Account) -> bool:
        """Verify the creator console without opening either publishing path."""
        return await check_authenticated_shell(
            page,
            url=_HOME_URL,
            platform_name=self.name,
            auth_cookie_names=_AUTH_COOKIE_NAMES,
            login_url_markers=("/login", "passport", "signin"),
            login_texts=("扫码登录", "手机号登录", "验证码登录", "登录后继续"),
            shell_selectors=(
                "[class*='creator-layout']",
                "[class*='side-menu']",
                "[class*='home-page']",
            ),
            shell_texts=("新的创作", "作品管理", "数据中心", "创作中心"),
            challenge_texts=("请完成安全验证", "拖动滑块", "验证后继续"),
        )

    async def open_editor(self, page: "Page", account: Account, article: Article | None) -> None:
        """先到创作者中心首页确认登录(入口导航在各路径方法里按模式做,因 open_editor 拿不到 opts)。"""
        if getattr(page, "_geo_desktop_editor_prepared", False):
            return
        try:
            await page.goto(_HOME_URL, wait_until="commit", timeout=30000)
        except Exception as exc:  # noqa: BLE001
            raise PlatformDownError("打开抖音创作者中心失败", detail=str(exc)) from exc
        try:
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(3)
        if "/login" in (page.url or "") or "passport" in (page.url or ""):
            raise LoginRequiredError("抖音登录态失效(被重定向到登录页)")

    async def do_publish(
        self,
        page: "Page",
        account: Account,
        article: Article,
        opts: PublishOpts,
        on_step: "OnStep | None",
    ) -> PublishResult:
        self._imagetext_media_mapping = ()
        self._body_write_result = None
        self._final_submit_source_page = None
        self._final_submit_source_was_editor = False
        self._submitted_title = ""
        self._post_submit_api_accepted = False
        self._post_submit_item_id = ""
        # 发布形态只由已注册的平台 code 决定。普通内容 category 不能把
        # douyin 图文任务切进文章编辑器，反之亦然。
        if self._mode == "article":
            return await self._publish_article(page, account, article, opts, on_step)
        return await self._publish_imagetext(page, account, article, opts, on_step)

    # ── 发布文章 ─────────────────────────────────────────────────────────────
    async def _publish_article(
        self, page: "Page", account: Account, article: Article, opts: PublishOpts, on_step: "OnStep | None"
    ) -> PublishResult:
        # 0) 进文章入口 → 点「我要发文」→ 等标题框。
        await self._step(on_step, "进文章编辑器")
        if not getattr(page, "_geo_desktop_editor_prepared", False):
            await self._open_article_editor(page)

        # 1) 标题(≤30)。
        await self._step(on_step, "填标题")
        title = (article.title or "").strip()[:30]
        got = await bk.eval_script(page, None, default="", _arg=[_ART_TITLE_SEL, title], _func=_FILL_INPUT_JS)
        if got == "__noel__":
            raise PlatformDownError("抖音文章标题框未找到")
        if isinstance(got, str) and got.strip():
            self._submitted_title = got.strip()

        # 2) 摘要(≤30,可选)。
        summary = (article.summary or "").strip()[:30]
        if summary and await bk.has_element(page, "css", _ART_SUMMARY_SEL, "", 3.0):
            await self._step(on_step, "填摘要")
            await bk.eval_script(page, None, default="", _arg=[_ART_SUMMARY_SEL, summary], _func=_FILL_INPUT_JS)

        # 3) 正文 + 内嵌图(TipTap ProseMirror)。
        await self._step(on_step, "填正文+内嵌图")
        await self._fill_body(page, article)

        # 4) 文章头图(可选):有封面则上传,否则用「无文章头图」。
        if article.cover_local_path:
            await self._step(on_step, "传文章头图")
            await self._upload_cover(page, article.cover_local_path)

        # 5) AI 声明(best-effort;抖音文章「头图-AI生成」是AI配图≠内容声明,须避开)。
        await self.maybe_declare_ai(page, opts, on_step)

        # 上传封面/声明等后续交互可能触发页面切换；最终提交前再次确认仍是文章编辑器。
        if not await self._is_article_editor(page):
            raise PlatformDownError("抖音文章模式错误或编辑器已失效，已在最终提交前中止")

        # 6) dry_run:停在发布前。
        if opts.dry_run:
            await self._step(on_step, "dry-run:校验发布按钮")
            if not await self._has_publish_btn(page):
                raise PlatformDownError("dry-run 未找到「发布」按钮")
            return PublishResult(platform_post_id="dry-run")

        # 真发:订阅提交 API 响应作权威成败信号;只点一次发布。
        return await self._click_publish_and_extract(page, on_step, body_mode="article")

    async def _open_article_editor(self, page: "Page") -> None:
        """进「发布文章」入口 → 真实 click「我要发文」→ 等标题框就绪。"""
        try:
            await page.goto(_ARTICLE_ENTRY_URL, wait_until="commit", timeout=30000)
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(3)
        for mk in (
            lambda: page.get_by_role("button", name="我要发文", exact=True).first.click(timeout=6000),
            lambda: page.get_by_text("我要发文", exact=True).first.click(timeout=4000),
        ):
            try:
                await mk()
                break
            except Exception:  # noqa: BLE001
                continue
        await asyncio.sleep(3)
        await self._dismiss_tour(page)
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 20.0
        while loop.time() < deadline:
            if await self._is_article_editor(page):
                return
            await asyncio.sleep(0.5)
        raise PlatformDownError("抖音文章模式错误或编辑器(标题/正文)未就绪")

    async def _is_article_editor(self, page: "Page") -> bool:
        return bool(await bk.eval_script(
            page, None, default=False, _arg=None, _func=_ARTICLE_MODE_JS,
        ))

    async def _dismiss_tour(self, page: "Page") -> None:
        """关 shepherd.js 新手引导浮层——其遮罩(.shepherd-modal-overlay-container)会拦截选择封面/发布等点击。

        先真实 click 引导按钮(文案多变:我知道了/知道了/跳过/完成/下一步/开始使用),最多 5 步;
        无论是否点到,最后都 DOM 强制移除残留遮罩/引导节点(对齐 smzdm/baijiahao/netease 兜底:
        按钮文案不符或多步时,光靠点按钮关不干净,遮罩残留会让后续真实 click 全部落空)。"""
        texts = ["我知道了", "知道了", "我知道啦", "跳过", "下一步", "完成", "开始使用"]
        for _ in range(5):
            done = False
            for t in texts:
                try:
                    await page.get_by_role("button", name=t, exact=True).first.click(timeout=1200)
                    done = True
                    break
                except Exception:  # noqa: BLE001
                    continue
            if not done:
                break
            await asyncio.sleep(0.5)
        # DOM 兜底:强制隐藏 shepherd 遮罩与引导卡片(防残留遮罩拦截点击)。
        await bk.eval_script(
            page, None, default=None, _arg=None,
            _func=r"""()=>{document.querySelectorAll('.shepherd-modal-overlay-container,.shepherd-element,.shepherd-modal-is-visible,[class*=shepherd-overlay]').forEach(e=>{try{e.style.display='none';e.style.pointerEvents='none';}catch(x){}});}""",
        )

    async def _fill_body(self, page: "Page", article: Article) -> None:
        editor = await fk.resolve_body_editor(
            page,
            _ARTICLE_BODY_SELECTORS,
            timeout=20.0,
            marker=_ARTICLE_BODY_MARKER,
        )
        if editor is None:
            raise PlatformDownError("抖音文章正文(TipTap)未找到")
        self._body_write_result = None
        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            raise FormatRepairExhaustedError("抖音文章正文为空，无法执行格式修复")
        # Complete the image side effect once before the executor can consider
        # another text strategy. All strategy renders must remain pure.
        html = await render_publish_body_html(page, md)
        html = await self._upload_and_rewrite_images(
            editor, html, article.inline_images or {}
        )
        prepared_html = mdrender.apply_inline_style(html)
        last_actual_structure: bk.StructureSummary | None = None
        last_mismatch_reason = "structure_mismatch"
        model_available = bool(await bk.eval_script(
            editor.root, None, default=False, _arg=editor.selector,
            _func="""(sel)=>{const el=document.querySelector(sel);return !!(el?.editor?.commands?.setContent||el?.pmViewDesc?.view)}""",
        ))

        def render(source: str) -> str:
            if source != md:
                raise ValueError("抖音文章正文来源已变化")
            return prepared_html

        async def model_write(html: str) -> bool:
            return bool(
                await bk.eval_script(
                    editor.root,
                    None,
                    default=False,
                    _func=_PROSEMIRROR_MODEL_WRITE_JS,
                    _arg=[editor.selector, html],
                )
            )

        async def paste_write(html: str) -> bool:
            nonlocal last_actual_structure, last_mismatch_reason
            if not await bk.synthetic_paste_html(editor.root, editor.selector, html):
                return False
            expected = bk.summarize_html_structure(html)
            loop = asyncio.get_event_loop()
            deadline = loop.time() + _ARTICLE_PASTE_VERIFY_TIMEOUT
            while True:
                actual_html = await bk.eval_script(
                    editor.root, None, default="", _arg=editor.selector,
                    _func=_DOUYIN_ARTICLE_CANONICAL_HTML_JS,
                )
                actual = bk.summarize_html_structure(str(actual_html or ""))
                last_actual_structure = actual
                last_mismatch_reason = _article_structure_mismatch_reason(
                    expected, actual
                )
                if bk.format_structure_preserved(expected, actual, "rich"):
                    return True
                remaining = deadline - loop.time()
                if remaining <= 0:
                    return False
                await asyncio.sleep(min(_ARTICLE_PASTE_VERIFY_INTERVAL, remaining))

        async def insert_write(html: str) -> bool:
            return bool(
                await bk.eval_script(
                    editor.root,
                    None,
                    default=False,
                    _func=_INSERT_BODY_HTML_JS,
                    _arg=[editor.selector, html],
                )
            )

        clear_failure: PlatformDownError | None = None

        async def clear_body() -> None:
            nonlocal clear_failure
            if clear_failure is not None:
                raise clear_failure
            try:
                await self._clear_body(editor)
            except PlatformDownError as exc:
                clear_failure = exc
                raise

        strategies = []
        if model_available:
            strategies.append(bk.BodyWriteStrategy(
                "prosemirror_transaction", render, clear_body, model_write,
            ))
        strategies.extend((
            bk.BodyWriteStrategy(
                "html_only_paste", render, clear_body, paste_write,
            ),
            bk.BodyWriteStrategy(
                "insert_html", render, clear_body, insert_write,
            ),
        ))
        result = await bk.execute_body_write_repair(
            authoritative_source=md,
            capability="rich",
            strategies=tuple(strategies),
        )
        if clear_failure is not None:
            raise clear_failure
        if not result.dispatched:
            actual_structure = last_actual_structure or result.actual_structure
            text_coverage = (
                bk.text_coverage(result.expected_structure, actual_structure)
                if last_actual_structure is not None
                else result.text_coverage
            )
            detail = result.reason
            failure_stage = result.failure_stage
            if last_actual_structure is not None:
                detail = f"{result.reason}:{last_mismatch_reason}"
                failure_stage = last_mismatch_reason
            raise FormatRepairExhaustedError(
                "抖音文章正文写入未确认，已在最终提交前中止",
                detail=detail,
                format_validation={
                    "strategy": result.strategy,
                    "capability": result.capability,
                    "expected_structure": result.expected_structure,
                    "actual_structure": actual_structure,
                    "text_coverage": text_coverage,
                    "format_preserved": result.format_preserved,
                    "draft_reloaded": result.draft_reloaded,
                    "reason": result.reason,
                    "failure_stage": failure_stage,
                },
            )
        self._body_write_result = result


    async def _clear_body(self, editor: fk.DetectedEditor) -> None:
        for _ in range(5):
            await self._keyboard_clear_body(editor)
            await bk.eval_script(
                editor.root,
                None,
                default=False,
                _func=_CLEAR_BODY_JS,
                _arg=editor.selector,
            )
            await asyncio.sleep(0.2)
            state = await bk.eval_script(
                editor.root,
                None,
                default=None,
                _func=_BODY_CLEAR_STATE_JS,
                _arg=editor.selector,
            )
            if _body_clear_state_is_empty(state):
                return
        raise PlatformDownError("抖音文章正文编辑器无法清空，已阻止写入")

    async def _keyboard_clear_body(self, editor: fk.DetectedEditor) -> None:
        """Best-effort native clear; the JS probe remains the fail-closed gate."""
        locator = getattr(editor, "locator", None)
        if not callable(getattr(locator, "press", None)):
            root_locator = getattr(editor.root, "locator", None)
            if callable(root_locator):
                try:
                    locator = root_locator(editor.selector)
                except Exception:  # noqa: BLE001
                    locator = None
        if locator is not None:
            try:
                focus = getattr(locator, "focus", None)
                if callable(focus):
                    await focus(timeout=1000)
                press = getattr(locator, "press", None)
                if callable(press):
                    await press("ControlOrMeta+A", timeout=1000)
                    await press("Backspace", timeout=1000)
                    return
            except Exception:  # noqa: BLE001 - JS deletion remains available
                pass
        keyboard = getattr(editor.root, "keyboard", None)
        press = getattr(keyboard, "press", None)
        if callable(press):
            try:
                await press("ControlOrMeta+A")
                await press("Backspace")
            except Exception:  # noqa: BLE001 - JS deletion remains available
                pass


    async def _upload_and_rewrite_images(
        self, editor: fk.DetectedEditor, html: str, inline: dict[str, str]
    ) -> str:
        def local_for(m: "re.Match") -> str:
            sm = _IMG_SRC_RE.search(m.group(0))
            if not sm or not sm.group(1):
                raise PlatformDownError("抖音文章正文图片缺少有效来源，已阻止不完整发布")
            local = _resolve_inline_local(sm.group(1), inline)
            if not local:
                raise PlatformDownError("抖音文章正文图片缺少本地文件映射，已阻止不完整发布")
            return local

        for image_tag in _HTML_IMG_TAG_RE.finditer(html):
            local_for(image_tag)

        async def _repl(m: "re.Match") -> str:
            local = local_for(m)
            url = await self._upload_inline(editor, local)
            if not url:
                raise UnknownError("抖音文章正文图片上传结果不明，已阻止不完整发布")
            return '<img src="' + mdrender.escape_html(url) + '" />'

        return await _async_sub(_HTML_IMG_TAG_RE, _repl, html)

    async def _upload_inline(
        self, editor: fk.DetectedEditor, local_path: str
    ) -> str:
        try:
            data = open(local_path, "rb").read()
        except OSError:
            return ""
        b64 = base64.b64encode(data).decode("ascii")
        mime = _mime_from_ext(local_path)
        name = PurePath(local_path).name
        await bk.eval_script(
            editor.root,
            None,
            default=False,
            _func=_MARK_SEEN_JS,
            _arg=editor.selector,
        )
        try:
            await editor.root.evaluate(
                _PASTE_IMG_JS, [editor.selector, b64, mime, name]
            )
        except Exception:  # noqa: BLE001
            return ""
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 30.0
        while loop.time() < deadline:
            url = await bk.eval_script(
                editor.root,
                None,
                default="",
                _func=_READ_NEW_IMG_JS,
                _arg=editor.selector,
            )
            if isinstance(url, str) and url.startswith("http"):
                return url
            await asyncio.sleep(0.6)
        return ""

    async def _upload_cover(self, page: "Page", cover_path: str) -> None:
        """文章封面设置(**必填 红星**,≠右侧可选「文章头图」):点「点击上传封面图」触发原生文件选择器,
        `expect_file_chooser` 接住 set_files 上传本地封面(cover_local_path),弹「编辑封面」裁剪框后点「完成」。
        回退:直接对隐藏 input[type=file] SetFiles。封面必填,没传上发布会被平台拦(诚实报 ContentRejectedError)。
        前置:_dismiss_tour 关 shepherd 遮罩,否则点击被拦。"""
        trace = bk.current_pre_submit_trace()
        if trace:
            trace.stage = "cover_media"
        # 先关引导浮层(其遮罩会拦截点击),再滚到封面设置区。
        await self._dismiss_tour(page)
        previous = await bk.eval_script(
            page, None, default=None, _arg=None, _func=_ARTICLE_COVER_STATE_JS,
        )
        previous_path = urlsplit(str(previous.get("url") or "")).path if isinstance(previous, dict) else ""
        try:
            await page.get_by_text("封面设置", exact=True).first.scroll_into_view_if_needed(timeout=4000)
        except Exception:  # noqa: BLE001
            pass
        set_ok = False
        # 优先:expect_file_chooser 接「点击上传封面图」触发的原生文件选择器(byte 用隐藏 input)。
        if cover_path:
            try:
                async with page.expect_file_chooser(timeout=6000) as fc_info:
                    await page.get_by_text("点击上传封面图", exact=True).first.click(timeout=5000)
                fc = await fc_info.value
                await fc.set_files(cover_path)
                set_ok = True
            except Exception as exc:  # noqa: BLE001
                _log.warning("抖音封面 filechooser 未触发", extra={"fields": {"err": str(exc)}})
            # 回退:直接找隐藏 input[type=file] SetFiles(无需点击)。
            if not set_ok:
                sel = "input[type='file'][accept*='image'], input[type='file']"
                if await bk.has_element(page, "css", sel, "", 4.0):
                    try:
                        await bk.set_files_on_input(page, sel, cover_path)
                        set_ok = True
                    except Exception as exc:  # noqa: BLE001
                        _log.warning("抖音封面 SetFiles 失败", extra={"fields": {"err": str(exc)}})
        if not set_ok:
            raise PlatformDownError("抖音文章必填封面未能选择，已阻止发布")
        # 裁剪/确认收尾:代理网络下图片上传与「编辑封面」弹窗渲染可能超过 3 秒，
        # 因此在确认轮询窗口内持续检测并点击可见且可用的「完成/确定」按钮，直到新封面图确认生效。
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 30.0
        last_confirm_click = -1.0
        while loop.time() < deadline:
            current = await bk.eval_script(
                page, None, default=None, _arg=None, _func=_ARTICLE_COVER_STATE_JS,
            )
            if isinstance(current, dict) and current.get("ok"):
                current_path = urlsplit(str(current.get("url") or "")).path
                if current_path and current_path != previous_path:
                    return
            now = loop.time()
            if last_confirm_click < 0 or (now - last_confirm_click) >= 1.5:
                clicked = await self._click_cover_confirm_button(page)
                if clicked:
                    last_confirm_click = loop.time()
                    await asyncio.sleep(0.8)
                    continue
            await asyncio.sleep(0.5)
        raise PlatformDownError("抖音文章封面上传后未能确认新图片，已阻止发布")

    async def _click_cover_confirm_button(self, page: "Page") -> bool:
        """Click an enabled, visible cover-crop confirmation button if present."""
        for label in ("完成", "确定", "确认", "下一步", "保存"):
            try:
                btn = page.get_by_role("button", name=label, exact=True).first
                if await btn.is_visible(timeout=300) and await btn.is_enabled(timeout=300):
                    await btn.click(timeout=1500)
                    return True
            except Exception:  # noqa: BLE001
                continue
        return False

    async def _click_publish_and_extract(
        self,
        page: "Page",
        on_step: "OnStep | None",
        *,
        body_mode: str,
        imagetext_selector: str = "",
        imagetext_expected: str = "",
    ) -> PublishResult:
        box: dict = {"armed": False}
        eligible_requests: set[int] = set()

        def _on_request(request) -> None:
            # A response that arrives after the click may belong to an older
            # in-flight request. Only requests born after arming are eligible.
            if box.get("armed"):
                eligible_requests.add(id(request))

        async def _capture(resp) -> None:
            if (
                box.get("done")
                or not box.get("armed")
                or id(getattr(resp, "request", None)) not in eligible_requests
                or not _is_final_publish_response(resp)
            ):
                return
            box["status"] = resp.status
            box["url_api"] = resp.url
            try:
                box["body"] = await resp.text()
            except Exception:  # noqa: BLE001
                box["body"] = ""
            box["done"] = True

        def _on_resp(resp) -> None:
            if (
                box.get("armed")
                and not box.get("done")
                and id(getattr(resp, "request", None)) in eligible_requests
                and _is_final_publish_response(resp)
            ):
                asyncio.ensure_future(_capture(resp))

        page.on("request", _on_request)
        page.on("response", _on_resp)
        try:
            await self._dismiss_tour(page)  # 引导浮层遮罩会拦截「发布」点击
            # 在写入持久化检查点前解析并确认唯一按钮；检查点后绝不换选择器或二次点击。
            publish_buttons = page.get_by_role("button", name="发布", exact=True)
            if await publish_buttons.count() != 1:
                raise PlatformDownError("抖音未找到唯一可见的「发布」按钮")
            publish_button = publish_buttons.first
            try:
                await publish_button.wait_for(state="visible", timeout=6000)
            except Exception as exc:  # noqa: BLE001
                raise PlatformDownError("抖音未找到唯一可见的「发布」按钮") from exc
            # 确认当前仍是对应的发布模式，然后持久化最终提交检查点。
            if body_mode == "article":
                if self._mode != "article" or not await self._is_article_editor(page):
                    raise PlatformDownError("抖音文章模式错误或编辑器已失效，已在最终提交前中止")
            elif body_mode == "imagetext":
                if (
                    self._mode != "imagetext"
                    or not imagetext_selector
                    or not imagetext_expected.strip()
                ):
                    raise PlatformDownError("抖音图文模式缺少编辑器选择器，已在最终提交前中止")
            else:
                raise PlatformDownError("抖音发布模式未知，已在最终提交前中止")
            if on_step is None:
                raise PlatformDownError("缺少最终提交检查点回调，已阻止真实发布")
            await on_step("提交抖音最终发布", SUBMIT_STATE_FINAL_STARTED)
            # 监听器可以提前安装以免丢失快速响应，但只有 checkpoint 已持久化且
            # 即将派发唯一 final click 时才 armed；此前到达的后台响应一律忽略。
            box["armed"] = True
            try:
                self._final_submit_source_page = page
                self._final_submit_source_was_editor = True
                bk.note_final_publish_click(page)
                await publish_button.click(timeout=6000)
                bk.note_final_publish_click_completed(page)
            except Exception as exc:  # noqa: BLE001 点击是否送达不可证明，必须锁成 unknown
                raise UnknownError("抖音最终发布点击结果无法确认，禁止再次点击") from exc
            loop = asyncio.get_event_loop()
            deadline = loop.time() + 25.0
            while loop.time() < deadline and not box.get("done"):
                await asyncio.sleep(0.5)
        finally:
            try:
                page.remove_listener("request", _on_request)
            except Exception:  # noqa: BLE001
                pass
            try:
                page.remove_listener("response", _on_resp)
            except Exception:  # noqa: BLE001
                pass

        _log.info("抖音发布响应", extra={"fields": {"status": box.get("status")}})
        if not box.get("done"):
            raise UnknownError("抖音最终提交后未收到 API 回执，请人工核验，禁止自动重试")
        body = box.get("body") or ""
        # 最终点击后，传输失败、网关错误、空响应、schema 漂移都不能证明平台明确拒绝，
        # 必须保持 unknown；只有可解析的业务拒绝码才归 content_rejected。
        status_code = int(box.get("status") or 0)
        if status_code == 200 and not body.strip():
            raise UnknownError("抖音 create_v2 返回空 200，提交结果无法确认，禁止自动重试")
        if status_code >= 500:
            raise UnknownError("抖音发布接口服务异常，提交结果无法确认，禁止自动重试")
        response_state = _publish_response_state(body)
        if response_state == "rejected":
            raise ContentRejectedError("抖音发布接口明确拒绝，请登录平台查看具体原因")
        if not (200 <= status_code < 300):
            raise UnknownError("抖音发布接口返回非 2xx 状态，提交结果无法确认，禁止自动重试")
        if response_state != "success":
            raise UnknownError("抖音发布响应无法解析，提交结果无法确认，禁止自动重试")
        # 成功:从 create_v2 响应抽 item_id/aweme_id,拼抖音作品链接。
        item_id = _valid_post_submit_item_id(
            _extract_item_id(box.get("body") or ""), self.code
        )
        if not item_id:
            return PublishResult(submission_receipt="publish_api_accepted", published_at=_now_iso())
        if _is_create_v2_response_url(str(box.get("url_api") or "")):
            self._post_submit_api_accepted = True
            self._post_submit_item_id = item_id
        url = f"https://www.douyin.com/note/{item_id}"
        return PublishResult(url=url, platform_post_id=item_id, published_at=_now_iso())

    async def _has_publish_btn(self, page: "Page") -> bool:
        return bool(await bk.eval_script(
            page, None, default=False, _arg=None,
            _func=r"""()=>[...document.querySelectorAll('button')].some(e=>e.offsetParent!==null&&(e.textContent||'').trim()==='发布')""",
        ))

    # 抖音文章 AI 内容声明:best-effort。注意避开「头图-AI生成」(AI 配图)。
    async def maybe_declare_ai(self, page: "Page", opts: PublishOpts, on_step: "OnStep | None" = None) -> None:  # type: ignore[override]
        if not opts.declare_ai_generated:
            return
        # 只在含「AI生成/人工智能」且明确是「声明/内容」语义处勾选;头图区的「AI生成」(配图)排除。
        res = await bk.eval_script(
            page, None, default="none", _arg=None,
            _func=r"""()=>{
                const cand=[...document.querySelectorAll('label,span,div,[role=checkbox],[role=switch]')].filter(e=>e.offsetParent!==null);
                for(const e of cand){const t=(e.textContent||'').trim(); if(t.length>30)continue;
                    if(/(内容|作品).{0,6}(AI|人工智能).{0,6}生成|AI生成内容|疑似AI|声明.{0,6}AI/.test(t)){
                        const box=e.querySelector('input[type=checkbox],[role=checkbox],[role=switch]')||e; try{box.click();}catch(x){} return 'clicked:'+t.slice(0,16);
                    }}
                return 'none';
            }""",
        )
        self._log.info("抖音 AI 声明", extra={"fields": {"result": res}})
        await self._step(on_step, f"AI声明:{res}")

    # ── 发布图文(图片优先笔记)─────────────────────────────────────────────────
    async def _publish_imagetext(
        self, page: "Page", account: Account, article: Article, opts: PublishOpts, on_step: "OnStep | None"
    ) -> PublishResult:
        # 1) 进图文入口,上传图片(图文必须有图;第一张=封面)。
        imgs = self._gather_images(article)
        if not imgs:
            raise PlatformDownError("抖音图文必须至少一张图片(封面或正文插图)")
        await self._step(on_step, "进图文编辑器")
        if not getattr(page, "_geo_desktop_editor_prepared", False):
            await self._open_imagetext_editor(page)
        await self._step(on_step, f"上传{len(imgs)}张图片")
        await self._upload_imagetext_images(page, imgs)
        if opts.desktop_execution:
            if not await bk.has_element(
                page, "css", "input[placeholder*='标题']", "", 5.0
            ):
                raise PlatformDownError("抖音图文上传后标题控件仍未出现")
            if not await bk.has_element(
                page, "css", ", ".join(_IMAGETEXT_BODY_SELECTORS), "", 5.0
            ):
                raise PlatformDownError("抖音图文上传后描述控件仍未出现")

        # 2) 标题 + 描述(图文标题较短;描述带话题)。
        await self._step(on_step, "填标题/描述")
        expected_text, desc_sel = await self._fill_imagetext_text(page, article)

        # 3) AI 声明(best-effort)。
        await self.maybe_declare_ai(page, opts, on_step)

        # 4) dry_run:停在发布前。
        if opts.dry_run:
            await self._step(on_step, "dry-run:校验发布按钮")
            if not await self._has_publish_btn(page):
                raise PlatformDownError("dry-run 未找到「发布」按钮")
            return PublishResult(platform_post_id="dry-run")

        # 真发:同文章路径,订阅提交 API 单次点发布。
        return await self._click_publish_and_extract(
            page,
            on_step,
            body_mode="imagetext",
            imagetext_selector=desc_sel,
            imagetext_expected=expected_text,
        )

    async def _open_imagetext_editor(self, page: "Page") -> None:
        try:
            await page.goto(_IMAGETEXT_ENTRY_URL, wait_until="commit", timeout=30000)
            await page.wait_for_load_state("load", timeout=20000)
        except Exception:  # noqa: BLE001
            pass
        await asyncio.sleep(3)
        await self._dismiss_tour(page)
        # 上传页已包含隐藏 file input。「上传图文」会打开系统文件选择器；
        # 自动化直接给 input 设置文件，避免留下未处理的 chooser 干扰 DOM。
        initial_probe = await bk.eval_script(
            page, None, default=None, _arg=None, _func=_MARK_IMAGETEXT_UPLOAD_JS,
        )
        if isinstance(initial_probe, dict) and initial_probe.get("ok"):
            return
        # 部分版本需要点击入口后才创建 input；仅在尚无 input 时点击。
        for mk in (
            lambda: page.get_by_role("button", name="上传图文", exact=True).first.click(timeout=5000),
            lambda: page.get_by_text("上传图文", exact=True).first.click(timeout=3000),
        ):
            try:
                await mk()
                break
            except Exception:  # noqa: BLE001
                continue
        await asyncio.sleep(2)
        # 入口文案会长期存在，不能据此判断模式。必须找到非封面、可用的图片 input，
        # 且页面不能同时暴露文章专用标题框。
        loop = asyncio.get_event_loop()
        deadline = loop.time() + 15.0
        last_reason = "not-ready"
        while loop.time() < deadline:
            probe = await bk.eval_script(
                page, None, default=None, _arg=None, _func=_MARK_IMAGETEXT_UPLOAD_JS,
            )
            if isinstance(probe, dict):
                last_reason = str(probe.get("reason") or "")
                if probe.get("ok"):
                    return
                if last_reason == "article-mode":
                    break
            await asyncio.sleep(0.5)
        raise PlatformDownError(
            "抖音图文模式错误或图片上传控件未就绪",
            detail=f"probe={last_reason}",
        )

    async def _upload_imagetext_images(self, page: "Page", imgs: list[str]) -> None:
        probe = await bk.eval_script(
            page, None, default=None, _arg=None, _func=_MARK_IMAGETEXT_UPLOAD_JS,
        )
        if not isinstance(probe, dict) or not probe.get("ok"):
            raise PlatformDownError(
                "抖音图文图片上传 input 不可用或当前处于错误模式",
                detail=f"probe={probe}",
            )
        await self._calibrate_imagetext_media(page)
        # SPA/草稿恢复可能留下上次的图片。先尝试显式删除，并且必须回读到 0；
        # 没有可靠删除控件或删除未生效时宁可中止，也不能把旧图混入新图文。
        reset_result = await bk.eval_script(
            page, None, default=None, _arg=None, _func=_RESET_IMAGETEXT_IMAGES_JS,
        )
        if not isinstance(reset_result, dict) or not reset_result.get("ok"):
            raise PlatformDownError("抖音图文无法在已校准媒体容器中清理旧图片")
        loop = asyncio.get_event_loop()
        reset_deadline = loop.time() + 8.0
        stale_sequence: tuple[str, ...] | None = None
        while loop.time() < reset_deadline:
            stale_sequence = await self._read_imagetext_media_sequence(page)
            if stale_sequence == ():
                break
            await asyncio.sleep(0.4)
        else:
            raise PlatformDownError(
                "抖音图文上传前无法确认旧图片已清空，已阻止混入陈旧/重复图片",
                detail=f"remaining={stale_sequence!r}",
            )
        # ⭐上传前压缩:抖音直传 TOS CDN,大图二进制 POST 经代理易被连接重置(0/5 全 ERR_CONNECTION_RESET)。
        # 压到长边 ≤1600 + JPEG 显著降体积,减少被重置概率 + 加速上传(失败回退原图,绝不挡发布)。
        mapped: list[tuple[str, str]] = []
        expected_sequence: tuple[str, ...] = ()
        with contextlib.closing(imageutil.UploadImages()) as files:
            upload_paths = [await files.compress(p) for p in imgs]
            # 逐张上传，才能把新增 CDN/稳定资源 ID 与权威本地图片一一对应。
            for local_path, upload_path in zip(imgs, upload_paths, strict=True):
                await self._calibrate_imagetext_media(page)
                post_probe = await bk.eval_script(
                    page, None, default=None, _arg=None, _func=_CALIBRATE_POST_IMAGETEXT_MEDIA_JS,
                )
                if isinstance(post_probe, dict) and post_probe.get("ok"):
                    # 第一张图把上传页切成编辑页。后续图片只能通过「继续添加」
                    # 的临时文件选择器上传，且点击前须证明现有顺序属于本次上传。
                    if not expected_sequence or await self._read_imagetext_media_sequence(page) != expected_sequence:
                        raise PlatformDownError("抖音图文编辑页含未知图片，已阻止继续添加")
                    try:
                        async with page.expect_file_chooser(timeout=10000) as chooser_info:
                            await page.get_by_role("button", name="继续添加", exact=True).click(timeout=10000)
                        chooser = await chooser_info.value
                        await chooser.set_files(upload_path)
                    except Exception as exc:  # noqa: BLE001
                        raise PlatformDownError("抖音图文继续添加图片失败，已阻止发布", detail=str(exc)) from exc
                else:
                    for attempt in range(2):
                        # 上传页可能重绘 input；每次设置前重标记，已消失则中止。
                        await self._calibrate_imagetext_media(page)
                        probe = await bk.eval_script(
                            page, None, default=None, _arg=None, _func=_MARK_IMAGETEXT_UPLOAD_JS,
                        )
                        if not isinstance(probe, dict) or not probe.get("ok"):
                            raise PlatformDownError(
                                "抖音图文图片上传控件在选择文件前已消失，已阻止发布",
                                detail=f"probe={probe}",
                            )
                        try:
                            await bk.set_files_on_input(page, _IMAGETEXT_UPLOAD_SEL, upload_path)
                            break
                        except Exception as exc:  # noqa: BLE001
                            missing = "file input" in str(exc).lower() and "not found" in str(exc).lower()
                            if attempt == 0 and missing:
                                await asyncio.sleep(0.3)
                                continue
                            raise PlatformDownError("抖音图文图片 SetFiles 失败", detail=str(exc)) from exc
                deadline = loop.time() + 90.0
                last: object = None
                while loop.time() < deadline:
                    state = await bk.eval_script(
                        page, None, default=None, _arg=None, _func=_IMG_UPLOAD_DONE_JS,
                    )
                    if isinstance(state, dict) and state.get("reason") == "media-container-missing":
                        try:
                            await self._calibrate_imagetext_media(page)
                            state = await bk.eval_script(
                                page, None, default=None, _arg=None, _func=_IMG_UPLOAD_DONE_JS,
                            )
                        except PlatformDownError:
                            # The post editor may still be painting. A later pass
                            # must establish a unique gallery and exact image ID.
                            await asyncio.sleep(1.0)
                            continue
                    last = state
                    sequence = self._media_identity_sequence(state)
                    if sequence is not None:
                        if sequence == expected_sequence:
                            await asyncio.sleep(1.0)
                            continue
                        if len(sequence) != len(expected_sequence) + 1 or sequence[:-1] != expected_sequence:
                            raise PlatformDownError(
                                "抖音图文上传图片出现未知资源、旧草稿或顺序重排，已阻止发布",
                                detail=f"before={expected_sequence!r}, after={sequence!r}",
                            )
                        identity = sequence[-1]
                        mapped.append((local_path, identity))
                        expected_sequence = sequence
                        break
                    await asyncio.sleep(1.0)
                else:
                    raise PlatformDownError(
                        "抖音图文图片上传未完成，或本次上传的 CDN 资源身份无法证明",
                        detail=f"local={local_path!r}, state={last!r}",
                    )
        self._imagetext_media_mapping = tuple(mapped)
        if not await self._has_publish_btn(page):
            raise PlatformDownError("抖音图文上传后发布按钮未出现")
        await self._validate_imagetext_media(page)

    async def _fill_imagetext_text(self, page: "Page", article: Article) -> tuple[str, str]:
        """图文:标题(图片优先笔记标题可选)+ 描述(作品描述,纯文本+话题,主体)。

        fail-closed(铁律:未校准/选择器未命中绝不真发空内容):标题与描述若**都**没填进去 → raise,
        绝不把"只有图、无标题无描述"的瘦笔记真发到客户账号。真站校准(account 27)实测两者均能填入。"""
        title = (article.title or "").strip()
        title_ok = False
        title_sel = "input[placeholder*='标题'], input.semi-input[placeholder*='标题'], .semi-input[placeholder*='填写标题']"
        if title and await bk.has_element(page, "css", title_sel, "", 4.0):
            got = await bk.eval_script(page, None, default="", _arg=[title_sel, title[:55]], _func=_FILL_INPUT_JS)
            title_ok = isinstance(got, str) and got not in ("", "__noel__")
            if title_ok and got.strip():
                self._submitted_title = got.strip()
            _log.info("抖音图文标题回读", extra={"fields": {"length": len(str(got or ""))}})
        # 描述/正文(作品描述,contenteditable 或 textarea):纯文本 + 话题。
        md = bk.strip_leading_title(article.content or "")
        if not md.strip():
            raise FormatRepairExhaustedError("抖音图文正文为空，无法执行格式修复")
        topics = tuple("#" + k.strip() for k in article.keywords[:5] if k.strip())
        image_count = len(self._gather_images(article))
        mapped_sequence = tuple(identity for _, identity in self._imagetext_media_mapping)
        if len(mapped_sequence) != image_count:
            raise PlatformDownError("抖音图文本次上传图片与权威本地图片映射不完整")
        editor: fk.DetectedEditor | None = None

        async def locate(*, timeout: float = 8.0) -> bool:
            nonlocal editor
            editor = await fk.resolve_body_editor(
                page,
                _IMAGETEXT_BODY_SELECTORS,
                timeout=timeout,
                marker=_IMAGETEXT_BODY_MARKER,
            )
            return editor is not None

        if not await locate():
            raise PlatformDownError("抖音图文描述编辑器未找到")
        desc_sel = _IMAGETEXT_DESC_SEL

        def render(source: str) -> str:
            text = _plain_text(source)
            if topics:
                text = text + " " + " ".join(topics)
            text = text.strip()
            return text

        def summarize_expected(payload: str) -> bk.StructureSummary:
            return replace(
                bk.summarize_plain_text_structure(payload), image=image_count
            )

        async def clear() -> None:
            if editor is None:
                return
            await bk.eval_script(
                editor.root,
                None,
                default=False,
                _func=_CLEAR_IMAGETEXT_TEXT_JS,
                _arg=editor.selector,
            )

        async def write(func: str, payload: str) -> bool:
            if editor is None:
                return False
            return bool(
                await bk.eval_script(
                    editor.root,
                    None,
                    default=False,
                    _func=func,
                    _arg=[editor.selector, payload],
                )
            )

        def strategy(name: str, func: str) -> bk.BodyWriteStrategy:
            return bk.BodyWriteStrategy(
                name,
                render,
                clear,
                lambda payload: write(func, payload),
                summarize_expected=summarize_expected,
            )

        result = await bk.execute_body_write_repair(
            authoritative_source=md,
            capability="plain",
            strategies=(
                strategy("native_setter", _SET_IMAGETEXT_TEXT_JS),
                strategy("plain_text_paste", _PASTE_IMAGETEXT_TEXT_JS),
                strategy("insert_text", _INSERT_IMAGETEXT_TEXT_JS),
            ),
        )
        if not result.dispatched:
            raise FormatRepairExhaustedError(
                "抖音图文正文写入未确认，已在最终提交前中止",
                detail=result.reason,
                format_validation={
                    "strategy": result.strategy,
                    "capability": result.capability,
                    "expected_structure": result.expected_structure,
                    "actual_structure": result.actual_structure,
                    "text_coverage": result.text_coverage,
                    "format_preserved": result.format_preserved,
                    "draft_reloaded": result.draft_reloaded,
                    "reason": result.reason,
                    "failure_stage": result.failure_stage,
                },
            )
        text = render(md)
        self._body_write_result = result
        if not title_ok:
            _log.info("抖音图文可选标题未写入，正文写入已派发")
        return text, desc_sel



    def _gather_images(self, article: Article) -> list[str]:
        out: list[str] = []
        seen: set[tuple[str, str]] = set()
        for path in [article.cover_local_path, *(article.inline_images or {}).values()]:
            if not path:
                continue
            try:
                with open(path, "rb") as source:
                    identity = ("sha256", hashlib.file_digest(source, "sha256").hexdigest())
            except OSError:
                identity = ("path", path)
            if identity not in seen:
                seen.add(identity)
                out.append(path)
        return out


# ── 纯逻辑辅助 ────────────────────────────────────────────────────────────────
_HTML_IMG_TAG_RE = re.compile(r"(?i)<img\b[^>]*>")
_IMG_SRC_RE = re.compile(r"""(?i)\bsrc\s*=\s*["']([^"']*)["']""")


def _now_iso() -> str:
    return datetime.now(timezone.utc).isoformat()


def _normalized_submission_title(value: str) -> str:
    return re.sub(r"\s+", " ", unicodedata.normalize("NFKC", value or "")).strip()


def _valid_post_submit_item_id(value: str, platform_code: str = "douyin_article") -> str:
    item_id, _ = stable_success_evidence(platform_code, (value or "").strip(), "")
    return item_id


def _publish_ok(body: str) -> bool:
    """解析抖音发布响应判成功(status_code/error_code==0)。无法解析=判失败(绝不幻觉成功)。"""
    if not body:
        return False
    try:
        d = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return False
    if not isinstance(d, dict):
        return False
    for key in ("status_code", "error_code", "errorCode", "code"):
        if key in d:
            try:
                return int(d[key]) == 0
            except (TypeError, ValueError):
                return str(d[key]) in ("0", "success", "ok")
    # 无业务码:仅强标识(item_id/aweme_id/article_id)算成功;裸 data 信封不算(防幻觉成功,铁律2)。
    return bool(d.get("item_id") or d.get("aweme_id") or d.get("article_id"))




def _publish_response_state(body: str) -> str:
    """Return success/rejected/unknown without treating schema drift as rejection."""
    if not body:
        return "unknown"
    try:
        data = json.loads(body)
    except (json.JSONDecodeError, TypeError):
        return "unknown"
    if not isinstance(data, dict):
        return "unknown"
    for key in ("status_code", "error_code", "errorCode", "code"):
        if key not in data:
            continue
        value = data[key]
        try:
            return "success" if int(value) == 0 else "rejected"
        except (TypeError, ValueError):
            normalized = str(value).strip().lower()
            if normalized in ("0", "success", "ok"):
                return "success"
            if normalized:
                return "rejected"
            return "unknown"
    if data.get("item_id") or data.get("aweme_id") or data.get("article_id"):
        return "success"
    nested = data.get("data")
    if isinstance(nested, dict) and (nested.get("item_id") or nested.get("aweme_id") or nested.get("article_id")):
        return "success"
    return "unknown"


def _extract_item_id(body: str) -> str:
    """从 create_v2 响应抽 item_id/aweme_id(真站实测字段 item_id)。"""
    if not body:
        return ""
    try:
        d = json.loads(body)
        if isinstance(d, dict):
            for k in ("item_id", "aweme_id", "article_id"):
                v = d.get(k)
                if v:
                    return str(v)
            data = d.get("data")
            if isinstance(data, dict):
                for k in ("item_id", "aweme_id", "article_id"):
                    v = data.get(k)
                    if v:
                        return str(v)
    except (json.JSONDecodeError, TypeError):
        pass
    m = re.search(r'"(?:item_id|aweme_id)"\s*:\s*"?(\d{8,})', body)
    return m.group(1) if m else ""


async def _async_sub(pattern: "re.Pattern", repl, text: str) -> str:
    out: list[str] = []
    last = 0
    for m in pattern.finditer(text):
        out.append(text[last:m.start()])
        out.append(await repl(m))
        last = m.end()
    out.append(text[last:])
    return "".join(out)


def _resolve_inline_local(src: str, inline: dict[str, str]) -> str:
    if src in inline:
        return inline[src]
    want = _base_name(src)
    if not want:
        return ""
    for k, lp in inline.items():
        if _base_name(k) == want:
            return lp
    return ""


def _base_name(u: str) -> str:
    for i, ch in enumerate(u):
        if ch in "?#":
            u = u[:i]
            break
    idx = max(u.rfind("/"), u.rfind("\\"))
    return u[idx + 1:] if idx >= 0 else u


def _mime_from_ext(path: str) -> str:
    return {".png": "image/png", ".gif": "image/gif", ".webp": "image/webp"}.get(
        PurePath(path).suffix.lower(), "image/jpeg"
    )


def _plain_text(md: str) -> str:
    """Markdown → 平台可读纯文本，保留段落换行但不泄漏 Markdown 字面语法。"""
    # 复用表单型发布器的权威转换：先按 Markdown 语义渲染，再从 HTML
    # 提取纯文本。这比逐个正则删除字符更安全，能同时清理列表、引用、
    # 表格、嵌套强调和链接等语法，并保留块级节点之间的换行。
    return fk.markdown_plain(md)


# 两个独立平台:抖音图文(douyin,图片优先)+ 抖音文章(douyin_article,长文)。
registry.register("douyin", lambda: DouyinPublisher("imagetext"))
registry.register("douyin_article", lambda: DouyinPublisher("article"))
