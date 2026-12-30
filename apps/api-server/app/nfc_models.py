"""NFC inventory and participation records, kept independently of compute billing."""
from sqlalchemy import JSON, ForeignKey, UniqueConstraint
from sqlalchemy.orm import Mapped, mapped_column

from .core import Base
from .offline import Owned


class Store(Owned, Base):
    __tablename__ = "nfc_stores"
    name: Mapped[str]
    address: Mapped[str]
    phone: Mapped[str]
    description: Mapped[str]
    enabled: Mapped[bool]


class Tag(Owned, Base):
    __tablename__ = "nfc_tags"
    tag_code: Mapped[str] = mapped_column(unique=True)
    location_label: Mapped[str] = mapped_column(default="")
    store_id: Mapped[int] = mapped_column(ForeignKey("nfc_stores.id"))
    enabled: Mapped[bool]
    unbound_at: Mapped[str | None]


class Content(Owned, Base):
    """Validated per-kind metadata for the store's copy, topics, share items and tools."""
    __tablename__ = "nfc_content"
    kind: Mapped[str] = mapped_column(index=True)
    store_id: Mapped[int | None] = mapped_column(ForeignKey("nfc_stores.id"))
    enabled: Mapped[bool]
    details: Mapped[dict] = mapped_column(JSON)


class Prize(Owned, Base):
    __tablename__ = "nfc_prizes"
    store_id: Mapped[int | None] = mapped_column(ForeignKey("nfc_stores.id"))
    name: Mapped[str]
    total_stock: Mapped[int]
    remaining_stock: Mapped[int]
    condition: Mapped[str]
    requires_share: Mapped[bool]


class Lottery(Owned, Base):
    __tablename__ = "nfc_lotteries"
    store_id: Mapped[int | None] = mapped_column(ForeignKey("nfc_stores.id"))
    title: Mapped[str]
    prize_id: Mapped[int] = mapped_column(ForeignKey("nfc_prizes.id"))
    prize_ids: Mapped[list | None] = mapped_column(JSON)
    probability_bps: Mapped[int]
    enabled: Mapped[bool]
    start_at: Mapped[str | None]
    end_at: Mapped[str | None]


class Share(Owned, Base):
    __tablename__ = "nfc_shares"
    visitor_key: Mapped[str]
    nickname: Mapped[str]
    store_id: Mapped[int] = mapped_column(ForeignKey("nfc_stores.id"))
    tag_code: Mapped[str]
    share_item_id: Mapped[int] = mapped_column(ForeignKey("nfc_content.id"))
    title: Mapped[str]
    platform: Mapped[str]
    content: Mapped[str] = mapped_column(default="")


class Draw(Owned, Base):
    # Misses consume the same single chance as a winning draw.
    __tablename__ = "nfc_draws"
    __table_args__ = (UniqueConstraint("merchant_id", "lottery_id", "visitor_key"),)
    visitor_key: Mapped[str]
    nickname: Mapped[str]
    store_id: Mapped[int] = mapped_column(ForeignKey("nfc_stores.id"))
    tag_code: Mapped[str]
    lottery_id: Mapped[int] = mapped_column(ForeignKey("nfc_lotteries.id"))
    prize_id: Mapped[int | None] = mapped_column(ForeignKey("nfc_prizes.id"))
    prize_name: Mapped[str | None]
    claim_code: Mapped[str | None] = mapped_column(unique=True)
    verified_at: Mapped[str | None]
