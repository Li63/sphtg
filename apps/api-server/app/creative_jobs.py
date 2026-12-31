"""Shared tenant, pricing and settlement rules for the creative workbenches."""
from sqlalchemy import select

from . import assets, billing, matrix
from .billing_models import Spec
from .billing_queries import history_agent_id
from .core import Merchant, check_app, fail


def visible(db, user, model, *, source_asset=None):
    query = select(model).where(model.merchant_id == user.merchant_id)
    agent_id = history_agent_id(db, user)
    if agent_id is not None:
        query = query.where(model.agent_id == agent_id)
        if source_asset is not None:
            # Reusing an older agency's product must not mint a new preview capability.
            hidden = assets.previous_output_ids(db.get_bind().dialect.name, user.merchant_id, agent_id)
            query = query.where(source_asset.is_(None) | source_asset.not_in(hidden))
    return query


def note_revision(row, agent_id):
    # A mutable draft spanning owners cannot safely be delegated to either agency.
    # The merchant and admin keep the draft. Each task retains its own agency snapshot.
    if row.agent_id != agent_id:
        row.agent_id = None


def get_asset(db, user, asset_id, kind):
    asset = assets.get_asset(db, user.merchant_id, asset_id)
    assets.check_product_access(db, user, asset_id)
    if asset.media_type != kind:
        fail(40001, "所选素材类型不匹配")
    return asset


def start(db, user, app_code, spec_key, quantity, title, *, ref_count=0, model_code=None):
    query = select(Spec).filter_by(app_code=app_code, spec_key=spec_key)
    if model_code:
        query = query.filter_by(model_code=model_code)
    spec = db.scalar(query)
    if not spec:
        fail(20005)
    if ref_count > spec.max_ref_images:
        fail(40001, f"最多选用 {spec.max_ref_images} 张参考图")
    task = billing.start_task(db, user.merchant, spec, quantity)
    task.title = title
    return task


def run_text(db, user, row, app_code, spec_key, producer, serialize):
    """Local text transforms need only a single short transaction."""
    task = start(db, user, app_code, spec_key, 1, row.name)
    try:
        changes = producer()
    except Exception:
        reason = "文案处理失败，已全额退回算力"
        billing.fail_task(db, task, reason)
        fail(40001, reason, {"task_id": task.task_id}, persist=True)
    for field, value in changes.items():
        setattr(row, field, value)
    note_revision(row, task.agent_id)
    row.task_id = task.task_id
    text = changes.get("enhanced_text") or changes["original_text"]
    billing.finish_task(db, task, [{"text": text}], provider="mock")
    return serialize(row)


def deliver(db, user, task, pending, producer, complete, *, provider="mock"):
    """Reuse matrix's precharge receipt and failure recovery for all files of one creation."""
    def publish(final, current):
        merchant = final.get(Merchant, current.merchant_id)
        check_app(final, merchant, current.app_code)
        for output in current.outputs:
            assets.reference(final, current.merchant_id, output["asset_id"], "creative_output", current.task_id)
        return complete(final, current)

    def files():
        result = producer()
        outputs = result if isinstance(result, list) else [result]
        if not outputs or (task.service_type == "video" and outputs[0][1] != "video"):
            raise ValueError("未得到有效的创作文件")
        yield from outputs

    return matrix.produce_media(db, user.merchant, task, pending, files, publish, provider)


def run_media(db, user, row, app_code, spec_key, quantity, producer, serialize, *, provider="mock"):
    matrix.require_space(user.merchant)
    task = start(db, user, app_code, spec_key, quantity, row.name)
    snapshot = serialize(row)
    pending = {**snapshot, "task_id": task.task_id, "status": "pending"}

    def complete(final, current):
        # A merchant may edit a draft or revoke portrait rights while FFmpeg is running.
        # Never publish an obsolete result over a more recent version.
        saved = final.get(type(row), row.id)
        if not saved or saved.merchant_id != current.merchant_id or serialize(saved) != snapshot:
            fail(40009, "草稿已变更，本次任务已退回算力，请重新提交")
        if app_code == "digital_human":
            from .digital_human import require_avatar
            require_avatar(final, user, saved.avatar_id)
        note_revision(saved, current.agent_id)
        saved.task_id = current.task_id
        url = current.outputs[0]["url"]
        if spec_key == "voice":
            saved.audio_url, saved.video_url, saved.status = url, None, "voiced"
        else:
            saved.video_url, saved.status = url, "rendered"
        final.flush()
        return serialize(saved)

    return deliver(db, user, task, pending, producer, complete, provider=provider)
