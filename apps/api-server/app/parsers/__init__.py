"""Native public-page adapters. No challenge solving or private endpoints."""
from . import douyin, xiaohongshu, kuaishou, bilibili, weixin
ADAPTERS = {m.__name__.rsplit('.', 1)[-1]: m for m in (douyin, xiaohongshu, kuaishou, bilibili, weixin)}
