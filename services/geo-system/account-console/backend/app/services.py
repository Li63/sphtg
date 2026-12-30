import hashlib
import json
import uuid
from datetime import datetime, timedelta, timezone

from fastapi import HTTPException
from sqlalchemy import select
from sqlalchemy.orm import Session

from . import models
from .security import CredentialVault, random_token, token_hash


def audit(db: Session, action: str, resource_type: str, resource_id: str = "", *, org_id: str | None = None, user_id: str | None = None, detail: dict | None = None):
    db.add(models.AuditLog(organization_id=org_id, actor_user_id=user_id, action=action, resource_type=resource_type,
        resource_id=resource_id, detail_json=json.dumps(detail or {}, ensure_ascii=False)))


def org_feature(db: Session, org_id: str, feature: str) -> models.Organization:
    org = db.get(models.Organization, org_id)
    if not org or org.status != "active":
        raise HTTPException(403, "企业不存在或已停用")
    if not getattr(org, f"{feature}_enabled", False):
        raise HTTPException(403, f"企业未开通{feature}功能")
    return org


def put_credential(db: Session, account: models.Account, bundle: dict):
    version = account.credential_version + 1
    nonce, ciphertext, fingerprint = CredentialVault().encrypt(bundle)
    db.add(models.AccountCredential(account_id=account.id, version=version, nonce=nonce, ciphertext=ciphertext, fingerprint=fingerprint))
    account.credential_version = version


def read_credential(db: Session, account: models.Account):
    row = db.scalar(select(models.AccountCredential).where(models.AccountCredential.account_id == account.id,
        models.AccountCredential.version == account.credential_version))
    if not row:
        raise HTTPException(409, "账号缺少有效登录凭据")
    return CredentialVault().decrypt(row.nonce, row.ciphertext)


def read_proxy(account: models.Account) -> str:
    if not account.proxy_url_cipher:
        return ""
    raw = account.proxy_url_cipher
    return CredentialVault().decrypt(raw[:12], raw[12:]).get("url", "")


def active_rule(db: Session, platform_code: str):
    return db.scalar(select(models.PlatformRuleVersion).where(models.PlatformRuleVersion.platform_code == platform_code,
        models.PlatformRuleVersion.status == "active").order_by(models.PlatformRuleVersion.version.desc()))


def validate_safe_rule(rule: dict) -> None:
    banned={"script","eval","javascript","js","extra_js","generating_js","logged_in_check_js","account_name_js"}
    actions={"navigate","click","fill","press","scroll","wait","assert_visible","assert_url"}
    def walk(value,path="rule"):
        if isinstance(value,dict):
            for key,child in value.items():
                normalized=key.lower().strip()
                if normalized in banned or normalized.endswith("_js"): raise ValueError(f"禁止脚本字段：{path}.{key}")
                if normalized.endswith("steps"):
                    if not isinstance(child,list) or len(child)>30: raise ValueError(f"步骤列表非法：{path}.{key}")
                    for step in child:
                        if not isinstance(step,dict) or step.get("action") not in actions: raise ValueError("规则包含非白名单动作")
                        timeout=int(step.get("timeout_ms",1000))
                        if timeout<100 or timeout>30000: raise ValueError("步骤 timeout_ms 必须为 100..30000")
                walk(child,f"{path}.{key}")
        elif isinstance(value,list):
            if len(value)>500: raise ValueError(f"数组过大：{path}")
            for item in value: walk(item,path)
        elif isinstance(value,str) and len(value)>100000: raise ValueError(f"字段过大：{path}")
    walk(rule)


def new_execution(db: Session, org_id: str, kind: str, ref_id: str, rule_version_id: str | None = None):
    row = models.ExecutionAttempt(organization_id=org_id, kind=kind, ref_id=ref_id,
        tool_request_id=str(uuid.uuid4()), rule_version_id=rule_version_id)
    db.add(row); db.flush()
    return row


def mint_execution_grant(db: Session, execution_id: str):
    token = random_token()
    db.add(models.ExecutionGrant(token_hash=token_hash(token), execution_id=execution_id,
        expires_at=datetime.now(timezone.utc) + timedelta(seconds=120)))
    db.flush()
    return token


def incident_for(db: Session, execution: models.ExecutionAttempt, platform_code: str, capability: str, error_code: str, step: str = ""):
    fingerprint = hashlib.sha256(f"{platform_code}|{capability}|{error_code}|{step}|{execution.rule_version_id or ''}".encode()).hexdigest()
    row = db.scalar(select(models.RepairIncident).where(models.RepairIncident.fingerprint == fingerprint))
    if row:
        row.occurrences += 1; row.last_seen_at = datetime.now(timezone.utc); row.last_execution_id = execution.id
    else:
        row = models.RepairIncident(platform_code=platform_code, capability=capability, error_code=error_code,
            step=step, fingerprint=fingerprint, last_execution_id=execution.id)
        db.add(row)
    return row
