"""Amap Web Service POI v5 adapter. Only the server receives the REST credential."""
from math import hypot, isfinite
from typing import Literal

import httpx
from pydantic import Field

from .core import fail
from .map_phones import split_phones
from .offline import Input

BASE_URL = "https://restapi.amap.com"
PAGE_SIZE = 25


class Search(Input):
    location: str = Field(default="", max_length=200)
    city: str = Field(default="", max_length=120)
    shape: Literal["circle", "rect", "polygon", "keyword"] = "circle"
    industry: str = Field(default="", max_length=120)
    keyword: str = Field(default="", max_length=120)
    center_lng: float | None = Field(default=None, ge=-180, le=180)
    center_lat: float | None = Field(default=None, ge=-90, le=90)
    radius_m: int = Field(default=3000, ge=1, le=50000)
    polygon: str = ""
    page: int = Field(default=1, ge=1, le=10000)
    max_pages: int = Field(default=1, ge=1, le=4)


def coordinates(value):
    try:
        lng, lat = map(float, value.split(","))
        if -180 <= lng <= 180 and -90 <= lat <= 90:
            return lng, lat
    except (ValueError, AttributeError):
        pass
    return None


def suggest(keyword, city, key):
    """Only coordinate-bearing tips are useful for selecting a search center."""
    def normalize(rows):
        items = []
        for row in rows:
            point = coordinates(row.get("location"))
            if point and _text(row, "name"):
                items.append({"id": _text(row, "id"), "name": _text(row, "name"),
                              "district": _text(row, "district") or _text(row, "adname"),
                              "address": _text(row, "address"), "city": _text(row, "cityname") or city,
                              "lng": point[0], "lat": point[1]})
        return items[:10]
    with httpx.Client(timeout=10) as client:
        tips = _get(client, "/v3/assistant/inputtips", key, keywords=keyword, city=city, datatype="all")
        items = normalize(_listing(tips, "tips"))
        if not items:
            places = _get(client, "/v5/place/text", key, keywords=keyword, region=city, page_size=10)
            items = normalize(_listing(places, "pois"))
        return items


def demo_suggestions(keyword, city):
    return [{"id": f"demo-location-{i}", "name": f"{keyword}·{suffix}",
             "district": f"{city or '示范城市'}示范商圈", "address": f"{keyword}示范路{i + 1}号（模拟地址）",
             "city": city or "示范城市", "lng": round(120.1551 + i * .006, 6),
             "lat": round(30.2741 + i * .004, 6)}
            for i, suffix in enumerate(("中心广场", "商业街", "地铁站", "购物中心", "社区服务中心"))]


def _point(point):
    return ",".join(f"{number:.6f}".rstrip("0").rstrip(".") for number in point)


def _polygon(body):
    points = [coordinates(pair) for pair in body.polygon.split("|")]
    if not all(points):
        fail(40001, "请使用经度,纬度并以 | 分隔多边形顶点")
    if points[0] == points[-1]:
        points.pop()
    if body.shape == "rect" and len(points) == 2:
        (x1, y1), (x2, y2) = points
        if x1 == x2 or y1 == y2:
            fail(40001, "矩形的长和宽必须大于零")
        points = [(x1, y1), (x2, y1), (x2, y2), (x1, y2)]
    if len(set(points)) < 3:
        fail(40001, "多边形至少需要三个不同顶点")
    center = tuple(sum(axis) / len(points) for axis in zip(*points))
    return "|".join(_point(point) for point in [*points, points[0]]), center


def _get(client, path, key, **params):
    try:
        response = client.get(BASE_URL + path, params={"key": key, "show_fields": "business", **params})
        response.raise_for_status()
        data = response.json()
    except (httpx.HTTPError, ValueError):
        # Never forward exceptions that could include a query string or the upstream body.
        fail(40001, "高德地图请求失败，请检查网络或稍后重试")
    if not isinstance(data, dict) or str(data.get("status")) != "1":
        fail(40001, "高德地图未接受请求，请检查 Web 服务密钥、查询参数与额度")
    return data


def _listing(data, key):
    values = data.get(key)
    if not isinstance(values, list):
        fail(40001, "高德地图返回的数据格式无效")
    return [item for item in values if isinstance(item, dict)]


def _text(obj, field):
    value = obj.get(field)
    return value.strip() if isinstance(value, str) else ""


def _poi(row):
    business = row.get("business")
    tel = business.get("tel") if isinstance(business, dict) else ""
    if isinstance(tel, list):
        tel = ";".join(part for part in tel if isinstance(part, str))
    tel = tel if isinstance(tel, str) else ""
    mobiles, landlines = split_phones(tel)
    lng, lat = coordinates(row.get("location")) or (None, None)
    try:
        distance = float(row.get("distance"))
    except (ValueError, TypeError):
        distance = 0
    return {"poi_id": _text(row, "id"), "name": _text(row, "name"), "industry": _text(row, "type"),
            "address": _text(row, "address"), "city": _text(row, "cityname"), "district": _text(row, "adname"),
            "distance_m": round(distance) if isfinite(distance) else 0, "lng": lng, "lat": lat,
            "raw_tel": tel, "mobiles": mobiles, "landlines": landlines}


def _geocode(client, body, key):
    query = {"address": body.location}
    if body.city:
        query["city"] = body.city
    locations = _listing(_get(client, "/v3/geocode/geo", key, **query), "geocodes")
    center = locations and coordinates(locations[0].get("location"))
    if not center:
        fail(40001, "无法定位该地名，请明确城市或提供坐标")
    return center, locations[0]


def search(body, key):
    center = None
    if body.center_lng is not None and body.center_lat is not None:
        center = body.center_lng, body.center_lat
    elif body.center_lng is not None or body.center_lat is not None:
        fail(40001, "请同时指定中心点经度和纬度")
    params = {"page_size": PAGE_SIZE}
    keyword = body.keyword or body.industry
    if keyword:
        params["keywords"] = keyword
    items, seen = [], set()
    with httpx.Client(timeout=10) as client:
        if body.shape == "circle":
            endpoint = "around"
            if not center:
                if not body.location:
                    fail(40001, "周边搜索需要中心点坐标或地名")
                center, _ = _geocode(client, body, key)
            params.update(location=_point(center), radius=body.radius_m)
        elif body.shape == "keyword":
            endpoint = "text"
            params["keywords"] = keyword or body.location
            if not params["keywords"]:
                fail(40001, "请输入搜索关键词")
            region = body.city
            if not region and body.location and keyword:
                # The portal sends a district or business area as location, not a city code.
                location, place = _geocode(client, body, key)
                center = center or location
                region = _text(place, "city") or _text(place, "citycode") or _text(place, "adcode")
                if not region:
                    fail(40001, "无法确定搜索城市，请填写城市名称")
            if region:
                params.update(region=region, city_limit="true")
        else:
            endpoint = "polygon"
            params["polygon"], centroid = _polygon(body)
            center = center or centroid
        for page in range(body.page, body.page + body.max_pages):
            result = _get(client, "/v5/place/" + endpoint, key, page_num=page, **params)
            rows = _listing(result, "pois")[:PAGE_SIZE]
            for row in rows:
                item = _poi(row)
                if item["poi_id"] and item["poi_id"] in seen:
                    continue
                seen.add(item["poi_id"])
                items.append(item)
            if len(rows) < PAGE_SIZE:
                break
    if not center:
        center = next(((p["lng"], p["lat"]) for p in items if p["lng"] is not None), (None, None))
    return center, items


# Synthetic shops and numbers for offline preview, never mixed with live search results.
DISTRICT = (("城东", 90, 120), ("鑫源", 180, -110), ("华盛", -320, 90),
            ("邻里", -80, 420), ("万家", 550, 300), ("锦程", -490, -180))


def demo(body):
    lng = body.center_lng if body.center_lng is not None else 112.55
    lat = body.center_lat if body.center_lat is not None else 37.87
    district = body.location or body.city or "示范商圈"
    industry = body.industry or body.keyword or "生活服务"
    items = []
    for index, (brand, x, y) in enumerate(DISTRICT, 1):
        if body.shape == "circle" and hypot(x, y) > body.radius_m:
            continue
        if body.shape == "rect" and (abs(x) > 600 or abs(y) > 350):
            continue
        if body.shape == "polygon" and abs(x) + abs(y) > 550:
            continue
        title = brand + industry
        if body.keyword and body.keyword not in title:
            title += body.keyword
        item = _poi({"id": f"demo-{index}", "name": f"{title}（{district}店）", "type": industry,
                     "cityname": body.city or "太原市", "adname": district, "address": f"{district} {index} 号楼",
                     "distance": hypot(x, y), "location": _point((lng + x / 88000, lat + y / 111000)),
                     "business": {"tel": f"1380000{index:04};0351-000{index:04}"}})
        items.append(item)
    return (lng, lat), sorted(items, key=lambda p: p["distance_m"])
