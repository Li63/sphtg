"""Short-lived preview capabilities for browsers and authenticated scene players."""
import hashlib
import hmac
import re
import time

from sqlalchemy import select

from . import identity
from .assets import Asset, check_product_access
from .core import Agent, Merchant, beijing, check_app, fail, now
from .live_models import Scene

PATH = re.compile(r"/media/([0-9]+)/[a-f0-9]{32}\.[a-z0-9]+")
URL_KEYS = {"url", "audio_url", "video_url", "result_url", "preview_url", "cover_url", "file_url",
            "cover_image_url", "detail_images", "screen_urls", "image_url",
            "qr_code_url", "logo_url", "default_avatar_url"}


def signature(path, deadline, scene_id):
    message = f"laike-media\n{path}\n{deadline}\n{scene_id}".encode()
    return hmac.new(identity.SECRET.encode(), message, hashlib.sha256).hexdigest()


def signed_links(data, merchant_id, scene_id=0):
    """Sign only URLs emitted for this owner. Never persist the expiring URL in a ledger."""
    if not merchant_id:
        return data
    deadline = (int(time.time()) // 3600 + 2) * 3600

    def visit(value, key=""):
        if isinstance(value, list):
            return [visit(child, key if key in {"detail_images", "screen_urls"} else "") for child in value]
        if isinstance(value, dict):
            return {k: visit(child, k) for k, child in value.items()}
        if key in URL_KEYS and isinstance(value, str) and value.startswith(f"/media/{merchant_id}/") and PATH.fullmatch(value):
            mac = signature(value, deadline, scene_id)
            return f"{value}?expires={deadline}&scene={scene_id}&sig={mac}"
        return value

    return visit(data)


def authorize(db, request, path):
    parsed = PATH.fullmatch(path)
    if not parsed or len(parsed[1]) > 18:
        fail(40004)
    mid = int(parsed[1])
    asset_id = db.scalar(select(Asset.id).filter_by(url=path, merchant_id=mid))
    if not asset_id:
        fail(40004)
    params = request.query_params
    auth = request.headers.get("authorization", "")
    device_token = None
    if auth:
        if re.fullmatch(r"(?i:bearer) [\w-]{43}", auth):
            device_token = auth.split(" ", 1)[1]
        else:
            who = identity.authenticate(db, request)
            if who.merchant_id != mid:
                fail(10003)
            if beijing(who.merchant.expires_at) <= now():
                fail(20002)
            check_product_access(db, who, asset_id)
            return who

    deadline = params.get("expires", "")
    sid = params.get("scene", "")
    sig = params.get("sig", "")
    if (not re.fullmatch("[0-9]{1,12}", deadline) or int(deadline) <= time.time()
            or not re.fullmatch("[0-9]{1,18}", sid) or not re.fullmatch("[a-f0-9]{64}", sig)
            or not hmac.compare_digest(sig, signature(path, deadline, sid))):
        fail(10003, "请重新获取素材预览地址")
    merchant = db.get(Merchant, mid)
    parent = db.get(Agent, merchant.agent_id) if merchant.agent_id else None
    if merchant.status != "active" or (parent and parent.status != "active"):
        fail(10002)
    if beijing(merchant.expires_at) <= now():
        fail(20002)
    if device_token:
        from .live_device import authenticate
        owner, _ = authenticate(db, int(sid), device_token)
        if owner.id != mid:
            fail(10003)
    if int(sid):
        check_app(db, merchant, "live")
        scene = db.get(Scene, int(sid))
        if not scene or scene.merchant_id != mid or not scene.enabled:
            fail(40004)
