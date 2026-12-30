import base64
import hashlib
import json
import os
import secrets
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone

from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from fastapi import Cookie, Depends, HTTPException
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer
from jose import JWTError, jwt
from argon2 import PasswordHasher
from argon2.exceptions import VerifyMismatchError
from sqlalchemy import select
from sqlalchemy.orm import Session

from .config import get_settings
from .db import get_db
from .infra import redis_client
from .models import Membership, Organization, User, UserFeatureGrant


pwd = PasswordHasher(time_cost=3, memory_cost=65536, parallelism=4)
bearer = HTTPBearer(auto_error=False)


ROLE_PERMISSIONS = {
    "org_owner": {"members.manage", "accounts.manage", "publishing.manage", "metrics.manage", "reports.read"},
    "org_operator": {"accounts.manage", "publishing.manage", "metrics.manage", "reports.read"},
    "org_analyst": {"metrics.manage", "reports.read"},
    "org_viewer": {"reports.read"},
    "repair_reviewer": {"repair.manage", "reports.read"},
}


@dataclass
class Principal:
    user_id: str
    organization_id: str
    role: str
    is_system_admin: bool = False

    def can(self, permission: str) -> bool:
        return self.is_system_admin or permission in ROLE_PERMISSIONS.get(self.role, set())


def hash_password(value: str) -> str:
    return pwd.hash(value)


def verify_password(value: str, hashed: str) -> bool:
    try:
        return pwd.verify(hashed, value)
    except VerifyMismatchError:
        return False


def mint_access_token(user: User, membership: Membership | None) -> str:
    cfg = get_settings()
    exp = datetime.now(timezone.utc) + timedelta(minutes=cfg.jwt_ttl_minutes)
    return jwt.encode({"sub": user.id, "org": membership.organization_id if membership else "", "role": membership.role if membership else "system_admin", "admin": user.is_system_admin, "jti": random_token(), "exp": exp}, cfg.jwt_secret, algorithm="HS256")


def mint_tool_service_token(tool: str) -> str:
    """Short lived console-to-tool identity; never reuse the browser session JWT."""
    cfg = get_settings(); now = datetime.now(timezone.utc)
    secret = cfg.selfmedia_jwt_secret if tool == "selfmedia" else cfg.metric_jwt_secret
    audience = cfg.selfmedia_jwt_audience if tool == "selfmedia" else cfg.metric_jwt_audience
    return jwt.encode({"sub": "account-console", "aud": audience, "scope": "tool.invoke", "jti": random_token(),
        "iat": now, "exp": now + timedelta(minutes=2)}, secret, algorithm="HS256")


def mint_tool_execution_token(tool: str, *, owner_user_id: str, account_id: str, platform_code: str, scope: str) -> str:
    cfg = get_settings(); now = datetime.now(timezone.utc)
    secret = cfg.selfmedia_jwt_secret if tool == "selfmedia" else cfg.metric_jwt_secret
    audience = cfg.selfmedia_jwt_audience if tool == "selfmedia" else cfg.metric_jwt_audience
    return jwt.encode({"sub": "account-console", "aud": audience, "jti": random_token(), "iat": now,
        "exp": now + timedelta(seconds=120), "owner_user_id": owner_user_id, "account_id": account_id,
        "platform_code": platform_code, "scope": scope}, secret, algorithm="HS256")


def current_principal(credentials: HTTPAuthorizationCredentials | None = Depends(bearer), console_session: str | None = Cookie(default=None), db: Session = Depends(get_db)) -> Principal:
    token = credentials.credentials if credentials else console_session
    if not token:
        raise HTTPException(401, "请先登录")
    try:
        claims = jwt.decode(token, get_settings().jwt_secret, algorithms=["HS256"])
    except JWTError as exc:
        raise HTTPException(401, "登录已失效") from exc
    try:
        if redis_client().get(f"jwt:blacklist:{claims.get('jti', '')}"):
            raise HTTPException(401, "登录已退出")
    except HTTPException:
        raise
    except Exception:
        pass
    user = db.get(User, claims.get("sub", ""))
    if not user or not user.is_active:
        raise HTTPException(401, "用户不存在或已停用")
    org_id = claims.get("org", "")
    role = claims.get("role", "")
    if not user.is_system_admin:
        membership = db.scalar(select(Membership).where(Membership.user_id == user.id, Membership.organization_id == org_id))
        if not membership:
            raise HTTPException(403, "无企业访问权限")
        role = membership.role
    return Principal(user.id, org_id, role, user.is_system_admin)


def require_permission(permission: str):
    def check(principal: Principal = Depends(current_principal)) -> Principal:
        if not principal.can(permission):
            raise HTTPException(403, "当前角色无此操作权限")
        return principal
    return check


def require_feature(feature: str, permission: str):
    def check(principal: Principal = Depends(current_principal), db: Session = Depends(get_db)) -> Principal:
        if not principal.can(permission):
            raise HTTPException(403, "当前角色无此操作权限")
        org = db.get(Organization, principal.organization_id)
        if not org or org.status != "active" or not getattr(org, f"{feature}_enabled", False):
            raise HTTPException(403, f"企业未开通 {feature} 功能")
        if not principal.is_system_admin and principal.role != "org_owner":
            grant = db.scalar(select(UserFeatureGrant).where(UserFeatureGrant.organization_id == principal.organization_id,
                UserFeatureGrant.user_id == principal.user_id, UserFeatureGrant.feature == feature, UserFeatureGrant.enabled.is_(True)))
            if not grant:
                raise HTTPException(403, f"管理员尚未向当前用户分配 {feature} 权限")
        return principal
    return check


class CredentialVault:
    def __init__(self, secret: str | None = None):
        raw = (secret or get_settings().master_key).encode()
        self.key = hashlib.sha256(raw).digest()

    def encrypt(self, value) -> tuple[bytes, bytes, str]:
        data = json.dumps(value, ensure_ascii=False, separators=(",", ":")).encode()
        nonce = os.urandom(12)
        ciphertext = AESGCM(self.key).encrypt(nonce, data, b"account-console:v1")
        return nonce, ciphertext, hashlib.sha256(data).hexdigest()

    def decrypt(self, nonce: bytes, ciphertext: bytes):
        data = AESGCM(self.key).decrypt(nonce, ciphertext, b"account-console:v1")
        return json.loads(data)


def random_token() -> str:
    return secrets.token_urlsafe(32)


def token_hash(value: str) -> str:
    return hashlib.sha256(value.encode()).hexdigest()
