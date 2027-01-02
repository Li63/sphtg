"""Storefront sections supported by the native WeChat miniapp."""
from .identity import demo_mode

TAB_BAR = [
    {"label": "首页", "target": "index"}, {"label": "选购", "target": "menu"},
    {"label": "订单", "target": "orders"}, {"label": "我的", "target": "mine"},
]

# The order of sections follows the customer journey for each industry.
STYLES = {
    "food_red": {
        "name": "烟火食堂 · 暖红", "colors": ("#c62d33", "#fff8f3", "#ffe7db", "#792332"),
        "heroes": [("当季菜单", "好好吃一顿", "从开胃小碟到饭后甜点，挑一桌喜欢的菜"),
                   ("两人食", "下班了，一起吃饭", "选好套餐，再约个方便的时间")],
        "search": "找双人餐、家庭聚餐或下午茶", "icon": "🥘", "products": ("招牌套餐", "double"),
        "notice": "到店请先出示团购券，忌口与过敏原可提前致电确认。",
        "booking": ("预订餐位", "按用餐人数和时间安排，聚会从容开席"),
        "order": "search banner quick_nav coupon_bar notice product_list booking_entry store_card reviews member_banner",
    },
    "coffee_gold": {
        "name": "日光咖啡 · 暖金", "colors": ("#98602b", "#faf6ef", "#f8e7cb", "#3b3029"),
        "heroes": [("午后小聚", "和你，分一壶手冲", "从今天的豆单里，挑一杯合心意的风味"),
                   ("早安计划", "早餐配一杯刚好的咖啡", "看看本周的咖啡与轻食组合")],
        "search": "搜索手冲、拿铁或甜点", "icon": "☕", "products": ("今日咖啡与轻食", "large"),
        "notice": "如需调整冰量或更换奶种，点单时告诉咖啡师。",
        "booking": ("预约店内体验", "留一段时间给咖啡，也给自己"),
        "order": "banner search quick_nav notice coupon_bar product_list member_banner booking_entry reviews store_card",
    },
    "home_blue": {
        "name": "理想居所 · 商务蓝", "colors": ("#205eae", "#f1f6fc", "#dcecff", "#16335f"),
        "heroes": [("门窗选购", "把窗外的风景带回家", "从采光、隔音和通风需求开始选窗"),
                   ("焕新指南", "带上户型图，来聊聊新家", "看实物、比材质，再决定适合自己的方案")],
        "search": "搜索量尺、门窗体验或养护", "icon": "🏡", "products": ("量尺与焕新服务", "list"),
        "notice": "预约前请确认服务区域，备好户型图可节省现场沟通时间。",
        "booking": ("预约量尺咨询", "选定时段，和顾问聊聊尺寸与安装条件"),
        "order": "banner quick_nav booking_entry store_card notice search product_list coupon_bar reviews",
    },
    "beauty_green": {
        "name": "林间养护 · 清新绿", "colors": ("#18725f", "#f3faf6", "#dcf2e5", "#294944"),
        "heroes": [("放松时刻", "给自己一段安静的时间", "从肩颈放松到日常护理，按喜好挑选"),
                   ("到店体验", "从一杯温茶开始", "预约合适的时段，慢慢享受这次护理")],
        "search": "搜索护理、放松或到店体验", "icon": "🌿", "products": ("本季养护项目", "double"),
        "notice": "预约前可致电了解服务流程与适用人群，请提前告知过敏情况。",
        "booking": ("预约专属时段", "查看可选日期与时段，安排一次轻松到店"),
        "order": "banner notice quick_nav booking_entry coupon_bar product_list reviews member_banner store_card",
    },
}


def preset(code):
    style = STYLES[code]
    primary, bg, tint, dark = style["colors"]
    slides = [
        {"tag": tag, "title": title, "subtitle": subtitle, "link": "products",
         "bg": f"linear-gradient({angle}deg, {dark}, {primary})"}
        for (tag, title, subtitle), angle in zip(style["heroes"], (135, 30))
    ]
    slides[0]["image_url"] = f"/showcase/banners/{code}.jpg"
    links = [(style["icon"], "精选团购", "products", tint), ("📆", "预约到店", "booking", "#e2f2ed"),
             ("🎁", "会员礼遇", "member", "#fff0ce"), ("🎟", "我的券", "orders", "#fce8ec")]
    props = {
        "banner": {"items": slides, "interval": 3500},
        "search": {"placeholder": style["search"]},
        "notice": {"text": style["notice"], "bg_color": tint, "text_color": dark},
        "quick_nav": {"items": [{"icon": i, "label": label, "target": target, "color": color}
                                for i, label, target, color in links]},
        "coupon_bar": {"title": "先领券，再选购"},
        "product_list": {"title": style["products"][0], "layout": style["products"][1]},
        "store_card": {"title": "门店与路线", "show_phone": True, "show_navigation": True},
        "booking_entry": {"title": style["booking"][0], "subtitle": style["booking"][1]},
        "member_banner": {"title": "会员礼遇", "subtitle": "查看会员等级、储值方案与积分兑换好礼"},
        "reviews": {"title": "精选评价", "items": []},
    }
    return {
        "code": code, "name": style["name"],
        "theme": {"preset": code, "primary_color": primary, "bg_color": bg, "accent_color": tint},
        "components": [{"id": f"{code}_{kind}", "type": kind, "visible": True, "props": props[kind]}
                       for kind in style["order"].split()],
        "tab_bar": TAB_BAR,
    }


def default_preset(merchant):
    username = merchant.user.username
    demo = demo_mode() and username in {"coffee_direct", "window_oem"}
    code = "food_red"
    if "咖啡" in merchant.name:
        code = "coffee_gold"
    elif any(word in merchant.name for word in ("门窗", "家装", "家居")):
        code = "home_blue"
    elif any(word in merchant.name for word in ("美容", "丽人", "美发", "养生")):
        code = "beauty_green"
    result = preset(code)
    if demo:
        examples = (("手冲果香清晰，两个人分享刚好。", "窗边拍照光线好，预约很方便。")
                    if username == "coffee_direct" else ("现场对比了两种玻璃，讲解很细。", "量尺时间安排得很准。"))
        reviews = next(c for c in result["components"] if c["type"] == "reviews")
        reviews["props"]["title"] = "精选评价（示例）"
        reviews["props"]["items"] = [{"user": name, "content": text, "rating": 5}
                                     for name, text in zip(("小周（示例）", "小林（示例）"), examples)]
    return result
