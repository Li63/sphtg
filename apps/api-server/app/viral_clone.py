"""Persist the six viral-clone steps and hand off scripts without submitting a second job."""
import re
from contextlib import contextmanager
from threading import Lock
import httpx
from math import ceil
from typing import Literal

from fastapi import APIRouter
from pydantic import AliasChoices, BaseModel, Field, field_validator
from sqlalchemy import JSON, ForeignKey, inspect, select, text
from sqlalchemy.orm import Mapped, mapped_column

from . import ai_providers, asr_service, assets, billing, core, creative_media, digital_human, media_parser, platform_settings
from .commerce import Name, add
from .core import Base, BusinessError, check_app, fail, stamp
from .creative_jobs import note_revision, run_media, run_text, start, visible
from .digital_human import DB, Owned, User, audio_path, expiry, owned, public as base_public
from .matrix_models import Conversation, MatrixScriptDraft
from .viral_rewrite import EXPERTS, RewriteInput, rewrite

router = APIRouter(prefix="/api/v1/merchant/viral-clone", tags=["一键追爆"])


class IPAccount(Owned, Base):
    __tablename__ = "viral_clone_accounts"
    name: Mapped[str]
    platform: Mapped[str]
    account_id: Mapped[str]
    auth_scope: Mapped[str]
    auth_expires_at: Mapped[str | None]
    status: Mapped[str] = mapped_column(default="active")
    created_at: Mapped[str] = mapped_column(default=stamp)


class ViralStudio(Owned, Base):
    __tablename__ = "viral_clone_studios"
    name: Mapped[str]
    source_mode: Mapped[str]
    source_url: Mapped[str]
    source_platform: Mapped[str] = mapped_column(default='')
    source_content_type: Mapped[str] = mapped_column(default='video')
    source_media_json: Mapped[dict] = mapped_column(JSON, default=dict)
    transcript_segments_json: Mapped[list] = mapped_column(JSON, default=list)
    prompt_template_key: Mapped[str] = mapped_column(default="boss_ip")
    merchant_industry: Mapped[str] = mapped_column(default="")
    merchant_store_name: Mapped[str] = mapped_column(default="")
    merchant_product: Mapped[str] = mapped_column(default="")
    merchant_selling_points: Mapped[str] = mapped_column(default="")
    target_audience: Mapped[str] = mapped_column(default="")
    analysis_json: Mapped[dict] = mapped_column(JSON, default=dict)
    graphic_draft_json: Mapped[dict] = mapped_column(JSON, default=dict)
    original_text: Mapped[str]
    enhanced_text: Mapped[str]
    ip_type: Mapped[str]
    style_template: Mapped[str]
    word_count: Mapped[int]
    desensitize: Mapped[bool]
    publish_title: Mapped[str]
    publish_topics: Mapped[list | str] = mapped_column(JSON)
    main_title: Mapped[str]
    sub_title: Mapped[str]
    audio_url: Mapped[str | None]
    video_url: Mapped[str | None]
    decoration_json: Mapped[dict] = mapped_column(JSON)
    status: Mapped[str] = mapped_column(default="draft")
    task_id: Mapped[str | None] = mapped_column(ForeignKey("tasks.task_id"))
    updated_at: Mapped[str] = mapped_column(default=stamp, onupdate=stamp)


def migrate(db):
    columns = {column["name"] for column in inspect(db.connection()).get_columns(ViralStudio.__tablename__)}
    definitions = {
        "prompt_template_key": "VARCHAR NOT NULL DEFAULT 'boss_ip'",
        "merchant_industry": "VARCHAR NOT NULL DEFAULT ''",
        "merchant_store_name": "VARCHAR NOT NULL DEFAULT ''",
        "merchant_product": "VARCHAR NOT NULL DEFAULT ''",
        "merchant_selling_points": "VARCHAR NOT NULL DEFAULT ''",
        "target_audience": "VARCHAR NOT NULL DEFAULT ''",
        "analysis_json": "JSON NOT NULL DEFAULT '{}'",
        "graphic_draft_json": "JSON NOT NULL DEFAULT '{}'",
        "source_platform": "VARCHAR NOT NULL DEFAULT ''",
        "source_content_type": "VARCHAR NOT NULL DEFAULT 'video'",
        "source_media_json": "JSON NOT NULL DEFAULT '{}'",
        "transcript_segments_json": "JSON NOT NULL DEFAULT '[]'",
    }
    for name, definition in definitions.items():
        if name not in columns:
            db.execute(text(f"ALTER TABLE viral_clone_studios ADD COLUMN {name} {definition}"))


def public(row):
    result = base_public(row)
    if isinstance(row, ViralStudio):
        from .viral_graphic import draft_revision
        result['graphic_revision'] = draft_revision(row.graphic_draft_json or {})
        from sqlalchemy.orm import object_session
        db = object_session(row)
        media = row.source_media_json or {}
        # Keep temporary upstream playback URLs server-side for ASR only.
        result['source_media_json'] = {k: v for k, v in media.items() if k != 'source_audio_url'}
        ids = [media.get('video_asset_id'), media.get('cover_asset_id'), media.get('audio_asset_id'), *media.get('image_asset_ids', [])]
        result['source_assets'] = [assets.details(asset) for aid in dict.fromkeys(ids) if aid and db
            and (asset := db.get(assets.Asset, aid)) and asset.merchant_id == row.merchant_id]
    return result


def replace_source(db, user, row, media, platform, content_type):
    assets.unreference(db, user.merchant_id, 'viral_source', row.id)
    for aid in [media.get('video_asset_id'), media.get('cover_asset_id'), media.get('audio_asset_id'), *media.get('image_asset_ids', [])]:
        if aid:
            assets.reference(db, user.merchant_id, aid, 'viral_source', row.id)
    row.source_platform, row.source_content_type, row.source_media_json = platform, content_type, media
    row.original_text = media.get('copy_text') or media.get('title') or ''
    row.transcript_segments_json = []
    row.analysis_json = {}
    row.enhanced_text = ''
    row.audio_url = row.video_url = row.task_id = None
    row.status = 'draft'
    note_revision(row, user.agent_id)


class ParseLinkIn(BaseModel):
    source_url: str = Field(min_length=1, max_length=4096)


class SourceAssetsIn(BaseModel):
    asset_ids: list[int] = Field(min_length=1, max_length=100)


class TranscribeIn(BaseModel):
    asset_id: int | None = Field(default=None, gt=0)


# Ephemeral telemetry for the active worker. No upstream URLs or merchant text.
_parse_jobs = {}
_parse_lock = Lock()


@contextmanager
def _track_parse(merchant_id, studio_id):
    key = merchant_id, studio_id
    with _parse_lock:
        if key in _parse_jobs:
            fail(40009, '此草稿正在解析，请等待完成后刷新记录')
        _parse_jobs[key] = {'stage': 'reading'}

    def update(stage, received=0, total=None):
        with _parse_lock:
            _parse_jobs[key] = {'stage': stage, 'received_bytes': received, 'total_bytes': total}

    try:
        yield update
    finally:
        with _parse_lock:
            _parse_jobs.pop(key, None)


@router.get('/studios/{id}/parse-progress')
def parse_progress(id: int, db: DB, user: User):
    check_app(db, user.merchant, 'viral_clone')
    owned(db, user, ViralStudio, id)
    with _parse_lock:
        return _parse_jobs.get((user.merchant_id, id), {'stage': 'idle'})


@router.post('/studios/{id}/parse-link')
def parse_link(id: int, body: ParseLinkIn, db: DB, user: User):
    check_app(db, user.merchant, 'viral_clone')
    row = owned(db, user, ViralStudio, id)
    if user.merchant.used_bytes + user.merchant.reserved_bytes >= user.merchant.storage_limit_mb * core.MB:
        fail(20004)
    config = db.get(platform_settings.PlatformSetting, 1).media_parser
    storage = assets.oss_config(db)
    remaining = user.merchant.storage_limit_mb * core.MB - user.merchant.used_bytes - user.merchant.reserved_bytes
    snapshot = public(row)
    db.commit()
    created = []
    try:
        with _track_parse(user.merchant_id, id) as progress:
            result, media, created = media_parser.parse_and_prepare(body.source_url, config, user.merchant_id,
                                                                  remaining, storage, progress=progress)
    except BusinessError:
        raise
    except (ValueError, OSError, httpx.HTTPError):
        topic = media_parser.share_topic(body.source_url)
        result = media_parser.diagnostic({'platform': '', 'content_type': 'video', 'parser_tier': 3, 'title': '', 'copy_text': topic}, error_code='invalid_link', stage='link_check')
        media = {'parser_tier': 3, 'title': '', 'copy_text': topic, 'video_asset_id': None, 'cover_asset_id': None, 'image_asset_ids': [], 'source_audio_url': ''}
    try:
        core.begin(db)
        db.expire_all()
        row = owned(db, user, ViralStudio, id)
        merchant = db.get(core.Merchant, user.merchant_id)
        check_app(db, merchant, 'viral_clone')
        if public(row) != snapshot:
            fail(40009, '草稿已变更，请重新解析链接')
        media = media_parser.register_assets(db, merchant, media, created)
        if media['video_asset_id'] or media['image_asset_ids']:
            replace_source(db, user, row, media, result['platform'], result['content_type'])
            row.source_url, row.source_mode = body.source_url, 'douyin_url'
        elif not row.source_media_json and not row.original_text:
            # Metadata can seed an empty draft, never replace existing user work.
            row.original_text = result.get('copy_text', '')
        db.flush()
        return {**public(row), 'parse_result': {**media, 'source_audio_url': '', **media_parser.public_diagnostic(result)}}
    except BaseException:
        db.rollback()
        for asset in created:
            assets.discard_staged(asset, storage)
        raise


@router.post('/studios/{id}/source-assets')
def source_assets(id: int, body: SourceAssetsIn, db: DB, user: User):
    check_app(db, user.merchant, 'viral_clone')
    row = owned(db, user, ViralStudio, id)
    selected = [assets.get_asset(db, user.merchant_id, aid) for aid in dict.fromkeys(body.asset_ids)]
    for asset in selected:
        assets.check_product_access(db, user, asset.id)
        limit = 20 if asset.media_type == 'image' else 200
        if asset.media_type not in {'video', 'audio', 'image'} or asset.size_bytes > limit * core.MB:
            fail(40001, '请选择视频、音频（不超过 200MB）或图片（不超过 20MB）')
    if len(selected) > 1 and any(a.media_type != 'image' for a in selected):
        fail(40001, '每次选择一个音视频，或多张图片')
    media = {'parser_tier': 3, 'title': selected[0].name, 'copy_text': '', 'cover_asset_id': None,
        'video_asset_id': next((a.id for a in selected if a.media_type == 'video'), None),
        'audio_asset_id': next((a.id for a in selected if a.media_type == 'audio'), None),
        'image_asset_ids': [a.id for a in selected if a.media_type == 'image'], 'source_audio_url': ''}
    replace_source(db, user, row, media, 'local', 'image_set' if selected[0].media_type == 'image' else 'video')
    row.source_mode, row.source_url = 'asset', ''
    db.flush()
    return public(row)


@router.post('/studios/{id}/transcribe')
def transcribe(id: int, body: TranscribeIn, db: DB, user: User):
    check_app(db, user.merchant, 'viral_clone')
    row = owned(db, user, ViralStudio, id)
    media = row.source_media_json or {}
    aid = body.asset_id or media.get('video_asset_id') or media.get('audio_asset_id')
    if not aid:
        fail(40001, '请先解析或上传视频、音频素材')
    asset = assets.get_asset(db, user.merchant_id, aid)
    assets.check_product_access(db, user, aid)
    if asset.media_type not in {'video', 'audio'}:
        fail(40001, '语音识别仅支持视频或音频素材')
    source = {'path': assets.asset_path(asset)}
    if aid in (media.get('video_asset_id'), media.get('audio_asset_id')):
        source['file_url'] = media.get('source_audio_url') or ''
    snapshot = public(row)
    storage = assets.oss_config(db)
    # Configuration errors are settled through the same full-refund path as upstream errors.
    # Reuse the existing extraction tariff so admin/agent pricing contracts stay stable.
    spec = db.scalar(select(billing.Spec).filter_by(app_code='viral_clone', spec_key='extract'))
    if not spec:
        fail(20005)
    task = billing.start_task(db, user.merchant, spec, service_type='asr')
    task.title = row.name
    slot, digest = db.info['submission']
    task_id = task.task_id
    pending = {**snapshot, 'status': 'pending', 'task_id': task_id}
    db.add(core.Receipt(owner=slot[0], key=slot[1], fingerprint=digest, status=200,
        payload={'code': 0, 'message': 'ok', 'data': pending}))
    config_error = None
    try:
        config = ai_providers.runtime_config(db, user.merchant, 'viral_clone', 'asr', demo=ai_providers.demo_environment())
        if config.get('channel_id'):
            task.service_source = 'platform'
    except BusinessError as exc:
        config_error = exc
    db.commit()
    try:
        if config_error:
            raise config_error
        result = asr_service.transcribe({**config, 'storage': storage, 'merchant_id': user.merchant_id}, source)
        with core.transaction() as final:
            final.info['actor'] = user
            current = final.get(billing.Task, task_id)
            if current.status != 'pending':
                fail(40009, '任务已结束')
            check_app(final, final.get(core.Merchant, current.merchant_id), 'viral_clone')
            assets.get_asset(final, current.merchant_id, aid)
            saved = final.get(ViralStudio, id)
            if not saved or saved.merchant_id != current.merchant_id or public(saved) != snapshot:
                fail(40009, '草稿已变更，本次任务已退回算力，请重新提交')
            saved.original_text = result['original_text']
            saved.transcript_segments_json = result['transcript_segments']
            saved.enhanced_text, saved.analysis_json = '', {}
            saved.audio_url = saved.video_url = None
            saved.task_id, saved.status = task_id, 'extracted'
            note_revision(saved, current.agent_id)
            billing.finish_task(final, current, [{'text': saved.original_text}], provider=result.get('provider', 'bailian'))
            response = {**public(saved), 'transcript_demo': result.get('demo', False)}
            final.get(core.Receipt, slot).payload = {'code': 0, 'message': 'ok', 'data': response}
        return response
    except Exception as exc:
        reason = exc.message if isinstance(exc, BusinessError) else '语音转文字失败，请检查素材、OSS 与 ASR 配置，已全额退回算力'
        code = exc.code if isinstance(exc, BusinessError) else 40001
        error = BusinessError(code, reason, {'task_id': task_id})
        with core.transaction() as final:
            final.info['actor'] = user
            current = final.get(billing.Task, task_id)
            if current.status == 'pending':
                billing.fail_task(final, current, reason)
                receipt = final.get(core.Receipt, slot)
                receipt.payload = {'code': code, 'message': reason, 'data': error.data}
                receipt.status = error.status
        raise error from None


@router.get("/prompt-templates")
def prompt_templates():
    return [{"key": key, "name": expert.name, "scene": expert.scene,
             "style_tag": expert.style_tag, "desc": expert.desc} for key, expert in EXPERTS.items()]


class AccountIn(BaseModel):
    name: Name = Field(validation_alias=AliasChoices("name", "nickname", "account_name", "ip_name"))
    platform: Name = "douyin"
    account_id: str = Field("", max_length=200, coerce_numbers_to_str=True)
    auth_scope: str = Field("", max_length=2000)
    auth_expires_at: str | None = None


class StudioIn(RewriteInput):
    name: Name = "新 IP 创作"
    source_mode: Literal["manual", "douyin_url", "asset"] = "manual"
    source_url: str = Field("", max_length=4096)
    enhanced_text: str = Field("", max_length=8000)
    publish_title: str = Field("", max_length=500)
    publish_topics: list[str] | str = Field(default_factory=list)
    main_title: str = Field("", max_length=500)
    sub_title: str = Field("", max_length=500)
    decoration_json: dict = Field(default_factory=lambda: {"preset": "modern"})

    @field_validator("decoration_json")
    @classmethod
    def check_preset(cls, config):
        if not isinstance(config.get("preset", ""), str):
            raise ValueError("字幕样式必须是字符串")
        return config


class Handoff(BaseModel):
    target: Literal["matrix", "digital_human"]


@router.get("/accounts")
def accounts(db: DB, user: User):
    return [public(row) for row in db.scalars(visible(db, user, IPAccount).order_by(IPAccount.id.desc()))]


@router.post("/accounts")
def create_account(body: AccountIn, db: DB, user: User):
    if body.auth_expires_at is not None:
        body.auth_expires_at = expiry(body.auth_expires_at)
    return public(add(db, IPAccount(merchant_id=user.merchant_id, agent_id=user.agent_id, **body.model_dump())))


@router.get("/studios")
def studios(db: DB, user: User):
    query = visible(db, user, ViralStudio).order_by(ViralStudio.updated_at.desc(), ViralStudio.id.desc())
    return [public(row) for row in db.scalars(query)]


@router.post("/studios")
def create_studio(body: StudioIn, db: DB, user: User):
    return public(add(db, ViralStudio(merchant_id=user.merchant_id, agent_id=user.agent_id, **body.model_dump())))


@router.put("/studios/{id}")
def edit_studio(id: int, body: StudioIn, db: DB, user: User):
    row = owned(db, user, ViralStudio, id)
    # The Vue page saves the entire working copy before every step, including signed
    # URLs. Keep generated fields server-owned and only invalidate affected steps.
    changed = {k: v for k, v in body.model_dump(exclude_unset=True).items() if getattr(row, k) != v}
    if changed:
        note_revision(row, user.agent_id)
    if changed.keys() & ({"source_url", "source_mode"} | RewriteInput.model_fields.keys()):
        row.analysis_json = {}
        changed.setdefault("enhanced_text", "")
    if changed.keys() & {'source_url', 'source_mode'}:
        replace_source(db, user, row, {}, '', 'video')
    if 'original_text' in changed:
        row.transcript_segments_json = []
    for key, value in changed.items():
        setattr(row, key, value)
    if "enhanced_text" in changed:
        row.audio_url = row.video_url = row.task_id = None
        row.status = "enhanced" if row.enhanced_text else "draft"
    elif changed.keys() & {"main_title", "sub_title", "decoration_json"} and row.video_url:
        row.video_url = row.task_id = None
        row.status = "voiced" if row.audio_url else "enhanced" if row.enhanced_text else "draft"
    db.flush()
    return public(row)


def script(row):
    text = row.enhanced_text.strip() or row.original_text.strip()
    if not text:
        fail(40001, "请先填写或提取口播文案")
    return text


def _share_topic(value):
    """Read only pasted text. No DNS resolution, redirects or download of a share URL."""
    value = re.sub(r"(?i)(?:https?|weixin)://\S+", " ", value)
    value = re.sub(r"(?:复制(?:此条消息|链接|口令)?[，,\s]*)?打开(?:抖音|小红书|微信视频号|视频号)"
                   r"(?:搜索)?[，,\s]*(?:看看|查看|观看)?", " ", value)
    value = re.sub(r"^.{0,80}发布了一篇小红书笔记[，,\s]*(?:快来看看吧[！!]?)?", "", value)
    value = re.sub(r"(?:复制(?:本条信息|此条消息|链接|口令)|点击链接).*?$", "", value)
    topic = " ".join(value.split())
    topic = re.sub(r"^[^\u4e00-\u9fff【#]*|[^\u4e00-\u9fff】。！？!?]*$", "", topic)
    topic = re.sub(r"^【[^】]*的作品】\s*(?=\S)", "", topic)
    return topic[:500] if re.search(r"[\u4e00-\u9fff]", topic) else ""


@router.post("/studios/{id}/extract")
def extract(id: int, db: DB, user: User):
    row = owned(db, user, ViralStudio, id)
    tip = ""
    if row.source_mode == "manual":
        text = " ".join(row.original_text.split())
        if not text:
            fail(40001, "请先填写口播原文")
    else:
        hint = _share_topic(row.source_url) if row.source_mode == "douyin_url" else ""
        tip = "未读取远程字幕。可上传已获授权的视频或音频文件，或补充口播原稿。"
        if hint:
            text = hint
            tip = "已从分享文字提取主题线索，" + tip
        elif row.original_text.strip() and row.source_mode == "douyin_url":
            text = row.original_text.strip()
            tip = "已保留现有原稿。" + tip
        else:
            try:
                creative_media.require_demo_inference()
            except BusinessError as exc:
                exc.data = {"extract_tip": tip}
                raise
            source = "授权分享视频" if row.source_mode == "douyin_url" else "门店素材"
            text = f"今天从{source}里选了一个真实场景，聊聊{row.name}。先看使用前后的区别，再跟着镜头看看细节，选购时可以现场试一试。"
            tip = "当前为离线演示文案。" + tip
    result = run_text(db, user, row, "viral_clone", "extract",
                      lambda: dict(original_text=text, enhanced_text="", audio_url=None, video_url=None,
                                   analysis_json={}, status="extracted"), public)
    return {**result, "extract_tip": tip}


@router.post("/studios/{id}/enhance")
def enhance(id: int, db: DB, user: User, body: RewriteInput | None = None):
    row = owned(db, user, ViralStudio, id)
    snapshot = public(row)
    inputs = body.model_dump(exclude_unset=True) if body else {}
    draft = RewriteInput.model_validate({**snapshot, **inputs})
    if not draft.original_text.strip():
        fail(40001, "请先填写或提取口播原文")
    config = ai_providers.runtime_config(db, user.merchant, "viral_clone", "llm_tts",
                                         demo=ai_providers.demo_environment())
    task = start(db, user, "viral_clone", "enhance", 1, row.name)
    slot, digest = db.info["submission"]
    task_id = task.task_id
    pending = {**snapshot, "status": "pending", "task_id": task_id}
    db.add(core.Receipt(owner=slot[0], key=slot[1], fingerprint=digest, status=200,
                        payload={"code": 0, "message": "ok", "data": pending}))
    # An online request must never hold the SQLite writer lock. Publish its result only
    # if the user still owns an unchanged draft and the timeout scanner has not refunded it.
    db.commit()
    try:
        changes, provider = rewrite(config, draft)
        with core.transaction() as final:
            final.info["actor"] = user
            current = final.get(billing.Task, task_id)
            if current.status != "pending":
                fail(40009, "任务已结束")
            check_app(final, final.get(core.Merchant, current.merchant_id), "viral_clone")
            saved = final.get(ViralStudio, id)
            if not saved or saved.merchant_id != current.merchant_id or public(saved) != snapshot:
                fail(40009, "草稿已变更，本次任务已退回算力，请重新提交")
            for key, value in {**inputs, **changes}.items():
                setattr(saved, key, value)
            note_revision(saved, current.agent_id)
            saved.audio_url = saved.video_url = None
            saved.task_id, saved.status = task_id, "enhanced"
            billing.finish_task(final, current, [{"text": saved.enhanced_text}], provider=provider)
            result = public(saved)
            final.get(core.Receipt, slot).payload = {"code": 0, "message": "ok", "data": result}
        return result
    except Exception as exc:
        reason = exc.message if isinstance(exc, BusinessError) else "文案处理失败，已全额退回算力"
        code = exc.code if isinstance(exc, BusinessError) else 40001
        error = BusinessError(code, reason, {"task_id": task_id})
        with core.transaction() as final:
            final.info["actor"] = user
            current = final.get(billing.Task, task_id)
            if current.status == "pending":
                billing.fail_task(final, current, reason)
                receipt = final.get(core.Receipt, slot)
                receipt.payload = {"code": code, "message": reason, "data": error.data}
                receipt.status = error.status
            elif current.status == "failed":
                error = BusinessError(40001, current.failure_reason, error.data)
        raise error from None


@router.post("/studios/{id}/voice")
def voice(id: int, db: DB, user: User):
    row = owned(db, user, ViralStudio, id)
    text = script(row)
    service, provider = creative_media.voice_service(db, user.merchant, "viral_clone")
    return run_media(db, user, row, "viral_clone", "voice", 1,
                     lambda: creative_media.voice(service, text), public, provider=provider)


@router.post("/studios/{id}/render")
def render(id: int, db: DB, user: User):
    row = owned(db, user, ViralStudio, id)
    text = script(row)
    creative_media.require_demo_inference()
    # This form has no duration input. Charge for the same timeline sent to the renderer.
    seconds = min(120, max(3, ceil(len(text) / 5)))
    audio = audio_path(row)
    return run_media(db, user, row, "viral_clone", "render", seconds,
                     lambda: creative_media.video(row.main_title or row.name, text, seconds, subtitle=row.sub_title,
                                                  preset=row.decoration_json.get("preset", "modern"), audio=audio),
                     public)


@router.post("/studios/{id}/handoff")
def handoff(id: int, body: Handoff, db: DB, user: User):
    row = owned(db, user, ViralStudio, id)
    try:
        check_app(db, user.merchant, body.target)
    except BusinessError as exc:
        if exc.code == 20001:
            fail(10003)
        raise
    text = script(row)
    if body.target == "digital_human":
        target = digital_human.from_script(db, user, row.name, text)
    else:
        target = add(db, Conversation(merchant_id=user.merchant_id, title=row.name))
        db.add(MatrixScriptDraft(conversation_id=target.id, merchant_id=user.merchant_id, agent_id=user.agent_id,
                                 script_text=text))
    return {"target": body.target, "target_id": target.id}


def seed(db, merchant):
    if db.scalar(select(ViralStudio.id).filter_by(merchant_id=merchant.id).limit(1)) is None:
        if merchant.user.username == "coffee_direct":
            body = StudioIn(name="手冲咖啡试喝笔记", main_title="手冲咖啡为什么会发苦？", sub_title="先看看研磨刻度",
                            original_text="同一款咖啡豆，磨得太细会让水流变慢。今天把刻度调粗一格，试试这杯的口感。")
        else:
            body = StudioIn(name="阳台隔音改造实测", main_title="临街隔音窗怎么选", sub_title="展厅实测避坑指南",
                            original_text="很多人装阳台窗户只看玻璃厚度，其实型材密封结构也很重要，一起听听关窗前后的区别。")
        db.add(ViralStudio(merchant_id=merchant.id, agent_id=merchant.agent_id, **body.model_dump()))
