import hashlib
import hmac
import json
import secrets
from datetime import datetime, timezone

from fastapi import APIRouter, Cookie, Depends, Header, HTTPException, Request, Response
from sqlalchemy import select
from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import Session
import httpx

from . import models, schemas
from .config import get_settings
from .db import get_db
from .execution import adapter_snapshot, apply_result, create_metric_executions, create_publish_executions, execution_payload
from .infra import presigned, redis_client
from .security import (CredentialVault, Principal, current_principal, hash_password, mint_access_token, mint_tool_execution_token,
    mint_tool_service_token,
    require_feature, require_permission, token_hash, verify_password)
from .services import active_rule, audit, mint_execution_grant, new_execution, put_credential, read_proxy, validate_safe_rule


router = APIRouter(prefix="/api/v1")
internal = APIRouter(prefix="/internal/v1")


def account_dict(a):
    return {"id": a.id, "platform_code": a.platform_code, "purpose": a.purpose, "name": a.name,
        "owner_user_id": a.owner_user_id,
        "login_name": a.login_name, "status": a.status, "has_proxy": bool(a.proxy_url_cipher),
        "last_checked_at": a.last_checked_at, "last_check_note": a.last_check_note, "created_at": a.created_at}


def tool_headers(tool: str, request_id: str = "") -> dict[str, str]:
    headers = {"Authorization": f"Bearer {mint_tool_service_token(tool)}"}
    if request_id:
        headers.update({"Idempotency-Key": request_id, "X-Correlation-ID": request_id})
    return headers


def feature_allowed(db: Session, p: Principal, feature: str) -> None:
    org = db.get(models.Organization, p.organization_id)
    if not org or not getattr(org, f"{feature}_enabled", False): raise HTTPException(403, "企业未开通对应功能")
    if p.is_system_admin or p.role == "org_owner": return
    grant = db.scalar(select(models.UserFeatureGrant).where(models.UserFeatureGrant.organization_id == p.organization_id,
        models.UserFeatureGrant.user_id == p.user_id, models.UserFeatureGrant.feature == feature, models.UserFeatureGrant.enabled.is_(True)))
    if not grant: raise HTTPException(403, "管理员尚未分配对应功能权限")


@router.post("/auth/login")
def login(body: schemas.LoginBody, response: Response, db: Session = Depends(get_db)):
    user = db.scalar(select(models.User).where(models.User.email == body.email.lower()))
    if not user or not user.is_active or not verify_password(body.password, user.password_hash): raise HTTPException(401, "邮箱或密码错误，或账号已停用")
    membership = db.scalar(select(models.Membership).where(models.Membership.user_id == user.id))
    token = mint_access_token(user, membership)
    response.set_cookie("console_session", token, max_age=get_settings().jwt_ttl_minutes * 60, httponly=True,
        secure=get_settings().cookie_secure, samesite="lax", path="/")
    return {"ok": True, "token_type": "cookie"}


@router.post("/auth/logout")
def logout(response: Response, console_session: str | None = Cookie(default=None)):
    if console_session:
        try:
            from jose import jwt
            claims = jwt.decode(console_session, get_settings().jwt_secret, algorithms=["HS256"])
            ttl = max(1, int(claims["exp"] - datetime.now(timezone.utc).timestamp()))
            redis_client().setex(f"jwt:blacklist:{claims.get('jti', '')}", ttl, "1")
        except Exception: pass
    response.delete_cookie("console_session", path="/", secure=get_settings().cookie_secure, httponly=True, samesite="lax")
    return {"ok": True}


@router.get("/me")
def me(p: Principal = Depends(current_principal), db: Session = Depends(get_db)):
    user, org = db.get(models.User, p.user_id), db.get(models.Organization, p.organization_id) if p.organization_id else None
    grants = list(db.scalars(select(models.UserFeatureGrant).where(models.UserFeatureGrant.user_id == p.user_id,
        models.UserFeatureGrant.enabled.is_(True))))
    features = {x.feature for x in grants}
    if p.role == "org_owner" or p.is_system_admin: features |= {"selfmedia", "metric"}
    return {"id": user.id, "email": user.email, "name": user.name, "role": p.role,
        "is_system_admin": p.is_system_admin, "organization": {"id": org.id, "name": org.name,
        "selfmedia_enabled": org.selfmedia_enabled, "metric_enabled": org.metric_enabled} if org else None,
        "features": sorted(features), "permissions": sorted(__import__("app.security", fromlist=["ROLE_PERMISSIONS"]).ROLE_PERMISSIONS.get(p.role, set()))}


@router.post("/admin/organizations", status_code=201)
def create_org(body: schemas.OrganizationCreate, p: Principal = Depends(current_principal), db: Session = Depends(get_db)):
    if not p.is_system_admin: raise HTTPException(403, "仅系统管理员可创建企业")
    org = models.Organization(name=body.name, selfmedia_enabled=body.selfmedia_enabled, metric_enabled=body.metric_enabled)
    user = models.User(email=body.owner_email.lower(), name=body.owner_name, password_hash=hash_password(body.owner_password))
    db.add_all([org, user]); db.flush(); db.add(models.Membership(organization_id=org.id, user_id=user.id, role="org_owner"))
    db.commit(); return {"id": org.id, "name": org.name}


@router.get("/members")
def members(p: Principal = Depends(require_permission("members.manage")), db: Session = Depends(get_db)):
    rows = db.execute(select(models.Membership, models.User).join(models.User, models.User.id == models.Membership.user_id)
        .where(models.Membership.organization_id == p.organization_id)).all()
    grants = list(db.scalars(select(models.UserFeatureGrant).where(models.UserFeatureGrant.organization_id == p.organization_id,
        models.UserFeatureGrant.enabled.is_(True))))
    by_user = {}
    for g in grants: by_user.setdefault(g.user_id, []).append(g.feature)
    return [{"id": u.id, "email": u.email, "name": u.name, "role": m.role, "active":u.is_active,"features": by_user.get(u.id, [])} for m, u in rows]


@router.post("/members", status_code=201)
def add_member(body: schemas.MemberCreate, p: Principal = Depends(require_permission("members.manage")), db: Session = Depends(get_db)):
    user = db.scalar(select(models.User).where(models.User.email == body.email.lower()))
    if not user: user = models.User(email=body.email.lower(), name=body.name, password_hash=hash_password(body.password)); db.add(user); db.flush()
    db.add(models.Membership(organization_id=p.organization_id, user_id=user.id, role=body.role))
    for feature in body.features: db.add(models.UserFeatureGrant(organization_id=p.organization_id, user_id=user.id, feature=feature, granted_by=p.user_id))
    db.commit(); return {"id": user.id}


@router.put("/members/{user_id}/features")
def set_features(user_id: str, body: schemas.FeatureGrantUpdate, p: Principal = Depends(require_permission("members.manage")), db: Session = Depends(get_db)):
    if not db.scalar(select(models.Membership).where(models.Membership.organization_id == p.organization_id, models.Membership.user_id == user_id)):
        raise HTTPException(404, "成员不存在")
    for feature in ("selfmedia", "metric"):
        row = db.scalar(select(models.UserFeatureGrant).where(models.UserFeatureGrant.organization_id == p.organization_id,
            models.UserFeatureGrant.user_id == user_id, models.UserFeatureGrant.feature == feature))
        enabled = getattr(body, feature)
        if row: row.enabled = enabled; row.granted_by = p.user_id
        elif enabled: db.add(models.UserFeatureGrant(organization_id=p.organization_id, user_id=user_id, feature=feature, granted_by=p.user_id))
    audit(db, "member.features.update", "user", user_id, org_id=p.organization_id, user_id=p.user_id, detail=body.model_dump())
    db.commit(); return {"ok": True}


def managed_member(db:Session,p:Principal,user_id:str):
    if not db.scalar(select(models.Membership).where(models.Membership.organization_id==p.organization_id,models.Membership.user_id==user_id)): raise HTTPException(404,"成员不存在")
    user=db.get(models.User,user_id)
    if user_id==p.user_id: raise HTTPException(409,"不能在当前会话中禁用或重置自己")
    return user


@router.put("/members/{user_id}/status")
def member_status(user_id:str,body:schemas.MemberStatusUpdate,p:Principal=Depends(require_permission("members.manage")),db:Session=Depends(get_db)):
    user=managed_member(db,p,user_id);user.is_active=body.active
    audit(db,"member.status.update","user",user_id,org_id=p.organization_id,user_id=p.user_id,detail=body.model_dump());db.commit();return{"ok":True}


@router.post("/members/{user_id}/reset-password")
def reset_member_password(user_id:str,body:schemas.PasswordReset,p:Principal=Depends(require_permission("members.manage")),db:Session=Depends(get_db)):
    user=managed_member(db,p,user_id);user.password_hash=hash_password(body.password)
    audit(db,"member.password.reset","user",user_id,org_id=p.organization_id,user_id=p.user_id);db.commit();return{"ok":True}


@router.get("/platforms")
def platforms(p: Principal = Depends(current_principal), db: Session = Depends(get_db)):
    return [{"code": x.code, "name": x.name, "capability": x.capability, "enabled": x.enabled,
        "verification_status":x.verification_status} for x in db.scalars(select(models.Platform))]


@router.put("/admin/platforms/{code}")
def put_platform(code: str, body: schemas.PlatformUpsert, p: Principal = Depends(current_principal), db: Session = Depends(get_db)):
    if not p.is_system_admin: raise HTTPException(403, "仅系统管理员可维护平台规则")
    row = db.get(models.Platform, code) or models.Platform(code=code, name=body.name, capability=body.capability)
    row.name, row.capability, row.enabled = body.name, body.capability, body.enabled; db.add(row); db.flush()
    latest = db.scalar(select(models.PlatformRuleVersion).where(models.PlatformRuleVersion.platform_code == code).order_by(models.PlatformRuleVersion.version.desc()))
    try: validate_safe_rule(body.rule)
    except ValueError as exc: raise HTTPException(422,str(exc)) from exc
    raw = json.dumps(body.rule, ensure_ascii=False, sort_keys=True,separators=(",",":"))
    db.add(models.PlatformRuleVersion(platform_code=code, version=(latest.version + 1 if latest else 1), status="draft",
        rule_json=raw, checksum=hashlib.sha256(raw.encode()).hexdigest(), created_by=p.user_id))
    db.commit(); return {"code": code, "version": latest.version + 1 if latest else 1}


@router.post("/admin/platforms/{code}/rules/{version}/rollout")
def rollout_rule(code:str,version:int,body:schemas.RuleRollout,p:Principal=Depends(current_principal),db:Session=Depends(get_db)):
    if not p.is_system_admin: raise HTTPException(403,"仅系统管理员可灰度规则")
    row=db.scalar(select(models.PlatformRuleVersion).where(models.PlatformRuleVersion.platform_code==code,models.PlatformRuleVersion.version==version))
    if not row: raise HTTPException(404,"规则版本不存在")
    expected={10:{"draft"},50:{"canary_10"},100:{"canary_50"}}[body.percent]
    if row.status not in expected: raise HTTPException(409,f"当前状态 {row.status} 不能进入 {body.percent}%")
    if body.percent==100:
        for old in db.scalars(select(models.PlatformRuleVersion).where(models.PlatformRuleVersion.platform_code==code,models.PlatformRuleVersion.status=="active")): old.status="retired"
        row.status="active"
    else: row.status=f"canary_{body.percent}"
    audit(db,"platform.rule.rollout","platform_rule",row.id,user_id=p.user_id,detail={"percent":body.percent});db.commit();return{"ok":True,"status":row.status}


@router.post("/admin/platforms/{code}/rules/{version}/rollback")
def rollback_rule(code:str,version:int,p:Principal=Depends(current_principal),db:Session=Depends(get_db)):
    if not p.is_system_admin: raise HTTPException(403,"仅系统管理员可回滚规则")
    target=db.scalar(select(models.PlatformRuleVersion).where(models.PlatformRuleVersion.platform_code==code,models.PlatformRuleVersion.version==version))
    if not target: raise HTTPException(404,"规则版本不存在")
    try: validate_safe_rule(json.loads(target.rule_json))
    except ValueError as exc: raise HTTPException(409,f"历史规则不再满足安全策略：{exc}") from exc
    for old in db.scalars(select(models.PlatformRuleVersion).where(models.PlatformRuleVersion.platform_code==code,models.PlatformRuleVersion.status=="active")): old.status="retired"
    target.status="active";audit(db,"platform.rule.rollback","platform_rule",target.id,user_id=p.user_id);db.commit();return{"ok":True,"status":"active"}


@router.get("/accounts")
def accounts(p: Principal = Depends(current_principal), db: Session = Depends(get_db)):
    stmt=select(models.Account).where(models.Account.organization_id == p.organization_id)
    if not(p.is_system_admin or p.role=="org_owner"): stmt=stmt.where(models.Account.owner_user_id==p.user_id)
    return [account_dict(x) for x in db.scalars(stmt.order_by(models.Account.created_at.desc()))]


@router.post("/accounts/{account_id}/validate")
def validate_managed_account(account_id: str, p: Principal = Depends(require_permission("accounts.manage")), db: Session = Depends(get_db)):
    account = db.get(models.Account, account_id)
    if not account or account.organization_id != p.organization_id or (not(p.is_system_admin or p.role=="org_owner") and account.owner_user_id!=p.user_id): raise HTTPException(404, "账号不存在")
    feature = "metric" if account.purpose == "metric" else "selfmedia"; feature_allowed(db, p, feature)
    if get_settings().demo_mode and account.platform_code.startswith("demo-"):
        account.status="healthy"; account.last_checked_at=datetime.now(timezone.utc); account.last_check_note="Sandbox 凭据可用"; db.commit()
        return {"valid":True,"status":account.status,"note":account.last_check_note,"simulated":True}
    tool = feature; execution = new_execution(db, p.organization_id, "account_check", account.id,
        active_rule(db, account.platform_code).id if active_rule(db, account.platform_code) else None)
    grant = mint_execution_grant(db, execution.id); db.commit(); rule = active_rule(db, account.platform_code)
    execution_grant = mint_tool_execution_token(tool, owner_user_id=p.user_id, account_id=account.id,
        platform_code=account.platform_code, scope="account.validate")
    if tool == "selfmedia":
        endpoint="/internal/v1/accounts/health"
        payload={"tenant_id":p.organization_id,"owner_user_id":p.user_id,"platform_code":account.platform_code,
            "execution_grant":execution_grant,"credential_grant":grant,
            "account":{"external_account_id":account.id,"account_name":account.name,"login_name":account.login_name},
            "proxy_url":read_proxy(account)}
    else:
        endpoint="/internal/v1/accounts/probe"
        payload={"tenant_id":p.organization_id,"platform_code":account.platform_code,"execution_grant":execution_grant,
            "credential_grant":{"consume_url":f"{get_settings().internal_base_url.rstrip('/')}/internal/v1/credential-grants/consume","token":grant},
            "adapter":adapter_snapshot(rule,account.platform_code),"proxy":{"url":read_proxy(account)} if read_proxy(account) else None}
    try:
        with httpx.Client(timeout=180) as client:
            result=client.post((get_settings().selfmedia_tool_url if tool=="selfmedia" else get_settings().metric_tool_url).rstrip("/")+endpoint,
                headers=tool_headers(tool,execution.tool_request_id),json=payload).raise_for_status().json()
        valid=bool(result.get("valid",not result.get("error_code") and result.get("status") not in {"failed","unknown"}))
        account.status="healthy" if valid else "expired"; account.last_check_note="平台验证通过" if valid else str(result.get("error_detail") or "平台登录态失效")
        execution.status="success" if valid else "failed"
    except Exception as exc:
        valid=False; account.status="unknown"; account.last_check_note=f"验证工具不可用：{str(exc)[:300]}"; execution.status="failed"; execution.error_code="tool_unavailable"
    account.last_checked_at=datetime.now(timezone.utc); db.commit()
    return {"valid":valid,"status":account.status,"note":account.last_check_note}


@router.post("/accounts/import", status_code=201)
def import_account(body: schemas.AccountImport, p: Principal = Depends(require_permission("accounts.manage")), db: Session = Depends(get_db)):
    platform = db.get(models.Platform, body.platform_code)
    if not platform or not platform.enabled: raise HTTPException(422, "平台不存在或未启用")
    if body.purpose in {"selfmedia", "both"}: require = "selfmedia"
    else: require = "metric"
    org = db.get(models.Organization, p.organization_id)
    if not getattr(org, f"{require}_enabled"): raise HTTPException(403, "企业未开通对应功能")
    if p.role != "org_owner" and not p.is_system_admin:
        grant = db.scalar(select(models.UserFeatureGrant).where(models.UserFeatureGrant.organization_id == p.organization_id,
            models.UserFeatureGrant.user_id == p.user_id, models.UserFeatureGrant.feature == require, models.UserFeatureGrant.enabled.is_(True)))
        if not grant: raise HTTPException(403, "管理员尚未分配对应功能权限")
    account = models.Account(organization_id=p.organization_id, owner_user_id=p.user_id, platform_code=body.platform_code, purpose=body.purpose,
        name=body.name, login_name=body.login_name, status="healthy")
    if body.proxy_url:
        nonce, cipher, _ = CredentialVault().encrypt({"url": body.proxy_url}); account.proxy_url_cipher = nonce + cipher
    db.add(account); db.flush(); put_credential(db, account, body.cookie_bundle)
    audit(db, "account.import", "account", account.id, org_id=p.organization_id, user_id=p.user_id)
    db.commit(); return account_dict(account)


@router.post("/accounts/login-sessions", status_code=201)
def start_login_session(body: schemas.LoginSessionStart, p: Principal = Depends(require_permission("accounts.manage")), db: Session = Depends(get_db)):
    feature_allowed(db, p, body.purpose)
    platform = db.get(models.Platform, body.platform_code)
    if not platform or not platform.enabled or platform.capability not in {body.purpose, "both"}: raise HTTPException(422, "平台不支持所选用途")
    if body.account_id:
        account = db.get(models.Account, body.account_id)
        if not account or account.organization_id != p.organization_id or account.platform_code != body.platform_code or (not(p.is_system_admin or p.role=="org_owner") and account.owner_user_id!=p.user_id): raise HTTPException(404, "目标账号不存在")
    session = models.LoginSession(organization_id=p.organization_id, owner_user_id=p.user_id, account_id=body.account_id, platform_code=body.platform_code,
        purpose=body.purpose, account_name=body.account_name, tool_session_id="")
    db.add(session); db.flush(); rule = active_rule(db, body.platform_code)
    if get_settings().demo_mode and body.platform_code.startswith("demo-"):
        session.status = "waiting"; session.phase = "interactive_login"; session.note = "Sandbox 登录页已准备好"
        remote = {"status": session.status, "phase": session.phase, "page_ready": True, "qr_image": "", "simulated": True}
    else:
        tool = body.purpose
        base = get_settings().selfmedia_tool_url if tool == "selfmedia" else get_settings().metric_tool_url
        external_account_id = body.account_id or ""
        execution_grant = mint_tool_execution_token(tool, owner_user_id=p.user_id, account_id=external_account_id,
            platform_code=body.platform_code, scope="login")
        if tool == "selfmedia":
            endpoint = "/internal/v1/login-sessions"
            payload = {"request_id": session.id, "tenant_id": p.organization_id, "owner_user_id": p.user_id,
                "platform_code": body.platform_code, "external_account_id": external_account_id,
                "execution_grant": execution_grant, "credential_grant": "", "proxy_url": body.proxy_url,
                "adapter_version": "stable", "callback_url": f"{get_settings().internal_base_url.rstrip('/')}/internal/v1/tool-events"}
        else:
            endpoint = "/internal/v1/login/sessions"
            payload = {"tenant_id": p.organization_id, "external_account_id": body.account_id,
                "platform_code": body.platform_code, "adapter": adapter_snapshot(rule, body.platform_code),
                "execution_grant": execution_grant, "proxy": {"url": body.proxy_url} if body.proxy_url else None,
                "callback": None}
        try:
            with httpx.Client(timeout=45) as client:
                res = client.post(base.rstrip("/")+endpoint, headers=tool_headers(tool, session.id), json=payload)
                res.raise_for_status(); remote = res.json()
            session.tool_session_id = remote.get("session_id", "")
            session.status = remote.get("status", "waiting"); session.phase = remote.get("phase", "interactive_login"); session.note = remote.get("note", "")
        except Exception as exc:
            db.rollback(); raise HTTPException(502, f"登录工具不可用：{exc}") from exc
    audit(db, "account.login.start", "login_session", session.id, org_id=p.organization_id, user_id=p.user_id)
    db.commit(); return {"id":session.id,"status":session.status,"phase":session.phase,"note":session.note,**remote}


def owned_login(db: Session, p: Principal, session_id: str):
    row = db.get(models.LoginSession, session_id)
    if not row or row.organization_id != p.organization_id or (not(p.is_system_admin or p.role=="org_owner") and row.owner_user_id!=p.user_id): raise HTTPException(404, "登录会话不存在")
    feature_allowed(db, p, row.purpose); return row


def login_tool_base(row):
    return get_settings().selfmedia_tool_url if row.purpose == "selfmedia" else get_settings().metric_tool_url


def login_tool_path(row):
    return "/internal/v1/login-sessions" if row.purpose == "selfmedia" else "/internal/v1/login/sessions"


@router.get("/accounts/login-sessions/{session_id}")
def login_session_status(session_id: str, p: Principal = Depends(require_permission("accounts.manage")), db: Session = Depends(get_db)):
    row = owned_login(db,p,session_id)
    if get_settings().demo_mode and row.platform_code.startswith("demo-"): return {"id":row.id,"status":row.status,"phase":row.phase,"note":row.note,"page_ready":True,"simulated":True}
    try:
        with httpx.Client(timeout=30) as client: remote=client.get(login_tool_base(row).rstrip("/")+f"{login_tool_path(row)}/{row.tool_session_id}",params={"tenant_id":row.organization_id},headers=tool_headers(row.purpose)).raise_for_status().json()
    except Exception as exc: raise HTTPException(502,f"读取登录状态失败：{exc}") from exc
    row.status=remote.get("status",row.status);row.phase=remote.get("phase",row.phase);row.note=remote.get("note","");db.commit();return {"id":row.id,**remote}


@router.post("/accounts/login-sessions/{session_id}/confirm")
def confirm_login(session_id: str, p: Principal = Depends(require_permission("accounts.manage")), db: Session = Depends(get_db)):
    row=owned_login(db,p,session_id)
    if get_settings().demo_mode and row.platform_code.startswith("demo-"): row.note="已确认登录，等待保存";db.commit();return {"ok":True,"simulated":True}
    try:
        with httpx.Client(timeout=30) as client: return client.post(login_tool_base(row).rstrip("/")+f"{login_tool_path(row)}/{row.tool_session_id}/confirm",params={"tenant_id":row.organization_id},headers=tool_headers(row.purpose)).raise_for_status().json()
    except Exception as exc: raise HTTPException(502,f"确认登录失败：{exc}") from exc


@router.post("/accounts/login-sessions/{session_id}/collect")
def collect_login(session_id: str, p: Principal = Depends(require_permission("accounts.manage")), db: Session = Depends(get_db)):
    row=owned_login(db,p,session_id)
    if get_settings().demo_mode and row.platform_code.startswith("demo-"):
        remote={"complete":True,"credential":{"domain":"demo.invalid","cookies":[]},"account_name":row.account_name or "Sandbox 登录账号","simulated":True}
    else:
        try:
            with httpx.Client(timeout=60) as client: remote=client.post(login_tool_base(row).rstrip("/")+f"{login_tool_path(row)}/{row.tool_session_id}/collect",params={"tenant_id":row.organization_id},headers=tool_headers(row.purpose)).raise_for_status().json()
        except Exception as exc: raise HTTPException(502,f"采集登录态失败：{exc}") from exc
    if not remote.get("complete"): return {"complete":False,"missing":remote.get("missing",[]),"note":remote.get("note","")}
    account=db.get(models.Account,row.account_id) if row.account_id else None
    if not account:
        account=models.Account(organization_id=p.organization_id,owner_user_id=p.user_id,platform_code=row.platform_code,purpose=row.purpose,
            name=remote.get("account_name") or row.account_name or row.platform_code,status="healthy");db.add(account);db.flush()
    else: account.status="healthy"
    credential = remote.get("credential") or remote.get("cookie_bundle") or remote.get("bundle") or {}
    put_credential(db,account,credential);row.account_id=account.id;row.status="success";row.phase="finalizing"
    audit(db,"account.login.collect","account",account.id,org_id=p.organization_id,user_id=p.user_id);db.commit()
    return {"complete":True,"account":account_dict(account),"simulated":bool(remote.get("simulated"))}


@router.post("/accounts/login-sessions/{session_id}/viewer-ticket")
def login_viewer_ticket(session_id: str,p:Principal=Depends(require_permission("accounts.manage")),db:Session=Depends(get_db)):
    row=owned_login(db,p,session_id)
    if get_settings().demo_mode and row.platform_code.startswith("demo-"): return {"viewer_url":"","note":"Sandbox 不需要远程浏览器","simulated":True}
    try:
        with httpx.Client(timeout=30) as client:
            remote=client.post(login_tool_base(row).rstrip("/")+f"{login_tool_path(row)}/{row.tool_session_id}/viewer-tickets",params={"tenant_id":row.organization_id},headers=tool_headers(row.purpose)).raise_for_status().json()
        upstream_path = remote.get("websocket_path") or remote.get("viewer_url")
        if not upstream_path: raise RuntimeError("工具未返回 viewer WebSocket 地址")
        ticket=secrets.token_urlsafe(32)
        redis_client().setex(f"console-viewer:{token_hash(ticket)}", 90, json.dumps({"user_id":p.user_id,
            "organization_id":p.organization_id,"tool":row.purpose,"base_url":login_tool_base(row),"upstream_path":upstream_path}))
        return {"ws_url":f"/api/v1/viewer/{ticket}","expires_in":90}
    except Exception as exc:raise HTTPException(502,f"创建远程画面失败：{exc}") from exc


@router.delete("/accounts/login-sessions/{session_id}",status_code=204)
def cancel_login(session_id:str,p:Principal=Depends(require_permission("accounts.manage")),db:Session=Depends(get_db)):
    row=owned_login(db,p,session_id)
    if not(get_settings().demo_mode and row.platform_code.startswith("demo-")):
        try:
            with httpx.Client(timeout=20) as client:client.delete(login_tool_base(row).rstrip("/")+f"{login_tool_path(row)}/{row.tool_session_id}",params={"tenant_id":row.organization_id},headers=tool_headers(row.purpose))
        except Exception:pass
    row.status="cancelled";db.commit();return Response(status_code=204)


@router.post("/articles", status_code=201)
def create_article(body: schemas.ArticleCreate, p: Principal = Depends(require_feature("selfmedia", "publishing.manage")), db: Session = Depends(get_db)):
    row = models.Article(organization_id=p.organization_id, created_by=p.user_id, **body.model_dump()); db.add(row); db.commit(); return row


@router.get("/articles")
def list_articles(p: Principal = Depends(require_feature("selfmedia", "reports.read")), db: Session = Depends(get_db)):
    stmt=select(models.Article).where(models.Article.organization_id == p.organization_id)
    if not(p.is_system_admin or p.role=="org_owner"): stmt=stmt.where(models.Article.created_by==p.user_id)
    return list(db.scalars(stmt.order_by(models.Article.created_at.desc())))


@router.post("/publish-jobs", status_code=202)
def publish(body: schemas.PublishCreate, p: Principal = Depends(require_feature("selfmedia", "publishing.manage")), db: Session = Depends(get_db)):
    article = db.get(models.Article, body.article_id)
    if not article or article.organization_id != p.organization_id or article.status != "approved" or (not(p.is_system_admin or p.role=="org_owner") and article.created_by!=p.user_id): raise HTTPException(422, "只能发布本人已审核文章")
    account_rows = [db.get(models.Account, x) for x in body.account_ids]
    if any(not x or x.organization_id != p.organization_id or (not(p.is_system_admin or p.role=="org_owner") and x.owner_user_id!=p.user_id) or x.status != "healthy" or x.purpose not in {"selfmedia", "both"} for x in account_rows):
        raise HTTPException(422, "包含不可用或无权访问的自媒体账号")
    prior = db.scalar(select(models.PublishJob).where(models.PublishJob.organization_id == p.organization_id, models.PublishJob.idempotency_key == body.idempotency_key))
    if prior: return {"id": prior.id, "status": prior.status}
    job = models.PublishJob(organization_id=p.organization_id, article_id=article.id, idempotency_key=body.idempotency_key,
        declare_ai_generated=body.declare_ai_generated, created_by=p.user_id); db.add(job); db.flush()
    create_publish_executions(db, job, body.account_ids); audit(db, "publish.create", "publish_job", job.id, org_id=p.organization_id, user_id=p.user_id)
    db.commit(); return {"id": job.id, "status": job.status}


@router.get("/publish-jobs")
def publish_jobs(p: Principal = Depends(require_feature("selfmedia", "reports.read")), db: Session = Depends(get_db)):
    stmt=select(models.PublishJob).where(models.PublishJob.organization_id == p.organization_id)
    if not(p.is_system_admin or p.role=="org_owner"): stmt=stmt.where(models.PublishJob.created_by==p.user_id)
    jobs = list(db.scalars(stmt.order_by(models.PublishJob.created_at.desc())))
    return [{"id": x.id, "article_id": x.article_id, "status": x.status, "created_at": x.created_at,
        "targets": [{"id": t.id, "account_id": t.account_id, "status": t.status, "published_url": t.published_url,
            "error_code": t.error_code, "error_detail": t.error_detail} for t in db.scalars(select(models.PublishTarget).where(models.PublishTarget.job_id == x.id))]} for x in jobs]


@router.post("/metric-tasks", status_code=202)
def metric_task(body: schemas.MetricCreate, p: Principal = Depends(require_feature("metric", "metrics.manage")), db: Session = Depends(get_db)):
    prior = db.scalar(select(models.MetricTask).where(models.MetricTask.organization_id == p.organization_id, models.MetricTask.client_task_id == body.client_task_id))
    if prior: return {"id": prior.id, "status": prior.status}
    task = models.MetricTask(organization_id=p.organization_id, client_task_id=body.client_task_id, name=body.name,
        brand_names_json=json.dumps(body.brand_names, ensure_ascii=False), created_by=p.user_id); db.add(task); db.flush()
    try: create_metric_executions(db, task, body.questions, body.platforms)
    except ValueError as exc: db.rollback(); raise HTTPException(422, str(exc)) from exc
    audit(db, "metric.create", "metric_task", task.id, org_id=p.organization_id, user_id=p.user_id); db.commit(); return {"id": task.id, "status": task.status}


@router.get("/metric-tasks")
def metric_tasks(p: Principal = Depends(require_feature("metric", "reports.read")), db: Session = Depends(get_db)):
    stmt=select(models.MetricTask).where(models.MetricTask.organization_id == p.organization_id)
    if not(p.is_system_admin or p.role=="org_owner"): stmt=stmt.where(models.MetricTask.created_by==p.user_id)
    rows = list(db.scalars(stmt.order_by(models.MetricTask.created_at.desc())))
    return [{"id": x.id, "name": x.name, "status": x.status, "summary": json.loads(x.summary_json), "created_at": x.created_at} for x in rows]


@router.get("/metric-tasks/{task_id}")
def metric_detail(task_id: str, p: Principal = Depends(require_feature("metric", "reports.read")), db: Session = Depends(get_db)):
    task = db.get(models.MetricTask, task_id)
    if not task or task.organization_id != p.organization_id or (not(p.is_system_admin or p.role=="org_owner") and task.created_by!=p.user_id): raise HTTPException(404, "任务不存在")
    queries = list(db.scalars(select(models.MetricQuery).where(models.MetricQuery.task_id == task.id)))
    return {"id": task.id, "name": task.name, "status": task.status, "summary": json.loads(task.summary_json),
        "queries": [{"id": q.id, "platform_code": q.platform_code, "question": q.question, "status": q.status,
            "response_text": q.response_text, "share_url": q.share_url, "citations": json.loads(q.citations_json),
            "insight": json.loads(q.insight_json), "error_code": q.error_code, "error_detail": q.error_detail} for q in queries]}


@router.get("/admin/repair/incidents")
def incidents(p: Principal = Depends(require_permission("repair.manage")), db: Session = Depends(get_db)):
    return list(db.scalars(select(models.RepairIncident).order_by(models.RepairIncident.last_seen_at.desc())))


@router.post("/admin/repair/incidents/{incident_id}/candidates", status_code=201)
def create_candidate(incident_id: str, body: schemas.RepairCandidateCreate, p: Principal = Depends(require_permission("repair.manage")), db: Session = Depends(get_db)):
    incident = db.get(models.RepairIncident, incident_id)
    if not incident: raise HTTPException(404, "故障不存在")
    base = active_rule(db, incident.platform_code)
    row = models.RepairCandidate(incident_id=incident.id, base_rule_version_id=base.id if base else None,
        patch_json=json.dumps(body.patch, ensure_ascii=False), rationale=body.rationale, confidence=body.confidence, created_by=p.user_id)
    db.add(row); db.commit(); return row


@router.post("/admin/repair/incidents/{incident_id}/generate-candidate",status_code=201)
def generate_candidate(incident_id:str,p:Principal=Depends(require_permission("repair.manage")),db:Session=Depends(get_db)):
    cfg=get_settings()
    if not cfg.repair_model_url: raise HTTPException(409,"未配置外部修复模型；请由部署管理员设置 CONSOLE_REPAIR_MODEL_URL")
    incident=db.get(models.RepairIncident,incident_id)
    if not incident: raise HTTPException(404,"故障不存在")
    base=active_rule(db,incident.platform_code)
    evidence=[]
    if incident.last_execution_id:
        for item in db.scalars(select(models.Artifact).where(models.Artifact.execution_id==incident.last_execution_id)):
            evidence.append({"kind":item.kind,"sha256":item.sha256,"temporary_url":presigned("GET",item.object_key,300)})
    request_body={"incident":{"platform_code":incident.platform_code,"capability":incident.capability,"error_code":incident.error_code,
        "step":incident.step,"occurrences":incident.occurrences},"current_rule":json.loads(base.rule_json) if base else {},"evidence":evidence}
    headers={"Authorization":f"Bearer {cfg.repair_model_token}"} if cfg.repair_model_token else {}
    try:
        with httpx.Client(timeout=90,follow_redirects=False) as client:
            remote=client.post(cfg.repair_model_url,headers=headers,json=request_body).raise_for_status().json()
        proposed=remote.get("rule")
        if not isinstance(proposed,dict): raise ValueError("模型响应缺少 rule 对象")
        validate_safe_rule(proposed)
    except Exception as exc: raise HTTPException(502,f"修复候选生成或安全校验失败：{exc}") from exc
    patch=[{"op":"replace","path":"/","value":proposed}]
    row=models.RepairCandidate(incident_id=incident.id,base_rule_version_id=base.id if base else None,
        patch_json=json.dumps(patch,ensure_ascii=False),rationale=str(remote.get("rationale", "外部模型生成；待人工审核"))[:4000],
        confidence=max(0,min(100,int(remote.get("confidence",0)))),created_by=p.user_id,status="draft")
    db.add(row);db.flush();audit(db,"repair.candidate.generate","repair_candidate",row.id,user_id=p.user_id,
        detail={"model_url":cfg.repair_model_url,"evidence_count":len(evidence)});db.commit();return row


@router.post("/admin/repair/candidates/{candidate_id}/canary", status_code=202)
def canary(candidate_id: str, body: schemas.CanaryCreate, p: Principal = Depends(require_permission("repair.manage")), db: Session = Depends(get_db)):
    candidate, account = db.get(models.RepairCandidate, candidate_id), db.get(models.Account, body.account_id)
    if not candidate or not account: raise HTTPException(404, "候选或测试账号不存在")
    row = models.CanaryRun(candidate_id=candidate.id, account_id=account.id, status="running"); db.add(row); db.flush()
    try:
        result=validate_managed_account(account.id,p,db);row.status="success" if result.get("valid") else "failed";row.result_json=json.dumps(result,ensure_ascii=False)
    except Exception as exc:
        row.status="failed";row.result_json=json.dumps({"error":str(exc)},ensure_ascii=False)
    db.commit(); return {"id":row.id,"status":row.status,"result":json.loads(row.result_json)}


@router.post("/admin/repair/candidates/{candidate_id}/approve")
def approve_candidate(candidate_id: str, p: Principal = Depends(require_permission("repair.manage")), db: Session = Depends(get_db)):
    candidate = db.get(models.RepairCandidate, candidate_id)
    if not candidate: raise HTTPException(404, "候选不存在")
    if not db.scalar(select(models.CanaryRun).where(models.CanaryRun.candidate_id == candidate.id, models.CanaryRun.status == "success")):
        raise HTTPException(409, "至少需要一次成功灰度验证")
    candidate.status = "approved"; incident = db.get(models.RepairIncident, candidate.incident_id); incident.status = "resolved"
    db.commit(); return {"ok": True, "note": "候选已批准；发布新规则版本仍需系统管理员执行"}


def _consume_credential(db: Session, token: str):
    grant = db.get(models.ExecutionGrant, token_hash(token)); now = datetime.now(timezone.utc)
    expires = grant.expires_at if grant and grant.expires_at.tzinfo else grant.expires_at.replace(tzinfo=timezone.utc) if grant else now
    if not grant: raise HTTPException(401, "一次性凭据无效")
    if grant.consumed_at or expires < now: raise HTTPException(410, "一次性凭据已消费或过期")
    execution = db.get(models.ExecutionAttempt, grant.execution_id)
    if execution.kind == "publish":
        target = db.get(models.PublishTarget, execution.ref_id); account = db.get(models.Account, target.account_id)
    elif execution.kind == "metric":
        query = db.get(models.MetricQuery, execution.ref_id); account = db.get(models.Account, query.account_id)
    else:
        account = db.get(models.Account, execution.ref_id)
    from .services import read_credential
    credential = read_credential(db, account)
    grant.consumed_at = now; db.commit()
    account_secret = {"external_id": account.id, "account_name": account.name, "cookie_bundle": credential}
    # 同时兼容 selfmedia 的 credential 字段和 metric-runner 的 account 字段。
    return {"credential": credential, "account": account_secret}


@internal.post("/credential-grants/consume")
def consume_credential_grant(body: schemas.CredentialGrantConsume, authorization: str = Header(default=""), db: Session = Depends(get_db)):
    bearer = authorization[7:] if authorization.startswith("Bearer ") else ""
    token = body.grant or bearer
    if not token: raise HTTPException(401, "缺少一次性凭据")
    return _consume_credential(db, token)


@internal.post("/execution-grants/{token}/consume")
def consume_grant_legacy(token: str, db: Session = Depends(get_db)):
    return _consume_credential(db, token)


@internal.post("/tool-events")
async def tool_event(request: Request, x_tool_timestamp: str = Header(default=""), x_tool_nonce: str = Header(default=""),
    x_tool_signature: str = Header(default=""), db: Session = Depends(get_db)):
    raw = await request.body()
    try: timestamp = int(x_tool_timestamp)
    except ValueError: raise HTTPException(401, "invalid timestamp")
    if abs(int(datetime.now(timezone.utc).timestamp()) - timestamp) > 300: raise HTTPException(401, "expired signature")
    signed = x_tool_timestamp.encode() + b"." + x_tool_nonce.encode() + b"." + raw
    secrets_to_try = (get_settings().selfmedia_callback_secret, get_settings().metric_callback_secret)
    valid = any(hmac.compare_digest(hmac.new(secret.encode(), signed, hashlib.sha256).hexdigest(), x_tool_signature)
        for secret in secrets_to_try)
    if not x_tool_nonce or not valid: raise HTTPException(401, "invalid signature")
    try:
        if not redis_client().set(f"tool-nonce:{x_tool_nonce}", "1", ex=600, nx=True): raise HTTPException(409, "replayed nonce")
    except HTTPException: raise
    except Exception: pass
    try: body = schemas.ToolEventBody.model_validate_json(raw)
    except Exception as exc: raise HTTPException(422, "invalid event body") from exc
    if body.event_type.startswith("login."):
        login_row = db.get(models.LoginSession, body.external_task_id or "")
        if not login_row:
            login_row = db.scalar(select(models.LoginSession).where(models.LoginSession.tool_session_id == body.execution_id))
        if login_row:
            login_row.status = body.status; login_row.note = "平台登录已完成" if body.status in {"completed", "succeeded"} else login_row.note
            db.commit(); return {"ok": True}
    execution = db.get(models.ExecutionAttempt, body.execution_id)
    if not execution:
        execution = db.scalar(select(models.ExecutionAttempt).where(models.ExecutionAttempt.tool_execution_id == body.execution_id))
    if not execution and body.external_task_id:
        execution = db.scalar(select(models.ExecutionAttempt).where(models.ExecutionAttempt.tool_request_id == body.external_task_id))
    if not execution and body.payload.get("external_query_id"):
        execution = db.scalar(select(models.ExecutionAttempt).where(models.ExecutionAttempt.ref_id == str(body.payload["external_query_id"])))
    if not execution: raise HTTPException(404, "execution not found")
    if db.scalar(select(models.ExecutionEvent).where(models.ExecutionEvent.event_id == body.event_id)): return {"ok": True, "duplicate": True}
    db.add(models.ExecutionEvent(execution_id=execution.id, event_id=body.event_id, type=body.event_type, payload_json=json.dumps(body.model_dump(), ensure_ascii=False)))
    if body.status in {"succeeded", "failed", "unknown", "cancelled"} or body.event_type in {"execution.completed", "execution.failed", "execution.unknown", "execution.cancelled"}:
        result = dict(body.payload.get("result") or body.payload); result["status"] = body.status; result["send_state"] = body.send_state
        if body.error: result["error"] = body.error
        apply_result(db, execution, result)
    for item in body.evidence:
        key = str(item.get("object_key", ""))
        if key and not db.scalar(select(models.Artifact).where(models.Artifact.object_key == key)):
            db.add(models.Artifact(organization_id=execution.organization_id, execution_id=execution.id,
                kind=str(item.get("kind", "evidence")), object_key=key, sha256=str(item.get("sha256", "")), sensitivity="private"))
    db.commit(); return {"ok": True}


@router.post("/artifacts/{artifact_id}/download-url")
def artifact_url(artifact_id: str, p: Principal = Depends(current_principal), db: Session = Depends(get_db)):
    row = db.get(models.Artifact, artifact_id)
    if not row or (not p.is_system_admin and row.organization_id != p.organization_id): raise HTTPException(404, "文件不存在")
    return {"url": presigned("GET", row.object_key), "expires_in": 600}
