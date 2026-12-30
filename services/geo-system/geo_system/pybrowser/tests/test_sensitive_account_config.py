from app.schemas import Account


def test_sensitive_account_config_has_dedicated_schema_field():
    account = Account(
        id=9,
        platform_code="lieju",
        extra_config={"city_code": "108"},
        sensitive_config={
            "contact_phone": "13800138000",
            "business_address": "测试地址",
        },
    )

    assert "contact_phone" not in account.extra_config
    assert account.sensitive_config["contact_phone"] == "13800138000"
    assert account.sensitive_config["business_address"] == "测试地址"
