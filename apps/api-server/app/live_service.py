"""Adapters between the original broadcast engine, pricing ledger and tenant media."""
import asyncio
from decimal import Decimal
from hashlib import sha256
from io import BytesIO
from pathlib import Path
import re
from tempfile import TemporaryDirectory
from uuid import uuid4
import wave

from sqlalchemy import select

from .assets import get_asset, reference, save_asset
from .billing import Spec, fail_task, finish_task, start_task
from .core import BusinessError, fail, money, project_config
from .live_models import (Clip, Config, KeywordGroup, Reply, ReplyAudio, Reuse, Usage, Voice,
                          add, owned, public)
from .live_studio.audio_utils import convert_to_standard_wav, validate_clone_sample
from .live_studio.bailian import normalize_question_key, text_audio_cache_key
from .live_studio.config import BAILIAN_VOICES, DEFAULT_VC_MODEL
from .live_studio.db import DEFAULT_SETTINGS, DEFAULT_STYLE_PROMPT
from .live_studio.engine import BroadcastEngine
from .providers import MockLive, provider


DEFAULTS = {
    "ai_reply_enabled": False, "voice_spec": "builtin:Cherry", "store_knowledge": "",
    "style_prompt": DEFAULT_STYLE_PROMPT, "fallback_reply": "具体情况请联系门店确认。",
    "avoid_keywords": [], "avoid_match_type": "contains", "reply_delay_sec": 0,
    "max_reply_chars": 100, "preload_next_audio": True, "reply_interrupt_mode": "natural_pause",
}
SECTIONS = ("门店名称", "门店地址", "营业时间", "主营业务", "价格说明", "活动规则", "预约/售后说明")


def settings(db, mid):
    config = db.scalar(select(Config).filter_by(merchant_id=mid))
    return {**DEFAULTS, **(config.settings if config else {})}


def knowledge_sections(text):
    """Preserve unlabeled source material; missing facts remain explicitly unknown."""
    sections = dict.fromkeys(SECTIONS, "【待补充】")
    unlabelled = []
    for line in text.splitlines():
        line = line.strip(" \t#*-")
        if not line:
            continue
        match = re.match(r"^(?:\d+[.、]\s*)?([^：:]+)[：:]\s*(.+)$", line)
        if match and match[1] in sections:
            sections[match[1]] = match[2]
        else:
            unlabelled.append(line)
    result = "\n".join(f"{k}：{v}" for k, v in sections.items())
    if unlabelled:
        result += "\n补充资料：" + " ".join(unlabelled)
    return result


def voice_target(db, merchant, spec):
    if spec.startswith("cloned:") and spec[7:].isdigit() and len(spec) < 26:
        voice = owned(db, Voice, merchant.id, int(spec[7:]))
        if voice.service_source != project_config(db, merchant, "live")["service_source"]:
            fail(40001, "该音色与当前百炼服务来源不一致，请重新选择")
        if voice.is_mock != isinstance(provider(db, merchant), MockLive):
            fail(40001, "演示音色与正式克隆音色不可混用")
        return voice.provider_voice_id
    if spec.removeprefix("builtin:") not in {v["id"] for v in BAILIAN_VOICES}:
        fail(40001, "未知的直播音色")
    return "builtin:" + spec.removeprefix("builtin:")


def standard_audio(content, clone=False):
    if not content:
        fail(40001, "请上传音频文件")
    if not (content.startswith((b"RIFF", b"ID3", b"OggS", b"fLaC", b"\x1aE\xdf\xa3"))
            or content[4:8] == b"ftyp" or content[:1] == b"\xff"):
        fail(40001, "请选择有效的音频文件")
    with TemporaryDirectory() as tmp:
        src = Path(tmp, "upload")
        out = Path(tmp, "sample.wav")
        src.write_bytes(content)
        try:
            convert_to_standard_wav(src, out)
            if clone:
                validate_clone_sample(out)
            return out.read_bytes()
        except (ValueError, RuntimeError, OSError, wave.Error) as exc:
            fail(40001, str(exc) if isinstance(exc, ValueError) else "音频格式不正确或无法转码")


def duration(audio):
    with wave.open(BytesIO(audio), "rb") as w:
        ms = w.getnframes() * 1000 // w.getframerate()
        if ms < 1:
            fail(40001, "音频内容为空")
        return ms


def store_clip(db, merchant, name, clip_type, audio, text="", voice_spec="", asset=None):
    ms = duration(audio)
    asset = asset or save_asset(db, merchant, name + ".wav", "audio", audio)
    clip = add(db, Clip, merchant.id, agent_id=merchant.agent_id, name=name, clip_type=clip_type,
               text=text, voice_spec=voice_spec,
               asset_id=asset.id, duration_ms=ms, audio_url=asset.url, checksum=sha256(audio).hexdigest())
    reference(db, merchant.id, asset.id, "live_audio_clip", clip.id)
    return public(clip)


def tts_model(voice_spec):
    return DEFAULT_VC_MODEL if voice_spec.startswith("cloned:") else DEFAULT_SETTINGS["tts_model"]


def metered(db, merchant, usage_type, source, operation, scene_id=None, *, voice_spec=""):
    """Each provider call has an independent task, ledger, usage record and failure refund."""
    specs = select(Spec).filter_by(app_code="live", service_type=usage_type)
    if usage_type == "tts":
        specs = specs.filter_by(model_code=tts_model(voice_spec))
    spec = db.scalar(specs.order_by(Spec.id))
    if not spec:
        fail(20005, "直播服务尚未定价")
    key = db.info.get("idempotency_key", "")
    db.info["idempotency_key"] = sha256(f"{key or uuid4().hex}:{usage_type}".encode()).hexdigest()
    try:
        task = start_task(db, merchant, spec, scene_id=scene_id)
    finally:
        db.info["idempotency_key"] = key
    if task.status == "failed":
        fail(40001, task.failure_reason, {"task_id": task.task_id})
    if task.status == "completed":
        return {**task.outputs[0], "task_id": task.task_id, "billed_points": money(task.charged_points)}
    usage = add(db, Usage, merchant.id, scene_id=scene_id, usage_type=usage_type, source=source,
                model_code=spec.model_code, service_source=task.service_source, quantity=1,
                billing_unit=spec.billing_unit, billed_points=task.charged_points,
                task_id=task.task_id, status="success")
    try:
        api = provider(db, merchant)
        output = operation(api)
    except Exception as exc:
        # Never propagate a vendor exception (may contain keys, headers and URLs).
        usage.status, usage.billed_points = "failed", Decimal("0")
        reason = exc.message if isinstance(exc, BusinessError) else "直播服务调用失败，已全额退回算力"
        fail_task(db, task, reason)
        fail(exc.code if isinstance(exc, BusinessError) else 40001, reason, {"task_id": task.task_id}, persist=True)
    finish_task(db, task, [output], provider="mock" if isinstance(api, MockLive) else "bailian")
    usage.service_source = task.service_source
    return {**output, "task_id": task.task_id, "billed_points": money(task.charged_points)}


_PRICE = re.compile(r"多少钱|多钱|报价|价[格钱位]|总价|费用|收费|几[元块]|预算|要花|售价|怎么卖|造价|单价|成本")
_AMOUNT = re.compile(r"(?:[¥￥]\s*\d[\d.]*|[\d.一二三四五六七八九十百千万两]+\s*(?:元|块|万))")
_WEEKDAY = re.compile(r"(?:周|星期|礼拜)([一二三四五六日天])")
_TIME = re.compile(r"(?:今[天晚]|明[天早晚]|后天|下周|本周|周末|[上下]午|晚上|早上|"
                   r"[\d一二三四五六七八九十两]+(?:[:：]\d{2}|点(?:半|钟)?|号|月|日))")
_BOOK = re.compile(r"档期|上门|预约|量[窗尺]|安装时间|什么时候|几[点号时]|哪天|有空|有时间|能来|能到|多久")
_COMMITMENT = re.compile(r"(?:保证|一定|马上|准时|肯定|已经安排|已预约|已为您预约|随时可以|包安装|当天送达)")


def normalize_weekdays(text):
    return _WEEKDAY.sub(lambda m: "周" + m[1].replace("天", "日"), text)


def unsupported(question, knowledge):
    if not knowledge.strip():
        return True
    if _PRICE.search(question):
        if not _AMOUNT.search(knowledge):
            return True
        if re.search(r"总价|我家|装完|一共|合计|全包", question) and not re.search(r"总价|合计|全包价", knowledge):
            return True
    if _WEEKDAY.search(question) or _TIME.search(question) or _BOOK.search(question):
        knowledge = normalize_weekdays(knowledge)
        query = normalize_weekdays(question)
        if any(match[0] not in knowledge for match in _WEEKDAY.finditer(query)):
            return True
        if any(fragment not in knowledge for fragment in _TIME.findall(query)):
            return True
        if _BOOK.search(query) and not re.search(r"可(?:以)?预约|可上门|可量尺|有空|有档期|可安排|预约时间", knowledge):
            return True
        if re.search(r"几点|几时|几号|何时|什么时候|多久|档期", query) and not _TIME.search(knowledge):
            return True
    return False


_DAY_GROUP = re.compile(r"周[一二三四五六日](?:\s*[、和及与或]\s*周[一二三四五六日])*")
_CLOSED = re.compile(r"闭店|店休|休息|休店|歇业|停业|打烊|休业|"
                     r"(?:不|无法|不能|暂停|暂不|停止)(?:可(?:以)?|能|接受|提供|支持|对外)?"
                     r"(?:营业|开门|开放|接待|预约|预订|预定|上门|量尺|安排|约)+")
_AVAILABLE = re.compile(r"营业|开门|开放|接待|预约|预订|预定|上门|量尺|可约|能约|可安排|有档期|欢迎到店")
_EXCLUDED_DAY = re.compile(r"(?:不是|并非|不含|不包括|不包含|除了?|排除)\s*(?:每个?|本|这)?$")


def weekday_conflict(answer, knowledge, question):
    def clauses(text):
        # Keep predicates on both sides of a date, without carrying a preceding
        # day's predicate across the comma in “周六可预约，周日休息”.
        for sentence in re.split(r"[。！？；;\n]", text):
            days = set()
            for clause in re.split(r"[，,]", sentence):
                groups = list(_DAY_GROUP.finditer(clause))
                if not groups and days:
                    yield days, clause
                for index, group in enumerate(groups):
                    days = {m[0] for m in _WEEKDAY.finditer(group[0])}
                    prefix = clause[:group.start()] if index == 0 else ""
                    end = groups[index + 1].start() if index + 1 < len(groups) else len(clause)
                    if _EXCLUDED_DAY.search(prefix):
                        prefix = ""
                    yield days, prefix + clause[group.end():end]

    closed = set()
    for days, statement in clauses(knowledge):
        if _CLOSED.search(statement):
            closed.update(days)
    if not closed:
        return False
    claims = list(clauses(answer))
    if not claims:
        # A short answer such as “可以预约” can inherit the day from the question.
        claims = [({m[0] for m in _WEEKDAY.finditer(normalize_weekdays(question))}, answer)]
    return any(days & closed and _AVAILABLE.search(_CLOSED.sub("", statement))
               for days, statement in claims)


def ungrounded_answer(answer, knowledge, question=""):
    # Even a seemingly harmless question can elicit a fabricated quote or firm booking.
    answer, knowledge = normalize_weekdays(answer), normalize_weekdays(knowledge)
    terms = _AMOUNT.findall(answer) + _TIME.findall(answer) + _COMMITMENT.findall(answer)
    terms.extend(match[0] for match in _WEEKDAY.finditer(answer))
    return any(term not in knowledge for term in terms) or weekday_conflict(answer, knowledge, question)


class SceneEngine(BroadcastEngine):
    """One invocation per comment. The legacy matcher never sees another scene's rules."""
    def __init__(self, db, merchant, scene, source, with_audio):
        # BroadcastEngine delegates to its database adapter and Bailian speech adapter.
        super().__init__(db=self, bailian=self, livekit=None)
        self.session, self.merchant, self.scene = db, merchant, scene
        self.source, self.with_audio = source, with_audio
        self.cfg = settings(db, merchant.id)
        self.cfg["ai_reply_enabled"] &= scene.ai_reply_enabled
        self.cfg["reply_interrupt_mode"] = scene.interrupt_mode
        self.matched, self.audio, self.qa, self.tts_error = None, {}, {}, None
        self.fallback = False
        self.cached = None
        # Keep cached mock content out of a real broadcast, including when the
        # merchant changes channel accounts without changing the built-in voice.
        config = project_config(db, merchant, "live")
        channel = (isinstance(provider(db, merchant), MockLive), merchant.agent_id,
                   config["service_source"], config.get("region"), config.get("workspace_id"),
                   config.get("api_key"))
        self.channel_id = sha256(repr(channel).encode()).hexdigest()
        self.basis = repr((self.channel_id, self.cfg["store_knowledge"], self.cfg["style_prompt"],
                           self.cfg["fallback_reply"], self.cfg["max_reply_chars"]))

    def get_settings(self):
        return self.cfg

    def list_keyword_groups(self):
        groups = [public(owned(self.session, KeywordGroup, self.merchant.id, gid))
                  for gid in self.scene.keyword_group_ids]
        return sorted(groups, key=lambda g: (-g["priority"], -g["id"]))

    def match_keyword_group(self, comment):
        hit = super().match_keyword_group(comment)
        if hit:
            self.matched = hit[0]
        else:
            # The PC engine gates its entire reply adapter (cache plus model) with one
            # flag. A cached answer may enter that adapter even in rules-only mode.
            self.cached = self.library_record(comment, self.basis)
            if self.cached:
                self.cfg["ai_reply_enabled"] = True
        return hit

    def library_record(self, question, basis, answer=None, source="ai"):
        if source == "rule":
            basis = f"{basis}:agent:{self.merchant.agent_id}"
        key = normalize_question_key(question, basis)
        db, mid = self.session, self.merchant.id
        record = db.scalar(select(Reply).filter_by(merchant_id=mid, scene_id=self.scene.id, cache_key=key))
        if record and source == "ai" and ungrounded_answer(record.answer, self.cfg["store_knowledge"], question):
            # Discard replies cached before the weekday guard was introduced.
            db.delete(record)
            db.flush()
            record = None
        if record:
            record.call_count += 1
            if source == "ai":
                record.reuse_count += 1
                add(db, Reuse, mid, scene_id=self.scene.id)
                record.source = "reuse"
            elif answer:
                record.answer = answer
        elif answer:
            record = add(db, Reply, mid, agent_id=self.merchant.agent_id, question=question,
                         answer=answer, source=source,
                         scene_id=self.scene.id, cache_key=key)
        return record

    async def generate_reply(self, *, comment, **kwargs):
        if self.cached:
            return self.cached.answer, True
        knowledge, style = self.cfg["store_knowledge"], self.cfg["style_prompt"]
        fallback = self.cfg["fallback_reply"]
        if unsupported(comment, knowledge):
            self.fallback = True
            return fallback, False

        def generate(api):
            answer = api.answer(comment, knowledge, style, fallback).strip()
            if not answer or answer == fallback or ungrounded_answer(answer, knowledge, comment):
                self.fallback = True
                answer = fallback
            return {"answer": answer[:self.cfg["max_reply_chars"]]}

        self.qa = await asyncio.to_thread(metered, self.session, self.merchant, "comment_qa",
                                          self.source, generate, self.scene.id)
        answer = self.qa["answer"]
        if not self.fallback:
            self.library_record(comment, self.basis, answer)
        return answer, False

    async def synthesize_tts(self, *, text, **kwargs):
        if not self.with_audio:
            # A text-only rehearsal must not invoke or bill speech synthesis.
            return None, 0, False
        try:
            self.audio = await asyncio.to_thread(self.speech, text[:self.cfg["max_reply_chars"]])
        except BusinessError as exc:
            self.tts_error = exc
            raise
        return None, self.audio["duration_ms"], self.audio["audio_cache_hit"]

    def speech(self, text):
        db, merchant = self.session, self.merchant
        voice_spec = self.cfg["voice_spec"]
        target = voice_target(db, merchant, voice_spec)
        key = text_audio_cache_key(target, f"{self.channel_id}:{self.scene.id}", text)
        cached = db.scalar(select(ReplyAudio).filter_by(merchant_id=merchant.id, cache_key=key))
        if cached:
            asset = get_asset(db, merchant.id, cached.asset_id)
            return {"audio_url": asset.url, "duration_ms": cached.duration_ms, "audio_cache_hit": True}

        def generate(api):
            audio = api.tts(text, target)
            ms = duration(audio)
            asset = save_asset(db, merchant, "直播回复.wav", "audio", audio)
            cache = add(db, ReplyAudio, merchant.id, cache_key=key, asset_id=asset.id, duration_ms=ms)
            reference(db, merchant.id, asset.id, "live_reply_audio", cache.id)
            return {"asset_id": asset.id, "audio_url": asset.url, "duration_ms": ms, "audio_cache_hit": False}

        return metered(db, merchant, "tts", self.source, generate, self.scene.id, voice_spec=voice_spec)

    async def reply(self, comment, nickname):
        result = await self.handle_comment(nickname=nickname, comment=comment, enqueue=False, source=self.source)
        if self.tts_error:
            if self.qa:
                # A completed provider call remains billable even when the separate
                # speech task cannot start. Persist its receipt, usage and cached answer.
                exc = self.tts_error
                data = {"task_id": self.qa["task_id"], "qa_task_id": self.qa["task_id"], **(exc.data or {})}
                fail(exc.code, exc.message, data, persist=True)
            raise self.tts_error
        status = result["status"]
        if status == "error":
            fail(40001, "直播回复音频生成失败")
        answer = result.get("reply", "")[:self.cfg["max_reply_chars"]]
        if self.matched:
            status = "keyword_hit"
            self.library_record(comment, "rule:" + str(self.matched["id"]), answer, source="rule")
        elif self.fallback:
            status = "fallback"
        elif status == "ok":
            status = "ai_generated" if self.qa else "cache_hit"
        points = sum((Decimal(part.get("billed_points", "0")) for part in (self.qa, self.audio)), Decimal(0))
        data = {"status": status, "matched_rule": self.matched, "reply_text": answer,
                "used_llm": bool(self.qa), "cache_hit": status == "cache_hit", "billed_points": money(points)}
        if self.qa:
            data["task_id"] = self.qa["task_id"]
        if self.audio:
            task = result["task"]
            data.update(audio_url=self.audio["audio_url"], duration_ms=self.audio["duration_ms"],
                        audio_cache_hit=self.audio["audio_cache_hit"], interrupt_mode=self.scene.interrupt_mode,
                        text=answer, kind=task["kind"], priority=task["priority"],
                        task_id=self.audio.get("task_id") or self.qa.get("task_id") or task["task_id"])
        return data
