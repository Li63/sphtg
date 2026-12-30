from __future__ import annotations

import base64
import hashlib
import re
import time
import uuid
from pathlib import Path
from typing import Any

import httpx

from . import oss_storage
from .audio_utils import (
    async_convert_to_standard_wav,
    encode_wav_to_data_uri,
    validate_clone_sample,
    write_demo_tone_wav,
)
from .config import CACHE_DIR, DEFAULT_VC_MODEL, resolve_bailian_urls
from .db import Database, estimate_log_cost_cny


def normalize_question_key(text: str, knowledge_hash: str) -> str:
    clean = re.sub(r"[\s，。！？,.!?、~～]+", "", text.strip().lower())
    raw = f"{knowledge_hash}:{clean}"
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()


def text_audio_cache_key(voice: str, model: str, text: str) -> str:
    clean = re.sub(r"\s+", " ", text.strip())
    raw = f"{model}:{voice}:{clean}"
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()


def make_voice_prefix(display_name: str = "") -> str:
    """Create a Bailian-compliant ASCII voice prefix (<= 10 chars, lowercase alnum)."""
    ascii_part = re.sub(r"[^a-z0-9]", "", display_name.lower())[:3]
    rand_part = uuid.uuid4().hex[:6]
    prefix = f"v{ascii_part}{rand_part}"[:10]
    return prefix


class BailianClient:
    """
    Alibaba Cloud Bailian (DashScope) async client supporting:
      - LLM Q&A + copy polishing (`qwen-flash` / `qwen-plus` / `qwen-max`)
      - Dual-track TTS (`qwen3-tts-flash` built-in voices + `qwen3-tts-vc-*` cloned voices)
      - Voice enrollment (`qwen-voice-enrollment`) via OSS public HTTPS URL or Base64 Data URI fallback
      - Voice-isolated local 48kHz WAV cache & cost estimation
    """

    def __init__(self, db: Database) -> None:
        self.db = db

    def _endpoints(self, region: str, workspace_id: str = "") -> dict[str, str]:
        return resolve_bailian_urls(region, workspace_id)

    @staticmethod
    def _build_headers(api_key: str, workspace_id: str = "") -> dict[str, str]:
        headers = {
            "Authorization": f"Bearer {api_key}",
            "Content-Type": "application/json",
        }
        ws = (workspace_id or "").strip()
        if ws:
            headers["X-DashScope-WorkSpace"] = ws
        return headers

    def resolve_voice_target(
        self,
        settings: dict[str, Any],
        voice_spec: str | None = None,
    ) -> dict[str, Any]:
        """
        Resolve target TTS voice & model from explicit `voice_spec` or global settings.
        `voice_spec` formats:
          - "builtin:<voice_name>" (e.g. "builtin:Cherry")
          - "cloned:<db_id>" (e.g. "cloned:3")
          - "<voice_name>" (legacy built-in voice name, e.g. "Cherry")
          - None / "" -> follow `settings["tts_voice_type"]` & `tts_cloned_voice_id` / `tts_voice`
        """
        builtin_model = str(settings.get("tts_model") or "qwen3-tts-flash").strip()
        builtin_voice = str(settings.get("tts_voice") or "Cherry").strip()

        spec = (voice_spec or "").strip()
        if spec.startswith("cloned:"):
            raw_id = spec.split(":", 1)[1].strip()
            try:
                vid = int(raw_id)
            except ValueError as exc:
                raise ValueError(f"无效的克隆音色标识：{spec}") from exc
            cv = self.db.get_cloned_voice(vid)
            if not cv:
                raise ValueError(f"克隆音色不存在（ID={vid}）")
            return {
                "voice_type": "cloned",
                "voice_id": str(cv["provider_voice_id"]),
                "model": str(cv.get("target_model") or settings.get("vc_target_model") or DEFAULT_VC_MODEL),
                "display_name": f"{cv['name']} (克隆)",
                "cache_voice_key": f"cloned:{cv['id']}:{cv['provider_voice_id']}",
                "region": str(cv.get("region") or settings.get("bailian_region") or "cn-beijing"),
                "cloned_voice_db_id": cv["id"],
            }

        if spec.startswith("builtin:"):
            vname = spec.split(":", 1)[1].strip() or builtin_voice
            return {
                "voice_type": "builtin",
                "voice_id": vname,
                "model": builtin_model,
                "display_name": vname,
                "cache_voice_key": f"builtin:{vname}",
                "region": str(settings.get("bailian_region") or "cn-beijing"),
                "cloned_voice_db_id": 0,
            }

        if spec:
            return {
                "voice_type": "builtin",
                "voice_id": spec,
                "model": builtin_model,
                "display_name": spec,
                "cache_voice_key": f"builtin:{spec}",
                "region": str(settings.get("bailian_region") or "cn-beijing"),
                "cloned_voice_db_id": 0,
            }

        # Follow global settings
        if str(settings.get("tts_voice_type") or "builtin") == "cloned":
            cid = int(settings.get("tts_cloned_voice_id") or 0)
            if cid > 0:
                cv = self.db.get_cloned_voice(cid)
                if cv:
                    return {
                        "voice_type": "cloned",
                        "voice_id": str(cv["provider_voice_id"]),
                        "model": str(cv.get("target_model") or settings.get("vc_target_model") or DEFAULT_VC_MODEL),
                        "display_name": f"{cv['name']} (克隆)",
                        "cache_voice_key": f"cloned:{cv['id']}:{cv['provider_voice_id']}",
                        "region": str(cv.get("region") or settings.get("bailian_region") or "cn-beijing"),
                        "cloned_voice_db_id": cv["id"],
                    }

        return {
            "voice_type": "builtin",
            "voice_id": builtin_voice,
            "model": builtin_model,
            "display_name": builtin_voice,
            "cache_voice_key": f"builtin:{builtin_voice}",
            "region": str(settings.get("bailian_region") or "cn-beijing"),
            "cloned_voice_db_id": 0,
        }

    async def enroll_cloned_voice(
        self,
        *,
        sample_wav: Path,
        display_name: str,
        settings: dict[str, Any],
        target_model: str | None = None,
        oss_url: str = "",
    ) -> dict[str, Any]:
        """
        Enroll a custom voice clone via Bailian `qwen-voice-enrollment`.
        - Uses OSS public HTTPS URL when OSS is configured (or `oss_url` supplied).
        - Automatically falls back to Base64 Data URI when OSS is not enabled.
        """
        dur_ms, _ = validate_clone_sample(sample_wav)
        api_key = str(settings.get("bailian_api_key") or "").strip()
        if not api_key:
            raise ValueError("请先在「AI与门店配置」中填写阿里云百炼 API Key 后再进行声音克隆")

        region = str(settings.get("bailian_region") or "cn-beijing").strip()
        workspace_id = str(settings.get("bailian_workspace_id") or "").strip()
        chosen_model = (target_model or str(settings.get("vc_target_model") or DEFAULT_VC_MODEL)).strip()
        prefix = make_voice_prefix(display_name)

        sample_url = oss_url.strip()
        transport = "oss_url"
        if not sample_url and oss_storage.is_configured(settings):
            obj_key = oss_storage.build_ascii_object_key(
                str(settings.get("oss_prefix") or "live-studio"),
                "voice-samples",
                ".wav",
            )
            sample_url = await oss_storage.upload_bytes(
                obj_key,
                sample_wav.read_bytes(),
                "audio/wav",
                settings,
            )

        if sample_url:
            audio_ref = sample_url
            transport = "oss_url"
        else:
            audio_ref = encode_wav_to_data_uri(sample_wav)
            transport = "data_uri"

        url = self._endpoints(region, workspace_id)["voice_enroll_url"]
        payload = {
            "model": "qwen-voice-enrollment",
            "input": {
                "action": "create",
                "target_model": chosen_model,
                "preferred_name": prefix,
                "audio": {
                    "data": audio_ref,
                },
            },
        }

        t0 = time.monotonic()
        try:
            async with httpx.AsyncClient(timeout=45.0) as client:
                resp = await client.post(
                    url,
                    headers=self._build_headers(api_key, workspace_id),
                    json=payload,
                )
            if resp.status_code >= 400:
                raise RuntimeError(f"百炼声音复刻失败 HTTP {resp.status_code}: {resp.text[:260]}")
            data = resp.json()
            output = data.get("output") or {}
            provider_voice_id = str(output.get("voice") or output.get("voice_id") or "").strip()
            if not provider_voice_id:
                raise RuntimeError(f"百炼声音复刻未返回 voice_id: {str(data)[:240]}")

            elapsed = int((time.monotonic() - t0) * 1000)
            self.db.add_usage_log(
                kind="voice_enroll",
                model=chosen_model,
                source=transport,
                status="success",
                elapsed_ms=elapsed,
                detail=f"克隆音色 {display_name} -> {provider_voice_id} ({transport})",
            )
            return {
                "provider_voice_id": provider_voice_id,
                "prefix": prefix,
                "target_model": chosen_model,
                "region": region,
                "sample_url": sample_url,
                "duration_ms": dur_ms,
                "transport": transport,
            }
        except Exception as exc:
            elapsed = int((time.monotonic() - t0) * 1000)
            self.db.add_usage_log(
                kind="voice_enroll",
                model=chosen_model,
                source=transport,
                status="error",
                elapsed_ms=elapsed,
                detail=f"声音复刻失败: {exc}",
            )
            raise

    async def generate_reply(
        self,
        *,
        comment: str,
        nickname: str,
        settings: dict[str, Any],
        source: str = "live",
    ) -> tuple[str, bool]:
        """
        Generate an oral reply based on store knowledge.
        Returns (reply_text, from_reply_cache).
        """
        knowledge = str(settings.get("store_knowledge") or "").strip()
        knowledge_hash = hashlib.sha256(knowledge.encode("utf-8")).hexdigest()[:16]
        q_key = normalize_question_key(comment, knowledge_hash)

        if settings.get("reply_cache_enabled", True):
            cached = self.db.find_reply_entry(q_key)
            if cached:
                self.db.add_usage_log(
                    kind="chat",
                    model=str(settings.get("bailian_model") or "qwen-flash"),
                    source=source,
                    status="success",
                    cache_hit=True,
                    detail=f"命中回复库: {comment[:40]}",
                )
                return str(cached["answer"]), True

        api_key = str(settings.get("bailian_api_key") or "").strip()
        model = str(settings.get("bailian_model") or "qwen-flash").strip()
        region = str(settings.get("bailian_region") or "cn-beijing").strip()
        workspace_id = str(settings.get("bailian_workspace_id") or "").strip()
        max_chars = max(20, min(150, int(settings.get("max_reply_chars") or 60)))
        fallback = str(settings.get("fallback_reply") or "收到你的留言啦，可以点下方客服咨询哦！").strip()

        if not api_key:
            demo = f"感谢关注，关于“{comment[:18]}”，请先在配置区填入阿里云百炼 API Key，即可实时根据门店资料专业口播解答！"
            return demo[:max_chars], False

        style_prompt = str(settings.get("style_prompt") or "").strip()
        system_prompt = (
            f"{style_prompt}\n\n"
            f"【门店资料】\n{knowledge}\n\n"
            f"【强制要求】\n"
            f"1. 仅输出一段适合直接语音播报的自然中文口语，总字数严格控制在 {max_chars} 字以内。\n"
            f"2. 用短句和自然的逗号停顿表达，适当带一点真实主播的口语衔接（如“嗯、对的、其实呢、哈、哦”），切忌书面语和机器人腔。\n"
            f"3. 不要输出任何括号动作、Markdown、列表符号或表情。\n"
            f"4. 门店资料未提及的价格或承诺严禁编造，仅在完全未提及时才参考兜底话术：{fallback}"
        )

        payload = {
            "model": model,
            "messages": [
                {"role": "system", "content": system_prompt},
                {"role": "user", "content": f"观众（{nickname or '朋友'}）留言：{comment}"},
            ],
            "temperature": 0.4,
            "max_tokens": 160,
        }

        t0 = time.monotonic()
        url = self._endpoints(region, workspace_id)["chat_url"]
        try:
            async with httpx.AsyncClient(timeout=20.0) as client:
                resp = await client.post(
                    url,
                    headers=self._build_headers(api_key, workspace_id),
                    json=payload,
                )
                resp.raise_for_status()
                data = resp.json()

            elapsed = int((time.monotonic() - t0) * 1000)
            choices = data.get("choices") or []
            answer = ""
            if choices:
                answer = str((choices[0].get("message") or {}).get("content") or "").strip()
            answer = re.sub(r"[*#`\[\]\n\r]+", " ", answer).strip()
            if not answer:
                answer = fallback
            if len(answer) > max_chars + 15:
                answer = answer[:max_chars].rstrip("，,、 ") + "。"

            usage = data.get("usage") or {}
            self.db.add_usage_log(
                kind="chat",
                model=model,
                source=source,
                status="success",
                input_tokens=int(usage.get("prompt_tokens") or 0),
                output_tokens=int(usage.get("completion_tokens") or 0),
                elapsed_ms=elapsed,
                cache_hit=False,
                detail=f"{comment[:30]} -> {answer[:40]}",
            )
            if settings.get("reply_cache_enabled", True):
                self.db.upsert_reply_entry(q_key, comment, answer, source="ai")
            return answer, False
        except Exception as exc:
            elapsed = int((time.monotonic() - t0) * 1000)
            self.db.add_usage_log(
                kind="chat",
                model=model,
                source=source,
                status="error",
                elapsed_ms=elapsed,
                detail=f"LLM 调用失败: {exc}",
            )
            return fallback, False

    async def organize_script_or_knowledge(
        self,
        *,
        raw_text: str,
        mode: str,
        settings: dict[str, Any],
    ) -> str:
        """AI helper to polish live speech copy or organize 7-element store knowledge."""
        api_key = str(settings.get("bailian_api_key") or "").strip()
        if not api_key:
            raise ValueError("请先在「AI与门店配置」中填写阿里云百炼 API Key")

        model = str(settings.get("bailian_model") or "qwen-flash").strip()
        region = str(settings.get("bailian_region") or "cn-beijing").strip()
        workspace_id = str(settings.get("bailian_workspace_id") or "").strip()

        if mode == "knowledge":
            sys_prompt = (
                "请将用户提供的零散门店信息整理成清晰的 7 要素结构化门店资料："
                "门店名称、门店地址、营业时间、主营业务、价格说明、活动规则、预约/售后说明。"
                "不要编造用户未提供的价格或优惠，缺失项标注【待补充】。"
            )
        else:
            sys_prompt = (
                "你是一名资深抖音带货/本地生活口播文案师。"
                "请将用户的要点改写成一段极其自然、像真人面对面聊天一样有呼吸感和语气停顿的直播口播话术（120~260字，纯口语无排版符号）。"
                "要求：多用 8~16 字的短句，善用逗号和省略号制造自然断句与换气节奏，可适当加入“大家听一下哈、其实呢、说白了、对不对”等真实口语词，避免一口气念到底的书面播音腔。"
            )

        t0 = time.monotonic()
        url = self._endpoints(region, workspace_id)["chat_url"]
        async with httpx.AsyncClient(timeout=25.0) as client:
            resp = await client.post(
                url,
                headers=self._build_headers(api_key, workspace_id),
                json={
                    "model": model,
                    "messages": [
                        {"role": "system", "content": sys_prompt},
                        {"role": "user", "content": raw_text},
                    ],
                    "temperature": 0.6,
                },
            )
            resp.raise_for_status()
            data = resp.json()

        elapsed = int((time.monotonic() - t0) * 1000)
        usage = data.get("usage") or {}
        content = str((data["choices"][0]["message"]["content"]) or "").strip()
        self.db.add_usage_log(
            kind="text",
            model=model,
            source=f"polish_{mode}",
            status="success",
            input_tokens=int(usage.get("prompt_tokens") or 0),
            output_tokens=int(usage.get("completion_tokens") or 0),
            elapsed_ms=elapsed,
            detail=f"AI 整理({mode}): {len(content)}字",
        )
        return content

    async def synthesize_tts(
        self,
        *,
        text: str,
        settings: dict[str, Any],
        voice_override: str | None = None,
        voice_spec: str | None = None,
        target_path: Path | None = None,
        use_cache: bool = True,
        source: str = "live",
    ) -> tuple[Path, int, bool]:
        """
        Synthesize speech using either built-in Bailian voice (`qwen3-tts-flash`)
        or cloned voice (`qwen3-tts-vc-*`), normalized asynchronously to 48kHz mono WAV.
        Returns (wav_path, duration_ms, cache_hit).
        """
        clean_text = text.strip()
        if not clean_text:
            raise ValueError("合成文案不能为空")

        effective_spec = voice_spec if voice_spec is not None else voice_override
        target = self.resolve_voice_target(settings, effective_spec)
        voice_id = target["voice_id"]
        model = target["model"]
        region = target["region"]
        cache_voice_key = target["cache_voice_key"]
        display_name = target["display_name"]
        workspace_id = str(settings.get("bailian_workspace_id") or "").strip()
        api_key = str(settings.get("bailian_api_key") or "").strip()

        c_key = text_audio_cache_key(cache_voice_key, model, clean_text)
        if use_cache and target_path is None:
            cached = self.db.get_cached_audio(c_key)
            if cached:
                self.db.add_usage_log(
                    kind="tts",
                    model=model,
                    source=source,
                    status="success",
                    characters=len(clean_text),
                    cache_hit=True,
                    detail=f"命中音频缓存({display_name}): {clean_text[:30]}",
                )
                return Path(cached["file_path"]), int(cached["duration_ms"]), True

        out_path = target_path or (CACHE_DIR / f"{c_key}.wav")

        if not api_key:
            # Demo mode chime audio so rehearsal works even before adding Bailian key
            dur_ms, _ = write_demo_tone_wav(out_path, duration_ms=max(1000, min(3500, len(clean_text) * 120)))
            return out_path, dur_ms, False

        t0 = time.monotonic()
        url = self._endpoints(region, workspace_id)["tts_url"]
        tts_input: dict[str, Any] = {
            "text": clean_text,
            "voice": voice_id,
        }
        if target["voice_type"] == "builtin":
            tts_input["language_type"] = "Chinese"
        payload = {
            "model": model,
            "input": tts_input,
        }

        raw_tmp = out_path.parent / f".{out_path.stem}.{uuid.uuid4().hex[:10]}.raw.audio"
        try:
            async with httpx.AsyncClient(timeout=30.0) as client:
                resp = await client.post(
                    url,
                    headers=self._build_headers(api_key, workspace_id),
                    json=payload,
                )
                if resp.status_code >= 400:
                    raise RuntimeError(f"HTTP {resp.status_code}: {resp.text[:240]}")
                data = resp.json()

                audio_info = (data.get("output") or {}).get("audio") or {}
                audio_url = audio_info.get("url")
                audio_b64 = audio_info.get("data")

                out_path.parent.mkdir(parents=True, exist_ok=True)
                if audio_url:
                    dl = await client.get(audio_url)
                    dl.raise_for_status()
                    raw_tmp.write_bytes(dl.content)
                elif audio_b64:
                    raw_tmp.write_bytes(base64.b64decode(audio_b64))
                else:
                    raise RuntimeError(f"百炼 TTS 未返回音频数据: {str(data)[:240]}")

            dur_ms, file_size = await async_convert_to_standard_wav(raw_tmp, out_path)
            elapsed = int((time.monotonic() - t0) * 1000)

            usage = data.get("usage") or {}
            chars = int(usage.get("characters") or len(clean_text))
            self.db.add_usage_log(
                kind="tts",
                model=model,
                source=source,
                status="success",
                characters=chars,
                elapsed_ms=elapsed,
                cache_hit=False,
                detail=f"{display_name}: {clean_text[:35]}",
            )
            if use_cache and target_path is None:
                self.db.save_cached_audio(
                    cache_key=c_key,
                    voice_name=cache_voice_key,
                    text=clean_text,
                    file_path=str(out_path),
                    duration_ms=dur_ms,
                    file_size=file_size,
                )
            return out_path, dur_ms, False
        except Exception as exc:
            elapsed = int((time.monotonic() - t0) * 1000)
            self.db.add_usage_log(
                kind="tts",
                model=model,
                source=source,
                status="error",
                elapsed_ms=elapsed,
                detail=f"TTS 失败({display_name}): {exc}",
            )
            raise
        finally:
            raw_tmp.unlink(missing_ok=True)

    async def test_connection(self, settings: dict[str, Any]) -> dict[str, Any]:
        api_key = str(settings.get("bailian_api_key") or "").strip()
        if not api_key:
            return {"ok": False, "message": "未填写百炼 API Key"}
        region = str(settings.get("bailian_region") or "cn-beijing").strip()
        workspace_id = str(settings.get("bailian_workspace_id") or "").strip()
        model = str(settings.get("bailian_model") or "qwen-flash").strip()
        url = self._endpoints(region, workspace_id)["chat_url"]
        t0 = time.monotonic()
        try:
            async with httpx.AsyncClient(timeout=15.0) as client:
                resp = await client.post(
                    url,
                    headers=self._build_headers(api_key, workspace_id),
                    json={
                        "model": model,
                        "messages": [{"role": "user", "content": "请回复：连接正常"}],
                        "max_tokens": 16,
                    },
                )
                if resp.status_code >= 400:
                    return {"ok": False, "message": f"百炼返回错误 HTTP {resp.status_code}: {resp.text[:180]}"}
                data = resp.json()
            ms = int((time.monotonic() - t0) * 1000)
            reply = str((data["choices"][0]["message"]["content"]) or "").strip()
            return {"ok": True, "message": f"连接成功（{ms}ms），模型回复：{reply}"}
        except Exception as exc:
            return {"ok": False, "message": f"连接异常：{exc}"}


__all__ = [
    "BailianClient",
    "estimate_log_cost_cny",
    "make_voice_prefix",
    "normalize_question_key",
    "text_audio_cache_key",
]
