"""Describe the authentication, headers and envelope implemented by the HTTP middleware."""
from copy import deepcopy

from .core import ERRORS


def install_schema(service, public, required, customer_prefix):
    generate = service.openapi

    def schema():
        if service.openapi_schema:
            return service.openapi_schema
        result = generate()
        components = result.setdefault("components", {})
        components.setdefault("securitySchemes", {}).update({
            "BearerAuth": {"type": "http", "scheme": "bearer", "bearerFormat": "JWT"},
            "DeviceBearer": {"type": "http", "scheme": "bearer", "description": "配对返回的 device_token"},
            "WebhookToken": {"type": "apiKey", "in": "header", "name": "X-Webhook-Token"},
        })
        components.setdefault("schemas", {})["Envelope"] = {
            "type": "object", "required": ["code", "message", "request_id", "data"],
            "properties": {"code": {"type": "integer", "enum": [0, *ERRORS]},
                           "message": {"type": "string"}, "request_id": {"type": "string"}, "data": {}},
        }
        envelope = {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Envelope"}}}}
        for path, methods in result["paths"].items():
            if not path.startswith("/api/v1/"):
                continue
            for method, spec in methods.items():
                if path.endswith("/device/live/pair"):
                    spec["security"] = [{}, {"BearerAuth": []}]
                elif "/device/live/" in path:
                    spec["security"] = [{"DeviceBearer": []}]
                elif path.endswith("/webhook/event"):
                    spec["security"] = [{"BearerAuth": []}, {"WebhookToken": []}]
                elif path not in public and not path.startswith(customer_prefix):
                    spec["security"] = [{"BearerAuth": []}]
                params = spec.setdefault("parameters", [])
                if not any(p.get("name", "").lower() == "x-brand-host" for p in params):
                    params.append({"name": "X-Brand-Host", "in": "header", "required": False,
                                   "schema": {"type": "string", "default": "localhost"}})
                if method in {"put", "post", "patch", "delete"} and path not in public and "/device/" not in path:
                    key_required = method == "post" and path.endswith(required)
                    params.append({"name": "X-Idempotency-Key", "in": "header", "required": key_required,
                                   "schema": {"type": "string", "maxLength": 200},
                                   "description": "文字配音时必填，直接上传时可选" if path.endswith("/audio-clips")
                                   else "同一操作重试请使用相同的键和请求内容"})
                if method == "post" and path.endswith(("/live/voices/clone", "/live/audio-clips")):
                    fields = {"name": {"type": "string"}, "asset_id": {"type": "integer"}}
                    if path.endswith("/audio-clips"):
                        fields.update({k: {"type": "string"} for k in ("text", "clip_type", "voice_spec")})
                    upload = {k: v for k, v in fields.items() if k != "asset_id"}
                    upload["file"] = {"type": "string", "format": "binary"}
                    spec["requestBody"] = {"required": True, "content": {
                        "multipart/form-data": {"schema": {"type": "object", "properties": upload, "required": ["file"]}},
                        "application/json": {"schema": {"type": "object", "properties": fields}},
                    }}
                valid = {"description": "成功", **deepcopy(envelope)}
                if path.endswith(("/ledgers/export", "/group-buy/pois/export-csv")):
                    valid = {"description": "导出明细", "content": {"text/csv": {"schema": {"type": "string"}}}}
                elif path.endswith("/shop-design/config-js"):
                    valid = {"description": "下载 config.js", "content": {"text/javascript": {"schema": {"type": "string"}}}}
                elif path.endswith("/miniapp-package.zip") or ("/phone-packs/" in path and path.endswith("/export")):
                    types = ["application/zip"]
                    if "/phone-packs/" in path:
                        types += ["text/plain", "text/csv"]
                    valid = {"description": "下载文件", "content": {
                        mime: {"schema": {"type": "string", "format": "binary"}} for mime in types}}
                spec["responses"] = {"200": valid, "default": {"description": "业务错误", **deepcopy(envelope)}}
        return result

    service.openapi = schema
