import hashlib
import json

from sqlalchemy import select
from sqlalchemy.orm import Session

from .config import get_settings
from .models import (Account, Article, Membership, Organization, Platform, PlatformRuleVersion, User,
    UserFeatureGrant)
from .security import hash_password
from .services import put_credential


def bootstrap(db: Session) -> None:
    cfg = get_settings()
    user = db.scalar(select(User).where(User.email == cfg.bootstrap_email.lower()))
    if not user:
        user = User(email=cfg.bootstrap_email.lower(), name="系统管理员", password_hash=hash_password(cfg.bootstrap_password), is_system_admin=True)
        db.add(user); db.flush()
    membership = db.scalar(select(Membership).where(Membership.user_id == user.id))
    if not membership:
        org = Organization(name="演示企业", selfmedia_enabled=True, metric_enabled=True)
        db.add(org); db.flush(); db.add(Membership(organization_id=org.id, user_id=user.id, role="org_owner"))
        db.add_all([UserFeatureGrant(organization_id=org.id, user_id=user.id, feature="selfmedia", granted_by=user.id),
            UserFeatureGrant(organization_id=org.id, user_id=user.id, feature="metric", granted_by=user.id)])
    else:
        org = db.get(Organization, membership.organization_id)
    seeds = [
        ("demo-selfmedia", "Sandbox 自媒体", "selfmedia", {"home_url": "https://demo.invalid", "login_url": "https://demo.invalid/login"}, "verified"),
        ("demo-ai", "Sandbox AI", "metric", {"home_url": "https://demo.invalid/chat", "input_selectors": ["textarea"], "response_selectors": [".answer"]}, "verified"),
    ]
    selfmedia_catalog={"toutiao":"今日头条","baijiahao":"百家号","zhihu":"知乎","sohu":"搜狐号","netease":"网易号",
        "bilibili":"哔哩哔哩","weixin_mp":"微信公众号","xiaohongshu":"小红书","smzdm":"什么值得买","qiehao":"企鹅号",
        "douyin":"抖音","douyin_article":"抖音文章"}
    metric_catalog={"doubao":"豆包","deepseek":"DeepSeek","qianwen":"通义千问","tencent_yuanbao":"腾讯元宝",
        "wenxin":"文心一言","kimi":"Kimi","nano_ai":"纳米 AI"}
    seeds += [(code,name,"selfmedia",{},"unverified") for code,name in selfmedia_catalog.items()]
    seeds += [(code,name,"metric",{},"unverified") for code,name in metric_catalog.items()]
    for code, name, capability, rule, verification in seeds:
        if not db.get(Platform, code): db.add(Platform(code=code, name=name, capability=capability, enabled=True,verification_status=verification)); db.flush()
        if not db.scalar(select(PlatformRuleVersion).where(PlatformRuleVersion.platform_code == code)):
            raw = json.dumps(rule, ensure_ascii=False, sort_keys=True)
            db.add(PlatformRuleVersion(platform_code=code, version=1, status="active", rule_json=raw,
                checksum=hashlib.sha256(raw.encode()).hexdigest(), created_by=user.id))
    db.flush()
    if cfg.demo_mode:
        for code, purpose, name in [("demo-selfmedia", "selfmedia", "Sandbox 发布账号"), ("demo-ai", "metric", "Sandbox AI 账号")]:
            account = db.scalar(select(Account).where(Account.organization_id == org.id, Account.platform_code == code))
            if not account:
                account = Account(organization_id=org.id, owner_user_id=user.id, platform_code=code, purpose=purpose, name=name, status="healthy")
                db.add(account); db.flush(); put_credential(db, account, {"domain": "demo.invalid", "cookies": []})
        if not db.scalar(select(Article).where(Article.organization_id == org.id)):
            db.add(Article(organization_id=org.id, title="第一篇 Sandbox 发布文章", content="这是一篇用于验证发布流程的演示文章。",
                summary="无需平台注册账号即可验证任务闭环。", status="approved", created_by=user.id))
    db.commit()
