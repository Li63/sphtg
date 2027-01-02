"""Model tariffs and expiring merchant quotations, isolated from the legacy tariff catalog."""
import hashlib
import json
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from types import SimpleNamespace
from uuid import uuid4

from sqlalchemy import JSON, inspect, select, text
from sqlalchemy.orm import Mapped, mapped_column

from . import billing
from .billing_models import Spec
from .core import Base, BusinessError, Points, fail, money, stamp
from .creative_catalog import CreativeTemplate, DEFAULT_VIDEO_MODEL, check_creative_app


class AIModelPrice(Base):
    __tablename__ = 'ai_model_prices'
    channel_id: Mapped[int] = mapped_column(primary_key=True)
    model_code: Mapped[str] = mapped_column(primary_key=True)
    base_price_points: Mapped[Decimal | None] = mapped_column(Points())
    billing_unit: Mapped[str]
    version: Mapped[str] = mapped_column(default=lambda: uuid4().hex)


class CreativeQuote(Base):
    __tablename__ = 'creative_quotes'
    quote_id: Mapped[str] = mapped_column(primary_key=True)
    merchant_id: Mapped[int] = mapped_column(index=True)
    app_code: Mapped[str]
    parameters: Mapped[dict] = mapped_column(JSON)
    pricing: Mapped[dict] = mapped_column(JSON)
    price_version: Mapped[str]
    expires_at: Mapped[str]
    created_at: Mapped[str] = mapped_column(default=stamp)
    task_id: Mapped[str | None]


def migrate(db):
    columns = {c['name'] for c in inspect(db.connection()).get_columns('tasks')}
    if 'billing_unit' not in columns:
        db.execute(text('ALTER TABLE tasks ADD COLUMN billing_unit VARCHAR'))


def default_unit(capability):
    return {'video_gen': 'second', 'image_gen': 'image'}.get(capability, 'call')


def save_model_prices(db, row, models):
    for model in models:
        supplied = model.model_fields_set
        existing = db.get(AIModelPrice, (row.id, model.id))
        if existing is None:
            existing = AIModelPrice(channel_id=row.id, model_code=model.id,
                                    billing_unit=default_unit(row.capability), base_price_points=None)
            db.add(existing)
        before = (existing.base_price_points, existing.billing_unit)
        if 'base_price_points' in supplied:
            existing.base_price_points = model.base_price_points
        if 'billing_unit' in supplied and model.billing_unit:
            existing.billing_unit = model.billing_unit
        if before != (existing.base_price_points, existing.billing_unit):
            existing.version = uuid4().hex
    db.flush()


def admin_models(db, row):
    result = []
    for model in row.models_json:
        price = db.get(AIModelPrice, (row.id, model['id']))
        result.append({**model, 'base_price_points': money(price.base_price_points) if price and price.base_price_points is not None else None,
                       'billing_unit': price.billing_unit if price else default_unit(row.capability)})
    return result


def spec_for(db, app_code, spec_key=None, template=None):
    key = spec_key or ('video_second' if app_code == 'video_gen' else 'render' if app_code in ('shop_review', 'short_drama')
                       else ('set_6_pages' if template and template.page_count == 6 else 'single_poster') if app_code == 'ecom_detail' else 'single_image')
    query = select(Spec).filter_by(app_code=app_code, spec_key=key)
    if app_code == 'video_gen':
        query = query.filter_by(model_code=template.model_code if template else DEFAULT_VIDEO_MODEL)
    spec = db.scalar(query)
    if spec is None:
        fail(20005)
    return spec


def requires_quote(db, channel_id, model_code, spec):
    tariff = db.get(AIModelPrice, (channel_id, model_code)) if channel_id else None
    return tariff is not None and (tariff.base_price_points is not None or tariff.billing_unit != spec.billing_unit)


def model_price(db, merchant, app_code, channel_id, model_code, *, duration=15, spec_key=None, template=None, llm=False):
    spec = spec_for(db, app_code, spec_key, template)
    tariff = db.get(AIModelPrice, (channel_id, model_code)) if channel_id else None
    unit = 'call' if llm else tariff.billing_unit if tariff else 'second' if app_code in ('video_gen', 'shop_review', 'short_drama') else 'image' if channel_id else spec.billing_unit
    base = tariff.base_price_points if tariff and tariff.base_price_points is not None else Decimal('2.00') if llm else spec.base_price_points
    # A legacy six-page package inherits its package price; explicit image tariffs charge six images.
    image_count = 6 if spec.spec_key == 'set_6_pages' else 1
    if unit == 'image' and image_count > 1 and spec.billing_unit != 'image' and not (tariff and tariff.base_price_points is not None):
        base = billing._rounded(base / image_count) if base is not None else None
    quantity = duration if unit == 'second' else image_count if unit == 'image' else 1
    effective = SimpleNamespace(id=spec.id, base_price_points=base, status='active' if base and base > 0 else 'unpriced', billing_unit=unit)
    pricing = billing.quote(db, merchant.agent_id, effective, quantity)
    rule = billing._override(db, merchant.agent_id, spec)
    return {**pricing, 'billable_quantity': quantity, 'spec_id': spec.id,
            'model_code': model_code, 'tariff_version': tariff.version if tariff else '', 'agent_id': merchant.agent_id,
            'agent_price_version': [rule.pricing_mode, money(rule.markup_pct)] if rule else []}


def public_price(pricing):
    unit = {'second': '秒', 'image': '张', 'call': '次', 'piece': '张', 'set': '套'}.get(pricing['billing_unit'], '次')
    return {'sale_unit_price': pricing['sale_unit_price'], 'billing_unit': pricing['billing_unit'],
            'billable_quantity': pricing['billable_quantity'], 'estimated_total': pricing['sale_total'],
            'price_label': f"{pricing['sale_unit_price']} 积分/{unit}", 'priced': True}


def priced_catalog(db, merchant, app_code, catalog, *, duration=15, spec_key=None, template_id=None):
    template = get_template(db, app_code, template_id)
    for item in catalog['models']:
        spec = spec_for(db, app_code, spec_key, template)
        item['max_ref_images'] = min(item.get('max_ref_images', 0), spec.max_ref_images)
        if not item['max_ref_images'] and 'supported_modes' in item:
            item['supported_modes'] = [m for m in item['supported_modes'] if m != 'reference_images']
        try:
            pricing = model_price(db, merchant, app_code, item.get('channel_id'), item['model_code'],
                                  duration=duration, spec_key=spec_key, template=template)
            item.update(public_price(pricing))
        except BusinessError as exc:
            if exc.code != 20005:
                raise
            item.update(sale_unit_price=None, estimated_total=None, priced=False, price_label='暂未定价')
    return catalog


def get_template(db, app_code, template_id):
    template = db.get(CreativeTemplate, template_id) if template_id else None
    if template_id and (not template or not template.enabled or template.app_code != app_code):
        fail(40001, '模板不属于本应用或已下架')
    return template


def snapshot(db, merchant, app_code, params, *, permission_app=None):
    from . import ai_providers, creative_media
    if permission_app:
        from .core import check_app
        check_app(db, merchant, permission_app)
    else:
        check_creative_app(db, merchant, app_code)
    template = get_template(db, app_code, params.get('template_id'))
    video = app_code in ('video_gen', 'shop_review', 'short_drama')
    duration = params.get('duration_sec')
    duration = duration if duration is not None else (template.duration_sec if template else 15)
    if video and (type(duration) is not int or not 1 <= duration <= 60):
        fail(40001, '成片时长必须为 1 至 60 秒')
    catalog = ai_providers.model_catalog(db, merchant, app_code, 'video_gen' if video else 'image_gen', demo=creative_media.demo_environment())
    selected = next((m for m in catalog['models'] if m['model_code'] == params.get('model_code') and m.get('channel_id') == params.get('channel_id')), None)
    if not selected:
        fail(40001, '请选择已启用通道的上架模型')
    pricing = model_price(db, merchant, app_code, selected.get('channel_id'), selected['model_code'], duration=duration,
                          spec_key=params.get('spec_key'), template=template)
    spec = db.get(Spec, pricing['spec_id'])
    normalized = {'channel_id': selected.get('channel_id'), 'model_code': selected['model_code'],
                  'template_id': params.get('template_id'), 'spec_key': spec.spec_key,
                  'duration_sec': duration if video else None,
                  'aspect_ratio': params.get('aspect_ratio') or (template.aspect_ratio if template else '9:16' if video else '1:1'),
                  'resolution': (params.get('resolution') or (selected.get('resolutions') or ['768p' if selected['provider_type'] == 'qlmai' else '720p'])[0]).lower() if video else None}
    from .creative_capabilities import validate_generation
    if video or params.get('generation_mode'):
        normalized.update(validate_generation(db, merchant, params, selected, duration=duration, spec_limit=spec.max_ref_images, video=video))
    if params.get('draft_id'):
        from .creative_drafts import CreativeDraft
        draft = db.get(CreativeDraft, params['draft_id'])
        if not draft or draft.merchant_id != merchant.id or draft.agent_id != merchant.agent_id or draft.app_code != (permission_app or app_code):
            fail(40004)
    if selected.get('ratios') and normalized['aspect_ratio'] not in selected['ratios']:
        fail(40001, '所选模型不支持此画面比例')
    if video and selected.get('resolutions') and normalized['resolution'] not in selected['resolutions']:
        fail(40001, '所选模型不支持此清晰度')
    version = hashlib.sha256(json.dumps(pricing, sort_keys=True).encode()).hexdigest()
    return normalized, pricing, version


def issue(db, merchant, app_code, params, *, permission_app=None):
    normalized, pricing, version = snapshot(db, merchant, app_code, params, permission_app=permission_app)
    row = CreativeQuote(quote_id='quote_' + uuid4().hex, merchant_id=merchant.id, app_code=permission_app or app_code,
                        parameters=normalized, pricing=pricing, price_version=version,
                        expires_at=(datetime.now(timezone.utc) + timedelta(minutes=5)).isoformat())
    db.add(row)
    db.flush()
    total = Decimal(pricing['sale_total'])
    return {**public_price(pricing), 'quote_id': row.quote_id, 'expires_at': row.expires_at,
            'balance': money(merchant.credit_balance), 'remaining_balance': money(merchant.credit_balance - total),
            'can_submit': merchant.credit_balance >= total}


def validate(db, merchant, app_code, quote_id, params, *, permission_app=None):
    row = db.get(CreativeQuote, quote_id)
    message = '报价已过期、价格或参数已变更，请重新确认报价'
    if not row or row.merchant_id != merchant.id or row.app_code != (permission_app or app_code) or row.expires_at <= datetime.now(timezone.utc).isoformat() or row.task_id:
        fail(40009, message)
    try:
        normalized, _, version = snapshot(db, merchant, app_code, params, permission_app=permission_app)
    except BusinessError:
        fail(40009, message)
    if normalized != row.parameters or version != row.price_version:
        fail(40009, message)
    return row
