from __future__ import annotations

import json
import sqlite3
from contextlib import contextmanager
from datetime import datetime
from pathlib import Path
from typing import Any, Iterator

from .config import DB_PATH, DEFAULT_VC_MODEL


DEFAULT_STORE_KNOWLEDGE = """门店名称：示例优选好物门店
门店地址：请填写您的详细地址或线上发货地
营业时间：每天 09:00 - 22:00
主营业务：请填写您的核心商品或服务
价格说明：直播间专属福利价，具体点击下方小黄车查看
活动规则：下单即享专属优惠，当天拍下 24 小时内发出
预约/售后说明：支持 7 天无理由退换，有疑问可随时联系在线客服"""

DEFAULT_STYLE_PROMPT = (
    "你是一名热情、真诚、接地气的抖音语音直播间主播。"
    "请严格依据【门店资料】用自然简短的口语直接回答观众问题，不要使用 Markdown、表情符号或分点编号。"
    "如果观众问的内容不在门店资料里，不要编造价格或承诺，自然引导观众点击小黄车或联系客服。"
)

DEFAULT_OCR_REGION: dict[str, Any] = {
    "monitor": 1,
    "left": 40,
    "top": 420,
    "width": 360,
    "height": 340,
    "interval_ms": 1200,
}

DEFAULT_SETTINGS: dict[str, Any] = {
    # Bailian LLM & TTS
    "bailian_api_key": "",
    "bailian_region": "cn-beijing",
    "bailian_workspace_id": "",
    "bailian_model": "qwen-flash",
    "tts_model": "qwen3-tts-flash",
    "tts_voice": "Cherry",
    "tts_voice_type": "builtin",  # builtin | cloned
    "tts_cloned_voice_id": 0,
    "vc_target_model": DEFAULT_VC_MODEL,
    # Alibaba Cloud OSS (optional advanced cloud storage)
    "oss_enabled": False,
    "oss_endpoint": "",
    "oss_bucket": "",
    "oss_access_key_id": "",
    "oss_access_key_secret": "",
    "oss_domain": "",
    "oss_prefix": "live-studio",
    # Live interaction & broadcast rules
    "ai_reply_enabled": True,
    "welcome_enabled": True,
    "welcome_window_seconds": 6,
    "welcome_cooldown_seconds": 120,
    "welcome_template": "欢迎 {names} 来到直播间，有什么想了解的直接打在公屏上哦！",
    "speech_interval_seconds": 2,
    "reply_interval_seconds": 2,
    "product_interval_seconds": 90,
    "preload_next_reply": True,
    "reply_interrupt_mode": "natural_pause",  # natural_pause | after_clip | immediate
    "reply_pause_ms_min": 450,
    "reply_pause_ms_max": 850,
    "natural_rhythm_enabled": True,
    "rhythm_pause_chance": 0.55,
    "max_reply_chars": 60,
    "fallback_reply": "收到你的留言啦，这个问题建议点下方客服咨询，马上为您解答哦！",
    "avoid_keywords": ["加微信", "私下交易", "返现", "最便宜", "第一", "国家级", "包治百病"],
    "avoid_match_type": "contains",
    "store_knowledge": DEFAULT_STORE_KNOWLEDGE,
    "style_prompt": DEFAULT_STYLE_PROMPT,
    "play_mode": "sequential",
    "active_group_id": 0,
    "reply_cache_enabled": True,
    # Default False so high-frequency keyword/reply-library TTS hits 0-cost WAV cache
    "reply_with_nickname": False,
    "room_title": "实景语音直播间",
    "webhook_token": "",
    "ocr_region": DEFAULT_OCR_REGION,
}


# Bailian reference pricing (CNY) for cost & savings estimation
_CHAT_PRICE_PER_1K: dict[str, tuple[float, float]] = {
    "qwen-flash": (0.00015, 0.0015),
    "qwen-plus": (0.0008, 0.0020),
    "qwen-max": (0.0024, 0.0096),
}


def estimate_log_cost_cny(kind: str, model: str, input_tokens: int, output_tokens: int, characters: int) -> float:
    m = (model or "").lower()
    if kind in ("chat", "text"):
        in_p, out_p = _CHAT_PRICE_PER_1K.get(m, (0.0003, 0.0015))
        return (max(0, input_tokens) / 1000.0) * in_p + (max(0, output_tokens) / 1000.0) * out_p
    if kind == "tts":
        # Cloned voice models typically cost ~¥0.20 / 10k chars; flash ~¥0.08 / 10k chars
        per_char = 0.00002 if ("vc" in m or "cosyvoice" in m) else 0.000008
        return max(0, characters) * per_char
    return 0.0


def now_iso() -> str:
    return datetime.now().strftime("%Y-%m-%d %H:%M:%S")


class Database:
    def __init__(self, db_path: Path | None = None) -> None:
        self.db_path = Path(db_path) if db_path else DB_PATH
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        self.init_schema()

    @contextmanager
    def connect(self) -> Iterator[sqlite3.Connection]:
        conn = sqlite3.connect(str(self.db_path), timeout=15)
        conn.row_factory = sqlite3.Row
        conn.execute("PRAGMA busy_timeout=15000;")
        conn.execute("PRAGMA foreign_keys=ON;")
        try:
            yield conn
            conn.commit()
        finally:
            conn.close()

    def init_schema(self) -> None:
        with self.connect() as conn:
            # Set WAL mode once during schema initialization (avoids per-connection lock churn on Windows)
            conn.execute("PRAGMA journal_mode=WAL;")
            conn.executescript(
                """
                CREATE TABLE IF NOT EXISTS settings (
                    key TEXT PRIMARY KEY,
                    value TEXT NOT NULL,
                    updated_at TEXT NOT NULL
                );

                CREATE TABLE IF NOT EXISTS audios (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    name TEXT NOT NULL,
                    category TEXT NOT NULL DEFAULT 'speech',
                    source_type TEXT NOT NULL DEFAULT 'tts',
                    source_text TEXT NOT NULL DEFAULT '',
                    voice_name TEXT NOT NULL DEFAULT '',
                    file_path TEXT NOT NULL,
                    oss_url TEXT NOT NULL DEFAULT '',
                    duration_ms INTEGER NOT NULL DEFAULT 0,
                    file_size INTEGER NOT NULL DEFAULT 0,
                    created_at TEXT NOT NULL
                );

                CREATE TABLE IF NOT EXISTS audio_groups (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    name TEXT NOT NULL,
                    play_mode TEXT NOT NULL DEFAULT 'sequential',
                    enabled INTEGER NOT NULL DEFAULT 1,
                    remark TEXT NOT NULL DEFAULT '',
                    created_at TEXT NOT NULL,
                    updated_at TEXT NOT NULL
                );

                CREATE TABLE IF NOT EXISTS audio_group_items (
                    group_id INTEGER NOT NULL,
                    audio_id INTEGER NOT NULL,
                    position INTEGER NOT NULL,
                    PRIMARY KEY (group_id, audio_id),
                    FOREIGN KEY (group_id) REFERENCES audio_groups(id) ON DELETE CASCADE,
                    FOREIGN KEY (audio_id) REFERENCES audios(id) ON DELETE CASCADE
                );

                CREATE TABLE IF NOT EXISTS keyword_groups (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    name TEXT NOT NULL,
                    priority INTEGER NOT NULL DEFAULT 5,
                    match_type TEXT NOT NULL DEFAULT 'contains',
                    keywords_json TEXT NOT NULL DEFAULT '[]',
                    replies_json TEXT NOT NULL DEFAULT '[]',
                    enabled INTEGER NOT NULL DEFAULT 1,
                    created_at TEXT NOT NULL,
                    updated_at TEXT NOT NULL
                );

                CREATE TABLE IF NOT EXISTS cloned_voices (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    name TEXT NOT NULL,
                    prefix TEXT NOT NULL DEFAULT '',
                    region TEXT NOT NULL DEFAULT 'cn-beijing',
                    target_model TEXT NOT NULL DEFAULT 'qwen3-tts-vc-2026-01-22',
                    provider_voice_id TEXT NOT NULL,
                    sample_path TEXT NOT NULL DEFAULT '',
                    sample_url TEXT NOT NULL DEFAULT '',
                    duration_ms INTEGER NOT NULL DEFAULT 0,
                    created_at TEXT NOT NULL
                );

                CREATE TABLE IF NOT EXISTS live_products (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    position INTEGER NOT NULL DEFAULT 1,
                    title TEXT NOT NULL,
                    price_text TEXT NOT NULL DEFAULT '',
                    audio_group_id INTEGER NOT NULL DEFAULT 0,
                    enabled INTEGER NOT NULL DEFAULT 1,
                    created_at TEXT NOT NULL,
                    updated_at TEXT NOT NULL
                );

                CREATE TABLE IF NOT EXISTS reply_entries (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    question_key TEXT NOT NULL UNIQUE,
                    question TEXT NOT NULL,
                    answer TEXT NOT NULL,
                    source TEXT NOT NULL DEFAULT 'ai',
                    enabled INTEGER NOT NULL DEFAULT 1,
                    hit_count INTEGER NOT NULL DEFAULT 1,
                    last_used_at TEXT NOT NULL,
                    created_at TEXT NOT NULL
                );

                CREATE TABLE IF NOT EXISTS reply_audio_cache (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    cache_key TEXT NOT NULL UNIQUE,
                    voice_name TEXT NOT NULL,
                    text TEXT NOT NULL,
                    file_path TEXT NOT NULL,
                    duration_ms INTEGER NOT NULL DEFAULT 0,
                    file_size INTEGER NOT NULL DEFAULT 0,
                    hit_count INTEGER NOT NULL DEFAULT 0,
                    last_used_at TEXT NOT NULL,
                    created_at TEXT NOT NULL
                );

                CREATE TABLE IF NOT EXISTS usage_logs (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    kind TEXT NOT NULL,
                    model TEXT NOT NULL,
                    source TEXT NOT NULL DEFAULT '',
                    status TEXT NOT NULL DEFAULT 'success',
                    input_tokens INTEGER NOT NULL DEFAULT 0,
                    output_tokens INTEGER NOT NULL DEFAULT 0,
                    characters INTEGER NOT NULL DEFAULT 0,
                    elapsed_ms INTEGER NOT NULL DEFAULT 0,
                    cache_hit INTEGER NOT NULL DEFAULT 0,
                    detail TEXT NOT NULL DEFAULT '',
                    created_at TEXT NOT NULL
                );
                """
            )
            self._migrate_schema(conn)
            self._seed_defaults(conn)

    def _migrate_schema(self, conn: sqlite3.Connection) -> None:
        # Smooth migration: add `oss_url` to existing `audios` table if missing
        cols = {row["name"] for row in conn.execute("PRAGMA table_info(audios)").fetchall()}
        if "oss_url" not in cols:
            conn.execute("ALTER TABLE audios ADD COLUMN oss_url TEXT NOT NULL DEFAULT ''")

    def _seed_defaults(self, conn: sqlite3.Connection) -> None:
        ts = now_iso()
        for k, v in DEFAULT_SETTINGS.items():
            conn.execute(
                "INSERT OR IGNORE INTO settings(key, value, updated_at) VALUES (?, ?, ?)",
                (k, json.dumps(v, ensure_ascii=False), ts),
            )

        # Seed starter audio group and sample keyword rules if empty
        group_cnt = conn.execute("SELECT COUNT(*) FROM audio_groups").fetchone()[0]
        if group_cnt == 0:
            cur = conn.execute(
                "INSERT INTO audio_groups(name, play_mode, enabled, remark, created_at, updated_at) VALUES (?, ?, 1, ?, ?, ?)",
                ("日常循环话术组", "sequential", "默认话术循环组，可添加上传录音或百炼合成语音", ts, ts),
            )
            group_id = cur.lastrowid
            conn.execute(
                "UPDATE settings SET value = ?, updated_at = ? WHERE key = 'active_group_id'",
                (json.dumps(group_id), ts),
            )

        kw_cnt = conn.execute("SELECT COUNT(*) FROM keyword_groups").fetchone()[0]
        if kw_cnt == 0:
            samples = [
                (
                    "价格与福利咨询",
                    10,
                    "contains",
                    ["多少钱", "价格", "怎么卖", "贵不贵", "优惠"],
                    [
                        "宝宝点击下方小黄车就能看到今天直播间的专属福利价哦，非常划算！",
                        "今天直播间都是限时福利价，直接点下方链接就能拍，拍下尽快给您安排！",
                    ],
                ),
                (
                    "发货与售后咨询",
                    8,
                    "contains",
                    ["什么时候发", "发货", "快递", "售后", "退换"],
                    [
                        "今天下单二十四小时内发出，支持七天无理由退换，放心拍就可以！",
                    ],
                ),
                (
                    "门店地址与时间",
                    7,
                    "contains",
                    ["地址", "在哪", "营业时间", "几点开门", "怎么去"],
                    [
                        "具体门店地址和营业时间已经写在门店资料里啦，也可以点右下角联系客服发定位给您！",
                    ],
                ),
            ]
            for name, prio, mtype, kws, reps in samples:
                conn.execute(
                    """
                    INSERT INTO keyword_groups(name, priority, match_type, keywords_json, replies_json, enabled, created_at, updated_at)
                    VALUES (?, ?, ?, ?, ?, 1, ?, ?)
                    """,
                    (
                        name,
                        prio,
                        mtype,
                        json.dumps(kws, ensure_ascii=False),
                        json.dumps(reps, ensure_ascii=False),
                        ts,
                        ts,
                    ),
                )

    # ---------- Settings ----------
    def get_settings(self) -> dict[str, Any]:
        result: dict[str, Any] = {}
        for k, v in DEFAULT_SETTINGS.items():
            result[k] = dict(v) if isinstance(v, dict) else list(v) if isinstance(v, list) else v
        with self.connect() as conn:
            for row in conn.execute("SELECT key, value FROM settings"):
                try:
                    val = json.loads(row["value"])
                except json.JSONDecodeError:
                    val = row["value"]
                if row["key"] == "ocr_region" and isinstance(val, dict):
                    merged = dict(DEFAULT_OCR_REGION)
                    merged.update(val)
                    result["ocr_region"] = merged
                else:
                    result[row["key"]] = val
        return result

    def update_settings(self, patch: dict[str, Any]) -> dict[str, Any]:
        ts = now_iso()
        with self.connect() as conn:
            for k, v in patch.items():
                if k not in DEFAULT_SETTINGS:
                    continue
                conn.execute(
                    """
                    INSERT INTO settings(key, value, updated_at) VALUES (?, ?, ?)
                    ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
                    """,
                    (k, json.dumps(v, ensure_ascii=False), ts),
                )
        return self.get_settings()

    # ---------- Audios ----------
    def list_audios(self) -> list[dict[str, Any]]:
        with self.connect() as conn:
            rows = conn.execute("SELECT * FROM audios ORDER BY id DESC").fetchall()
            return [dict(r) for r in rows]

    def get_audio(self, audio_id: int) -> dict[str, Any] | None:
        with self.connect() as conn:
            row = conn.execute("SELECT * FROM audios WHERE id = ?", (audio_id,)).fetchone()
            return dict(row) if row else None

    def create_audio(
        self,
        *,
        name: str,
        file_path: str,
        duration_ms: int,
        file_size: int,
        category: str = "speech",
        source_type: str = "tts",
        source_text: str = "",
        voice_name: str = "",
        oss_url: str = "",
    ) -> dict[str, Any]:
        ts = now_iso()
        with self.connect() as conn:
            cur = conn.execute(
                """
                INSERT INTO audios(name, category, source_type, source_text, voice_name, file_path, oss_url, duration_ms, file_size, created_at)
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                """,
                (name, category, source_type, source_text, voice_name, file_path, oss_url, duration_ms, file_size, ts),
            )
            audio_id = cur.lastrowid
        return self.get_audio(int(audio_id))  # type: ignore[return-value]

    def update_audio(
        self,
        audio_id: int,
        *,
        file_path: str,
        duration_ms: int,
        file_size: int,
        voice_name: str,
        oss_url: str | None = None,
        source_text: str | None = None,
    ) -> dict[str, Any] | None:
        existing = self.get_audio(audio_id)
        if not existing:
            return None
        new_oss = existing.get("oss_url", "") if oss_url is None else oss_url
        new_text = existing.get("source_text", "") if source_text is None else source_text
        with self.connect() as conn:
            conn.execute(
                """
                UPDATE audios
                SET file_path = ?, duration_ms = ?, file_size = ?, voice_name = ?, oss_url = ?, source_text = ?
                WHERE id = ?
                """,
                (file_path, duration_ms, file_size, voice_name, new_oss, new_text, audio_id),
            )
        return self.get_audio(audio_id)

    def delete_audio(self, audio_id: int) -> dict[str, Any] | None:
        audio = self.get_audio(audio_id)
        if not audio:
            return None
        with self.connect() as conn:
            conn.execute("DELETE FROM audios WHERE id = ?", (audio_id,))
        return audio

    # ---------- Audio Groups ----------
    def list_audio_groups(self) -> list[dict[str, Any]]:
        with self.connect() as conn:
            groups = [dict(r) for r in conn.execute("SELECT * FROM audio_groups ORDER BY id ASC").fetchall()]
            for g in groups:
                g["enabled"] = bool(g["enabled"])
                items = conn.execute(
                    """
                    SELECT a.*, gi.position
                    FROM audio_group_items gi
                    JOIN audios a ON a.id = gi.audio_id
                    WHERE gi.group_id = ?
                    ORDER BY gi.position ASC, a.id ASC
                    """,
                    (g["id"],),
                ).fetchall()
                g["items"] = [dict(i) for i in items]
                g["audio_ids"] = [i["id"] for i in g["items"]]
                g["total_duration_ms"] = sum(int(i["duration_ms"]) for i in g["items"])
            return groups

    def get_audio_group(self, group_id: int) -> dict[str, Any] | None:
        for g in self.list_audio_groups():
            if g["id"] == group_id:
                return g
        return None

    def save_audio_group(
        self,
        *,
        name: str,
        play_mode: str = "sequential",
        enabled: bool = True,
        remark: str = "",
        audio_ids: list[int] | None = None,
        group_id: int | None = None,
    ) -> dict[str, Any]:
        ts = now_iso()
        with self.connect() as conn:
            if group_id:
                conn.execute(
                    "UPDATE audio_groups SET name = ?, play_mode = ?, enabled = ?, remark = ?, updated_at = ? WHERE id = ?",
                    (name, play_mode, 1 if enabled else 0, remark, ts, group_id),
                )
                gid = group_id
            else:
                cur = conn.execute(
                    "INSERT INTO audio_groups(name, play_mode, enabled, remark, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)",
                    (name, play_mode, 1 if enabled else 0, remark, ts, ts),
                )
                gid = int(cur.lastrowid)
            if audio_ids is not None:
                conn.execute("DELETE FROM audio_group_items WHERE group_id = ?", (gid,))
                seen: set[int] = set()
                pos = 1
                for aid in audio_ids:
                    if aid in seen:
                        continue
                    seen.add(aid)
                    conn.execute(
                        "INSERT INTO audio_group_items(group_id, audio_id, position) VALUES (?, ?, ?)",
                        (gid, aid, pos),
                    )
                    pos += 1
        return self.get_audio_group(gid)  # type: ignore[return-value]

    def delete_audio_group(self, group_id: int) -> bool:
        with self.connect() as conn:
            cur = conn.execute("DELETE FROM audio_groups WHERE id = ?", (group_id,))
            return cur.rowcount > 0

    # ---------- Keyword Groups ----------
    def list_keyword_groups(self) -> list[dict[str, Any]]:
        with self.connect() as conn:
            rows = conn.execute("SELECT * FROM keyword_groups ORDER BY priority DESC, id DESC").fetchall()
            out: list[dict[str, Any]] = []
            for r in rows:
                d = dict(r)
                d["keywords"] = json.loads(d.pop("keywords_json") or "[]")
                d["replies"] = json.loads(d.pop("replies_json") or "[]")
                d["enabled"] = bool(d["enabled"])
                out.append(d)
            return out

    def save_keyword_group(
        self,
        *,
        name: str,
        priority: int,
        match_type: str,
        keywords: list[str],
        replies: list[str],
        enabled: bool = True,
        group_id: int | None = None,
    ) -> dict[str, Any]:
        ts = now_iso()
        clean_kw = [k.strip() for k in keywords if k and k.strip()]
        clean_rep = [r.strip() for r in replies if r and r.strip()]
        with self.connect() as conn:
            if group_id:
                conn.execute(
                    """
                    UPDATE keyword_groups
                    SET name = ?, priority = ?, match_type = ?, keywords_json = ?, replies_json = ?, enabled = ?, updated_at = ?
                    WHERE id = ?
                    """,
                    (
                        name,
                        priority,
                        match_type,
                        json.dumps(clean_kw, ensure_ascii=False),
                        json.dumps(clean_rep, ensure_ascii=False),
                        1 if enabled else 0,
                        ts,
                        group_id,
                    ),
                )
                gid = group_id
            else:
                cur = conn.execute(
                    """
                    INSERT INTO keyword_groups(name, priority, match_type, keywords_json, replies_json, enabled, created_at, updated_at)
                    VALUES (?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    (
                        name,
                        priority,
                        match_type,
                        json.dumps(clean_kw, ensure_ascii=False),
                        json.dumps(clean_rep, ensure_ascii=False),
                        1 if enabled else 0,
                        ts,
                        ts,
                    ),
                )
                gid = int(cur.lastrowid)
        for item in self.list_keyword_groups():
            if item["id"] == gid:
                return item
        raise RuntimeError("keyword group save failed")

    def delete_keyword_group(self, group_id: int) -> bool:
        with self.connect() as conn:
            cur = conn.execute("DELETE FROM keyword_groups WHERE id = ?", (group_id,))
            return cur.rowcount > 0

    # ---------- Cloned Voices ----------
    def list_cloned_voices(self) -> list[dict[str, Any]]:
        with self.connect() as conn:
            rows = conn.execute("SELECT * FROM cloned_voices ORDER BY id DESC").fetchall()
            return [dict(r) for r in rows]

    def get_cloned_voice(self, voice_id: int) -> dict[str, Any] | None:
        with self.connect() as conn:
            row = conn.execute("SELECT * FROM cloned_voices WHERE id = ?", (voice_id,)).fetchone()
            return dict(row) if row else None

    def create_cloned_voice(
        self,
        *,
        name: str,
        prefix: str,
        region: str,
        target_model: str,
        provider_voice_id: str,
        sample_path: str = "",
        sample_url: str = "",
        duration_ms: int = 0,
    ) -> dict[str, Any]:
        ts = now_iso()
        with self.connect() as conn:
            cur = conn.execute(
                """
                INSERT INTO cloned_voices(
                    name, prefix, region, target_model, provider_voice_id, sample_path, sample_url, duration_ms, created_at
                )
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
                """,
                (name, prefix, region, target_model, provider_voice_id, sample_path, sample_url, duration_ms, ts),
            )
            vid = int(cur.lastrowid)
        return self.get_cloned_voice(vid)  # type: ignore[return-value]

    def delete_cloned_voice(self, voice_id: int) -> dict[str, Any] | None:
        voice = self.get_cloned_voice(voice_id)
        if not voice:
            return None
        with self.connect() as conn:
            conn.execute("DELETE FROM cloned_voices WHERE id = ?", (voice_id,))
        return voice

    # ---------- Live Products ----------
    def list_products(self) -> list[dict[str, Any]]:
        with self.connect() as conn:
            rows = conn.execute("SELECT * FROM live_products ORDER BY position ASC, id ASC").fetchall()
            out: list[dict[str, Any]] = []
            for r in rows:
                d = dict(r)
                d["enabled"] = bool(d["enabled"])
                out.append(d)
            return out

    def get_product(self, product_id: int) -> dict[str, Any] | None:
        with self.connect() as conn:
            row = conn.execute("SELECT * FROM live_products WHERE id = ?", (product_id,)).fetchone()
            if not row:
                return None
            d = dict(row)
            d["enabled"] = bool(d["enabled"])
            return d

    def save_product(
        self,
        *,
        position: int,
        title: str,
        price_text: str = "",
        audio_group_id: int = 0,
        enabled: bool = True,
        product_id: int | None = None,
    ) -> dict[str, Any]:
        ts = now_iso()
        with self.connect() as conn:
            if product_id:
                conn.execute(
                    """
                    UPDATE live_products
                    SET position = ?, title = ?, price_text = ?, audio_group_id = ?, enabled = ?, updated_at = ?
                    WHERE id = ?
                    """,
                    (position, title.strip(), price_text.strip(), audio_group_id, 1 if enabled else 0, ts, product_id),
                )
                pid = product_id
            else:
                cur = conn.execute(
                    """
                    INSERT INTO live_products(position, title, price_text, audio_group_id, enabled, created_at, updated_at)
                    VALUES (?, ?, ?, ?, ?, ?, ?)
                    """,
                    (position, title.strip(), price_text.strip(), audio_group_id, 1 if enabled else 0, ts, ts),
                )
                pid = int(cur.lastrowid)
        item = self.get_product(pid)
        if not item:
            raise RuntimeError("product save failed")
        return item

    def delete_product(self, product_id: int) -> bool:
        with self.connect() as conn:
            cur = conn.execute("DELETE FROM live_products WHERE id = ?", (product_id,))
            return cur.rowcount > 0

    # ---------- Reply Library ----------
    def find_reply_entry(self, question_key: str) -> dict[str, Any] | None:
        with self.connect() as conn:
            row = conn.execute(
                "SELECT * FROM reply_entries WHERE question_key = ? AND enabled = 1",
                (question_key,),
            ).fetchone()
            if row:
                conn.execute(
                    "UPDATE reply_entries SET hit_count = hit_count + 1, last_used_at = ? WHERE id = ?",
                    (now_iso(), row["id"]),
                )
                return dict(row)
            return None

    def upsert_reply_entry(self, question_key: str, question: str, answer: str, source: str = "ai") -> None:
        ts = now_iso()
        with self.connect() as conn:
            conn.execute(
                """
                INSERT INTO reply_entries(question_key, question, answer, source, enabled, hit_count, last_used_at, created_at)
                VALUES (?, ?, ?, ?, 1, 1, ?, ?)
                ON CONFLICT(question_key) DO UPDATE SET
                    answer = excluded.answer,
                    hit_count = reply_entries.hit_count + 1,
                    last_used_at = excluded.last_used_at
                """,
                (question_key, question[:240], answer[:600], source, ts, ts),
            )

    def list_reply_entries(self, limit: int = 100) -> list[dict[str, Any]]:
        with self.connect() as conn:
            rows = conn.execute(
                "SELECT * FROM reply_entries ORDER BY last_used_at DESC, id DESC LIMIT ?",
                (limit,),
            ).fetchall()
            out = []
            for r in rows:
                d = dict(r)
                d["enabled"] = bool(d["enabled"])
                out.append(d)
            return out

    def toggle_reply_entry(self, entry_id: int, enabled: bool) -> bool:
        with self.connect() as conn:
            cur = conn.execute(
                "UPDATE reply_entries SET enabled = ? WHERE id = ?",
                (1 if enabled else 0, entry_id),
            )
            return cur.rowcount > 0

    def delete_reply_entry(self, entry_id: int) -> bool:
        with self.connect() as conn:
            cur = conn.execute("DELETE FROM reply_entries WHERE id = ?", (entry_id,))
            return cur.rowcount > 0

    # ---------- Reply Audio Cache ----------
    def get_cached_audio(self, cache_key: str) -> dict[str, Any] | None:
        with self.connect() as conn:
            row = conn.execute(
                "SELECT * FROM reply_audio_cache WHERE cache_key = ?",
                (cache_key,),
            ).fetchone()
            if not row:
                return None
            fp = Path(row["file_path"])
            if not fp.exists():
                conn.execute("DELETE FROM reply_audio_cache WHERE id = ?", (row["id"],))
                return None
            conn.execute(
                "UPDATE reply_audio_cache SET hit_count = hit_count + 1, last_used_at = ? WHERE id = ?",
                (now_iso(), row["id"]),
            )
            return dict(row)

    def save_cached_audio(
        self,
        *,
        cache_key: str,
        voice_name: str,
        text: str,
        file_path: str,
        duration_ms: int,
        file_size: int,
    ) -> dict[str, Any]:
        ts = now_iso()
        with self.connect() as conn:
            conn.execute(
                """
                INSERT INTO reply_audio_cache(cache_key, voice_name, text, file_path, duration_ms, file_size, hit_count, last_used_at, created_at)
                VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?)
                ON CONFLICT(cache_key) DO UPDATE SET
                    file_path = excluded.file_path,
                    duration_ms = excluded.duration_ms,
                    file_size = excluded.file_size,
                    last_used_at = excluded.last_used_at
                """,
                (cache_key, voice_name, text[:600], file_path, duration_ms, file_size, ts, ts),
            )
            row = conn.execute("SELECT * FROM reply_audio_cache WHERE cache_key = ?", (cache_key,)).fetchone()
            return dict(row)

    # ---------- Usage Logs ----------
    def add_usage_log(
        self,
        *,
        kind: str,
        model: str,
        source: str = "",
        status: str = "success",
        input_tokens: int = 0,
        output_tokens: int = 0,
        characters: int = 0,
        elapsed_ms: int = 0,
        cache_hit: bool = False,
        detail: str = "",
    ) -> None:
        with self.connect() as conn:
            conn.execute(
                """
                INSERT INTO usage_logs(kind, model, source, status, input_tokens, output_tokens, characters, elapsed_ms, cache_hit, detail, created_at)
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    kind,
                    model,
                    source,
                    status,
                    input_tokens,
                    output_tokens,
                    characters,
                    elapsed_ms,
                    1 if cache_hit else 0,
                    detail[:300],
                    now_iso(),
                ),
            )

    def list_usage_logs(self, limit: int = 100) -> dict[str, Any]:
        with self.connect() as conn:
            rows = conn.execute("SELECT * FROM usage_logs ORDER BY id DESC LIMIT ?", (limit,)).fetchall()
            all_rows = conn.execute(
                "SELECT kind, model, status, input_tokens, output_tokens, characters, cache_hit FROM usage_logs"
            ).fetchall()

            total_calls = len(all_rows)
            cache_hits = 0
            billed_input_tokens = 0
            billed_output_tokens = 0
            billed_characters = 0
            saved_characters = 0
            estimated_cost = 0.0
            saved_cost = 0.0

            for r in all_rows:
                kind = str(r["kind"])
                model = str(r["model"])
                is_hit = bool(r["cache_hit"])
                in_tok = int(r["input_tokens"] or 0)
                out_tok = int(r["output_tokens"] or 0)
                chars = int(r["characters"] or 0)

                if is_hit:
                    cache_hits += 1
                    if kind == "tts":
                        est_chars = chars if chars > 0 else 28
                        saved_characters += est_chars
                        saved_cost += estimate_log_cost_cny("tts", model, 0, 0, est_chars)
                    elif kind == "chat":
                        est_in = in_tok if in_tok > 0 else 420
                        est_out = out_tok if out_tok > 0 else 55
                        saved_cost += estimate_log_cost_cny("chat", model, est_in, est_out, 0)
                else:
                    billed_input_tokens += in_tok
                    billed_output_tokens += out_tok
                    billed_characters += chars
                    if r["status"] == "success":
                        estimated_cost += estimate_log_cost_cny(kind, model, in_tok, out_tok, chars)

            cache_hit_rate = round((cache_hits / total_calls) * 100.0, 1) if total_calls > 0 else 0.0
            items = []
            for r in rows:
                d = dict(r)
                d["cache_hit"] = bool(d["cache_hit"])
                items.append(d)

            return {
                "summary": {
                    "total_calls": total_calls,
                    "cache_hits": cache_hits,
                    "cache_hit_rate": cache_hit_rate,
                    "input_tokens": billed_input_tokens,
                    "output_tokens": billed_output_tokens,
                    "characters": billed_characters,
                    "saved_characters": saved_characters,
                    "estimated_cost_cny": round(estimated_cost, 4),
                    "saved_cost_cny": round(saved_cost, 4),
                },
                "items": items,
            }
