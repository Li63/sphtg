"""Tenant-owned GEO workbench records and latest offline monitoring sample."""
from sqlalchemy import JSON, ForeignKey, UniqueConstraint
from sqlalchemy.orm import Mapped, mapped_column

from .commerce import TenantRow
from .core import Base


class GeoTask(TenantRow, Base):
    __tablename__ = "geo_tasks"
    keyword: Mapped[str]
    target_region: Mapped[str]
    expanded_questions: Mapped[list] = mapped_column(JSON)
    status: Mapped[str] = mapped_column(default="active")


class GeoKnowledge(TenantRow, Base):
    __tablename__ = "geo_knowledge"
    category: Mapped[str]
    title: Mapped[str]
    content: Mapped[str]


class GeoSite(TenantRow, Base):
    __tablename__ = "geo_sites"
    __table_args__ = (UniqueConstraint("merchant_id", "domain"),)
    city: Mapped[str]
    domain: Mapped[str]
    region_keywords: Mapped[str]
    doubao_rate: Mapped[int] = mapped_column(default=0)
    deepseek_rate: Mapped[int] = mapped_column(default=0)
    ai_hit_rate: Mapped[int] = mapped_column(default=0)
    status: Mapped[str] = mapped_column(default="active")


class GeoArticle(TenantRow, Base):
    __tablename__ = "geo_articles"
    site_id: Mapped[int | None] = mapped_column(ForeignKey("geo_sites.id", ondelete="SET NULL"), index=True)
    title: Mapped[str]
    prompt_style: Mapped[str]
    target_channel: Mapped[str]
    content: Mapped[str]
    geo_score: Mapped[int]
    status: Mapped[str] = mapped_column(default="draft")


class GeoLead(TenantRow, Base):
    __tablename__ = "geo_leads"
    contact_name: Mapped[str]
    phone: Mapped[str]
    source_platform: Mapped[str]
    query_text: Mapped[str]
    city: Mapped[str]
    crm_lead_id: Mapped[int | None] = mapped_column(ForeignKey("crm_leads.id"))


class GeoMonitor(Base):
    __tablename__ = "geo_monitors"
    merchant_id: Mapped[int] = mapped_column(ForeignKey("merchants.id"), primary_key=True)
    metrics: Mapped[list] = mapped_column(JSON, default=list)
    spiders: Mapped[list] = mapped_column(JSON, default=list)
