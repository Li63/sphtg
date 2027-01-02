"""Singleton infrastructure settings and the explicit, credential-free merchant view."""
import re
from typing import Annotated, Literal
from urllib.parse import unquote, urlsplit

from fastapi import APIRouter
from pydantic import AfterValidator, AnyHttpUrl, BaseModel, Field, StrictBool, field_validator
from sqlalchemy import JSON, inspect, text
from sqlalchemy.orm import Mapped, mapped_column

from .commerce import Name
from .core import Base, fail, money, parse_points, stamp
from .identity import DB, Principal

router = APIRouter(prefix="/api/v1", tags=["平台系统设置"])
DEFAULT_API = "http://127.0.0.1:8000"
CORS_TIP = "若开启阿里云 OSS，请在 Bucket 权限管理 -> 跨域设置中放行 GET/POST/PUT/HEAD 及本平台 HTTPS 域名"
_CONTROL = re.compile(r"[\x00-\x1f\x7f-\x9f]")


class PlatformSetting(Base):
    __tablename__ = "platform_settings"
    id: Mapped[int] = mapped_column(primary_key=True)
    site: Mapped[dict] = mapped_column(JSON)
    storage: Mapped[dict] = mapped_column(JSON)
    public_miniapp: Mapped[dict] = mapped_column(JSON)
    tencent_ad: Mapped[dict] = mapped_column(JSON)
    media_parser: Mapped[dict] = mapped_column(JSON, default=dict)
    updated_at: Mapped[str] = mapped_column(default=stamp)


def _http(value):
    parsed = urlsplit(value)
    if (not parsed.hostname or parsed.username is not None or "\\" in value
            or _CONTROL.search(value) or any(c.isspace() for c in value)):
        raise ValueError("请填写合法的 HTTP(S) 地址")
    AnyHttpUrl(value)  # Validate the host, scheme and port without rewriting signed URLs.
    return value


def api_url(value):
    if "?" in value or "#" in value:
        raise ValueError("服务地址不能包含参数或锚点")
    return _http(value).rstrip("/")


def _image_url(value):
    if not value:
        return ""
    if not value.startswith("/media/"):
        return _http(value)
    path = urlsplit(value).path
    if (_CONTROL.search(value) or "\\" in value or any(c.isspace() for c in value)
            or any(part in {"", ".", ".."} for part in unquote(path)[7:].split("/"))):
        raise ValueError("站内图片地址无效")
    return path  # Local media signatures expire. Persist only the canonical asset path.


ImageURL = Annotated[str, Field(max_length=4096), AfterValidator(_image_url)]
OptionalURL = Annotated[str, Field(max_length=2048), AfterValidator(lambda value: _http(value) if value else "")]
Secret = Annotated[str | None, Field(max_length=4096)]


class Site(BaseModel):
    site_name: Name = "来客营销伴侣"
    logo_url: ImageURL = ""
    icp_number: str = Field(default="", max_length=200)
    api_base_url: Annotated[str, Field(max_length=2048), AfterValidator(api_url)] = DEFAULT_API
    allow_self_register: StrictBool = False
    low_credit_alert_points: str = "50.00"

    @field_validator("low_credit_alert_points")
    @classmethod
    def threshold(cls, value):
        points = parse_points(value)
        if points < 0:
            fail(40001, "预警算力不能为负数")
        return money(points)


class Storage(BaseModel):
    mode: Literal["local", "oss"] = "local"
    oss_endpoint: OptionalURL = ""
    oss_bucket: str = Field(default="", max_length=256)
    oss_access_key_id: str = Field(default="", max_length=512)
    oss_access_key_secret: Secret = ""
    oss_public_domain: OptionalURL = ""


class PublicMiniapp(BaseModel):
    enabled: StrictBool = True
    name: Name = "来客同城团购（平台公共版）"
    app_id: str = Field(default="", max_length=128)
    app_secret: Secret = ""
    qr_code_url: ImageURL = ""
    entry_path_template: str = Field(default="pages/index/index?merchant_id={merchant_id}", max_length=2048)

    @field_validator("entry_path_template")
    @classmethod
    def entry_path(cls, value):
        if _CONTROL.search(value):
            raise ValueError("小程序路径不能包含控制字符")
        return value


class TencentAd(BaseModel):
    enabled: StrictBool = False
    client_id: str = Field(default="", max_length=256)
    client_secret: Secret = ""
    callback_url: OptionalURL = ""


class MediaParser(BaseModel):
    http_enabled: StrictBool = True
    yt_dlp_enabled: StrictBool = True
    browser_enabled: StrictBool = True
    proxy_url: OptionalURL = ''
    cookies: dict[Literal['douyin', 'xiaohongshu', 'kuaishou', 'bilibili'], str] = Field(default_factory=dict)
    clear_cookies: list[Literal['douyin', 'xiaohongshu', 'kuaishou', 'bilibili']] = Field(default_factory=list)
    enabled: StrictBool = False
    provider: Literal['tikhub', 'jizhile', 'custom_json'] = 'custom_json'
    base_url: str = Field(default='', max_length=2048)
    api_key: Secret = ''
    timeout_sec: int = Field(default=20, ge=1, le=120)

    @field_validator('cookies')
    @classmethod
    def check_cookies(cls, value):
        if any(len(cookie) > 16000 or re.search(r'[\x00-\x1f\x7f]', cookie) for cookie in value.values()):
            raise ValueError('Cookie 格式无效或过长')
        return value

    @field_validator('base_url')
    @classmethod
    def check_base(cls, value):
        from .ai_http import check_url
        return check_url(value).rstrip('/') if value else ''

    @field_validator('api_key')
    @classmethod
    def check_key(cls, value):
        if value and not re.fullmatch(r'[\x21-\x7e]+', value):
            raise ValueError('密钥格式错误')
        return value


class Settings(BaseModel):
    site: Site = Field(default_factory=Site)
    storage: Storage = Field(default_factory=Storage)
    public_miniapp: PublicMiniapp = Field(default_factory=PublicMiniapp)
    tencent_ad: TencentAd = Field(default_factory=TencentAd)
    media_parser: MediaParser = Field(default_factory=MediaParser)


def initialize(db):
    columns = {col['name'] for col in inspect(db.connection()).get_columns('platform_settings')}
    if 'media_parser' not in columns:
        db.execute(text("ALTER TABLE platform_settings ADD COLUMN media_parser JSON NOT NULL DEFAULT '{}'"))
    if db.get(PlatformSetting, 1) is None:
        db.add(PlatformSetting(id=1, **Settings().model_dump()))
        db.flush()


def mask(value):
    return "****" + (value[-4:] if len(value) > 4 else "") if value else ""


def merge_secret(values, name):
    raw = values.get(name)
    if not raw or not raw.strip() or "****" in raw:
        values.pop(name, None)


_SECRETS = {"storage": "oss_access_key_secret", "public_miniapp": "app_secret", "tencent_ad": "client_secret", "media_parser": "api_key"}


def _admin(row):
    result = {"site": row.site, "updated_at": row.updated_at}
    for name, secret in _SECRETS.items():
        section = dict(getattr(row, name))
        if name == 'media_parser':
            section = {**MediaParser().model_dump(), **section}
            cookies = section.pop('cookies', {})
            section.pop('clear_cookies', None)
            section['cookies_configured'] = {platform: bool(cookies.get(platform)) for platform in ('douyin', 'xiaohongshu', 'kuaishou', 'bilibili')}
        section[secret + "_masked"] = mask(section.pop(secret, ''))
        result[name] = section
    result["storage"]["cors_tip"] = CORS_TIP
    return result


@router.get("/admin/system-settings")
def settings(db: DB):
    return _admin(db.get(PlatformSetting, 1))


@router.put("/admin/system-settings")
def update_settings(db: DB, body: Settings):
    row = db.get(PlatformSetting, 1)
    for name, patch in body.model_dump(exclude_unset=True, exclude_none=True).items():
        if name == 'media_parser':
            cookies = dict(row.media_parser.get('cookies', {}))
            for platform, value in patch.pop('cookies', {}).items():
                if value and '****' not in value:
                    cookies[platform] = value
            for platform in patch.pop('clear_cookies', []):
                cookies.pop(platform, None)
            patch['cookies'] = cookies
        if name == 'media_parser' and 'base_url' in patch and patch['base_url'] != row.media_parser.get('base_url', ''):
            # Never forward a saved key to a newly configured endpoint.
            supplied = patch.get('api_key')
            if not supplied or '****' in supplied:
                row.media_parser = {**row.media_parser, 'api_key': ''}
        if name in _SECRETS:
            merge_secret(patch, _SECRETS[name])
        setattr(row, name, {**getattr(row, name), **patch})
    row.updated_at = stamp()
    return _admin(row)


@router.get('/admin/media-parser/status')
def parser_status(db: DB):
    from .media_parser_local import status
    return status(db.get(PlatformSetting, 1).media_parser)


class ParserTestInput(BaseModel):
    source_url: str = Field(min_length=1, max_length=8000)


@router.post('/admin/media-parser/test')
def parser_test(body: ParserTestInput, db: DB):
    from . import media_parser
    config = dict(db.get(PlatformSetting, 1).media_parser)
    db.commit()
    try:
        _, platform = media_parser.share_url(body.source_url)
        result, _, _ = media_parser.parse_and_prepare(body.source_url, config, 0, media_parser.link_video_limit(platform),
                                                      {}, diagnostic_only=True)
        return media_parser.public_diagnostic(result)
    except ValueError:
        return media_parser.public_diagnostic(media_parser.diagnostic({}, status='failed', error_code='invalid_link', stage='link_check'))


def defaults(db, merchant_id):
    row = db.get(PlatformSetting, 1)
    miniapp = row.public_miniapp
    return {
        "site_name": row.site["site_name"], "api_base_url": row.site["api_base_url"],
        "storage_mode": row.storage["mode"],
        "public_miniapp": {
            "enabled": miniapp["enabled"], "name": miniapp["name"], "app_id": miniapp["app_id"],
            "qr_code_url": miniapp["qr_code_url"],
            "entry_path": miniapp["entry_path_template"].replace("{merchant_id}", str(merchant_id)),
            "h5_preview_path": f"/#/c/group-buy/{merchant_id}",
        },
    }


@router.get("/merchant/shop-design/platform-defaults")
def platform_defaults(db: DB, user: Principal):
    return defaults(db, user.merchant_id)
