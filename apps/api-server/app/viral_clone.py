"""Persist the six viral-clone steps and hand off scripts without submitting a second job."""
import re
from math import ceil
from typing import Literal

from fastapi import APIRouter
from pydantic import AliasChoices, BaseModel, Field, field_validator
from sqlalchemy import JSON, ForeignKey, inspect, select, text
from sqlalchemy.orm import Mapped, mapped_column

from . import ai_providers, billing, core, creative_media, digital_human
from .commerce import Name, add
from .core import Base, BusinessError, check_app, fail, stamp
from .creative_jobs import note_revision, run_media, run_text, start, visible
from .digital_human import DB, Owned, User, audio_path, expiry, owned, public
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
    prompt_template_key: Mapped[str] = mapped_column(default="boss_ip")
    merchant_industry: Mapped[str] = mapped_column(default="")
    merchant_store_name: Mapped[str] = mapped_column(default="")
    merchant_product: Mapped[str] = mapped_column(default="")
    merchant_selling_points: Mapped[str] = mapped_column(default="")
    target_audience: Mapped[str] = mapped_column(default="")
    analysis_json: Mapped[dict] = mapped_column(JSON, default=dict)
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
    }
    for name, definition in definitions.items():
        if name not in columns:
            db.execute(text(f"ALTER TABLE viral_clone_studios ADD COLUMN {name} {definition}"))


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
