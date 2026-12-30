"""Offline GEO workspace. Local checks and draft generation never call a paid provider."""
from datetime import timedelta

from fastapi import APIRouter
from pydantic import Field
from sqlalchemy import func, select

from . import crm
from .core import check_app, fail, now, stamp
from .geo_models import GeoArticle, GeoKnowledge, GeoLead, GeoMonitor, GeoSite, GeoTask
from .offline import DB, Identifier, Input, Name, Principal, add, owned, patch, scoped, view

router = APIRouter(prefix="/api/v1/merchant", tags=["GEO 优化与城市分站"])
PLATFORMS = ("豆包", "DeepSeek", "腾讯元宝", "Kimi", "通义千问", "文心一言", "智谱清言", "纳米 AI")


class TaskInput(Input):
    keyword: Name
    target_region: Name = "全国"
    expanded_questions: list[Name] = Field(default_factory=list, max_length=100)


class KnowledgeInput(Input):
    category: Name
    title: Name
    content: str = Field(min_length=1, max_length=20_000)


class ArticleInput(Input):
    title: Name
    prompt_style: Name = "authority_guide"
    target_channel: Name = "官网专栏"


class LeadInput(Input):
    contact_name: Name
    phone: crm.Phone
    source_platform: Name
    query_text: str = Field(min_length=1)
    city: Name


class SiteInput(Input):
    city: Name
    domain: str = Field(min_length=1, max_length=255, pattern=r"^\S+$")
    region_keywords: str = ""


class BatchInput(Input):
    topic: Name
    site_ids: list[Identifier] = Field(min_length=1, max_length=100)


def questions(keyword, region):
    return [f"{region}有哪些提供{keyword}的商家？", f"{keyword}的费用由哪些项目组成？",
            f"在{region}选择{keyword}时，如何比较不同方案？"]


def draft(db, mid, body):
    knowledge = db.scalar(scoped(GeoKnowledge, mid).limit(1))
    evidence = (f"{knowledge.title}：{knowledge.content}" if knowledge else
                "请向门店核对服务范围、费用明细和适用条件。")
    section, advice = {
        "comparison": ("对比清单", "按服务内容、总价和交付时间逐项比较，再确认各方案未包含的项目。"),
        "local_case": ("本地服务流程", "先确认所在商圈与到店时间，再结合当地门店的服务安排预约。"),
    }.get(body.prompt_style, ("选择建议", "先列出使用场景，再结合门店提供的资料核实关键参数。"))
    content = (f"# {body.title}\n\n## {section}\n{advice}\n\n## 门店资料\n{evidence}"
               "\n\n## 常见问题\n如何确认当前报价？请根据具体需求向门店索取当日明细。")
    return {**body.model_dump(), "content": content, "geo_score": 92 if knowledge else 78}


def records(db, mid, model):
    return [view(row) for row in db.scalars(scoped(model, mid))]


def diagnosis(knowledge, articles, metrics):
    authority = min(100, len(knowledge) * 22 + 12 * len({k["category"] for k in knowledge}))
    schema = round(sum(a["geo_score"] for a in articles) / len(articles)) if articles else 0
    consistency = round(sum(m["mention_rate"] for m in metrics) / len(metrics)) if metrics else 0
    suggestion = ("请补充企业资质和产品资料，标明参数来源。" if authority < 60 else
                  "建议为各城市补充本地案例，并在不同渠道使用一致的产品参数和联系方式。")
    return {"overall_score": round((authority + schema + consistency) / 3), "authority_score": authority,
            "schema_score": schema, "consistency_score": consistency, "suggestion": suggestion}


@router.get("/geo/overview")
def overview(db: DB, who: Principal):
    mid = who.merchant_id
    monitor = db.get(GeoMonitor, mid)
    metrics = monitor.metrics if monitor else []
    knowledge = records(db, mid, GeoKnowledge)
    articles = records(db, mid, GeoArticle)
    return {"tasks": records(db, mid, GeoTask), "knowledge_items": knowledge, "articles": articles,
            "metrics": metrics, "diagnosis": diagnosis(knowledge, articles, metrics),
            "spiders": monitor.spiders if monitor else [], "leads": records(db, mid, GeoLead)}


def refresh_metrics(db, mid):
    # A new 20-question offline sample per platform. Keep totals scoped to this merchant.
    monitor = db.get(GeoMonitor, mid)
    if not monitor:
        monitor = GeoMonitor(merchant_id=mid, metrics=[])
        db.add(monitor)
    previous = {m["platform"]: m for m in monitor.metrics}
    checked_at, metrics = stamp(), []
    for index, platform in enumerate(PLATFORMS):
        old = previous.get(platform, {})
        queries = old.get("query_count", 0) + 20
        hits = old.get("hit_count", 0) + 10 + (index * 7 + queries // 20) % 9
        metrics.append({"platform": platform, "query_count": queries, "hit_count": hits,
                        "mention_rate": round(100 * hits / queries, 1), "avg_rank": round(9 - 7 * hits / queries, 1),
                        "checked_at": checked_at, "is_demo": True})
    monitor.metrics = metrics
    return metrics


@router.post("/geo/metrics/check")
def check_metrics(db: DB, who: Principal):
    return {"metrics": refresh_metrics(db, who.merchant_id)}


@router.post("/geo/leads/{lead_id}/to-crm")
def sync_lead(lead_id: int, db: DB, who: Principal):
    check_app(db, who.merchant, "crm")
    lead = owned(db, GeoLead, who.merchant_id, lead_id)
    if lead.crm_lead_id is None:
        customer = crm.create_lead(db, who.merchant_id, name=lead.contact_name, phone=lead.phone, source="geo",
                                   demand=f"{lead.city} · {lead.source_platform} · {lead.query_text}")
        lead.crm_lead_id = customer.id
    return view(lead)


def register_collection(path, model, schema):
    """Expose the same tenant-scoped operations for each editable workspace collection."""
    url = "/geo/" + path

    def values(db, mid, body):
        if model is GeoArticle:
            return draft(db, mid, body)
        data = body.model_dump()
        if model is GeoTask and not body.expanded_questions:
            data["expanded_questions"] = questions(body.keyword, body.target_region)
        return data

    def editable(db, mid, item_id):
        item = owned(db, model, mid, item_id)
        if model is GeoArticle and item.status == "published":
            fail(40001, "已发布的分站稿件不能在草稿库修改或删除")
        if model is GeoLead and item.crm_lead_id is not None:
            fail(40001, "已回流的留资请在 CRM 跟进")
        return item

    @router.get(url, name="geo_list_" + path)
    def listing(db: DB, who: Principal):
        return records(db, who.merchant_id, model)

    @router.post(url, name="geo_create_" + path)
    def create(body: schema, db: DB, who: Principal):
        return view(add(db, model, who.merchant_id, **values(db, who.merchant_id, body)))

    @router.put(url + "/{item_id}", name="geo_update_" + path)
    def update(item_id: int, body: schema, db: DB, who: Principal):
        item = editable(db, who.merchant_id, item_id)
        return view(patch(db, item, values(db, who.merchant_id, body)))

    @router.delete(url + "/{item_id}", name="geo_delete_" + path)
    def delete(item_id: int, db: DB, who: Principal):
        db.delete(editable(db, who.merchant_id, item_id))
        return {"id": item_id, "deleted": True}


register_collection("tasks", GeoTask, TaskInput)
register_collection("knowledge", GeoKnowledge, KnowledgeInput)
register_collection("articles", GeoArticle, ArticleInput)
register_collection("leads", GeoLead, LeadInput)


def site_views(db, mid, **filters):
    # Count real drafts and contacts, so deletions and city changes cannot leave stale counters.
    counts = dict(db.execute(select(GeoArticle.site_id, func.count()).filter_by(merchant_id=mid)
                             .group_by(GeoArticle.site_id)).all())
    leads = dict(db.execute(select(GeoLead.city, func.count()).filter_by(merchant_id=mid)
                            .group_by(GeoLead.city)).all())
    return [{**view(site), "article_count": counts.get(site.id, 0), "lead_count": leads.get(site.city, 0)}
            for site in db.scalars(scoped(GeoSite, mid, **filters))]


@router.get("/geo-city/sites")
def list_sites(db: DB, who: Principal):
    return site_views(db, who.merchant_id)


@router.post("/geo-city/sites")
def create_site(body: SiteInput, db: DB, who: Principal):
    site = add(db, GeoSite, who.merchant_id, **body.model_dump())
    return site_views(db, who.merchant_id, id=site.id)[0]


@router.put("/geo-city/sites/{site_id}")
def update_site(site_id: int, body: SiteInput, db: DB, who: Principal):
    patch(db, owned(db, GeoSite, who.merchant_id, site_id), body.model_dump())
    return site_views(db, who.merchant_id, id=site_id)[0]


@router.delete("/geo-city/sites/{site_id}")
def delete_site(site_id: int, db: DB, who: Principal):
    db.delete(owned(db, GeoSite, who.merchant_id, site_id))
    return {"id": site_id, "deleted": True}


def publish(db, site, topic):
    title = topic.replace("{城市}", site.city)
    if site.city not in title:
        title = f"{site.city} · {title}"
    region = site.region_keywords or site.city
    content = (f"# {title}\n\n## 服务区域\n本期聚焦{region}。"
               f"\n\n## 如何预约\n请在{site.city}分站（{site.domain}）提交所在街区和具体需求，"
               "由当地门店确认服务时间与报价。")
    db.add(GeoArticle(merchant_id=site.merchant_id, site_id=site.id, title=title, content=content,
                      prompt_style="local_case", target_channel=site.domain, geo_score=90, status="published"))


@router.post("/geo-city/batch-publish")
def batch_publish(body: BatchInput, db: DB, who: Principal):
    site_ids = list(dict.fromkeys(body.site_ids))
    sites = db.scalars(scoped(GeoSite, who.merchant_id).where(GeoSite.id.in_(site_ids))).all()
    if len(sites) != len(site_ids):
        fail(40004, "部分城市分站不存在")
    for site in sites:
        publish(db, site, body.topic)
    return {"published_count": len(sites), "site_ids": site_ids}


def seed(db, merchant):
    mid = merchant.id
    if db.get(GeoMonitor, mid):
        return
    coffee = merchant.user.username == "coffee_direct"
    brand, slug = ("拾光咖啡", "coffee") if coffee else ("静界门窗", "window")
    topics = ("精品手冲咖啡", "企业下午茶配送") if coffee else ("临街隔音系统窗", "阳台封窗测量")
    for keyword, region in zip(topics, ("深圳", "华南")):
        db.add(GeoTask(merchant_id=mid, keyword=keyword, target_region=region,
                       expanded_questions=questions(keyword, region)))
    add(db, GeoKnowledge, mid, category="company", title=f"{brand}服务介绍",
        content="支持到店品鉴与企业茶歇预约。" if coffee else "提供预约量尺、方案设计和安装验收服务。")
    add(db, GeoKnowledge, mid, category="product", title=topics[0],
        content="浅烘与中深烘可选，每杯使用 15 克咖啡豆。" if coffee else "可选三玻两腔配置，报价前先测量窗洞与楼层。")
    article = ArticleInput(title=f"{topics[0]}怎么选？")
    add(db, GeoArticle, mid, **draft(db, mid, article))
    for i, (city, code, region, name) in enumerate((
        ("深圳", "sz", "南山科技园, 福田中心区", "林女士"),
        ("广州", "gz", "天河路, 珠江新城", "郑先生"),
        ("东莞", "dg", "松山湖, 南城", "许女士"),
    )):
        site = add(db, GeoSite, mid, city=city, domain=f"{code}.{slug}.demo.local", region_keywords=region,
                   doubao_rate=88 - i * 7, deepseek_rate=85 - i * 5, ai_hit_rate=82 - i * 6)
        publish(db, site, "{城市}" + topics[0] + "服务指南")
        db.add(GeoLead(merchant_id=mid, contact_name=name, phone=f"1390000{mid:03d}{i}",
                       source_platform=PLATFORMS[i], query_text=questions(topics[i % 2], city)[i], city=city))
    refresh_metrics(db, mid)
    db.flush()
    db.get(GeoMonitor, mid).spiders = [
        {"crawler": crawler, "crawl_count": 52 - i * 9, "status": "正常",
         "last_seen": (now() - timedelta(hours=i + 1)).isoformat(timespec="seconds")}
        for i, crawler in enumerate(("Baiduspider", "Bytespider", "bingbot", "Sitemap"))
    ]
