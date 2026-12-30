"""Every operation in section 1 of api-contract-v2.md, including collection PUT and DELETE."""
from app.main import app


def test_v2_local_commerce_operations_and_security():
    routes = app.openapi()["paths"]
    contract = {
        "merchant/group-buy": {
            "get": ("overview dashboard orders verify/voucher-records bookings verify/booking-records "
                    "members/balance-logs members/points-logs campaigns/records distribution/relations "
                    "distribution/commissions"),
            "post": ("orders/{order_no}/refund verify/voucher bookings/{booking_no}/reschedule "
                     "verify/booking members/{id}/recharge"),
            "get post put delete": "stores verifiers products booking-forms campaigns",
            "get post delete": "categories",
            "get post put": "member-levels",
            "get post": "members recharge-packages distribution/withdrawals copywritings videos/compose pois publish-tasks",
            "get put": "distribution/config miniapp-config",
        },
        "merchant/store-qr": {
            "get": "overview orders participants",
            "get post put": "shops",
            "get post put delete": "coupons",
            "get post": "wechat-shops redpackets popups",
            "post": "verify-discount",
            "get put": "channel-config",
        },
        "merchant/nfc": {
            "get": "overview share-records prize-claims",
            "get post put": "stores share-items tools",
            "get post delete": "tags copywritings",
            "get post": "topics prizes lotteries",
            "post": "prize-claims/{id}/verify",
        },
        "customer": {
            "get": "group-buy/store/{merchant_id} group-buy/orders/{order_no} store-qr/{qr_code} nfc/{tag_code}",
            "post": ("group-buy/orders group-buy/orders/{order_no}/refund-apply group-buy/bookings "
                     "group-buy/points/redeem store-qr/{qr_code}/claim nfc/{tag_code}/share nfc/{tag_code}/draw"),
        },
    }
    for prefix, operations in contract.items():
        for verbs, paths in operations.items():
            for path in paths.split():
                for verb in verbs.split():
                    operation = routes[f"/api/v1/{prefix}/{path}"][verb]
                    assert bool(operation.get("security")) == prefix.startswith("merchant/")
                    if verb != "get":
                        assert any(h["name"] == "X-Idempotency-Key" for h in operation["parameters"])
