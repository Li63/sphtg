import json
from functools import lru_cache

import boto3
import redis
from botocore.client import Config

from .config import get_settings


@lru_cache
def redis_client():
    return redis.Redis.from_url(get_settings().redis_url, decode_responses=True, socket_connect_timeout=1)


def redis_publish(channel: str, payload: dict) -> None:
    try:
        redis_client().publish(channel, json.dumps(payload, ensure_ascii=False))
    except Exception:
        pass


@lru_cache
def s3_client():
    cfg = get_settings()
    return boto3.client("s3", endpoint_url=cfg.minio_endpoint, aws_access_key_id=cfg.minio_access_key,
        aws_secret_access_key=cfg.minio_secret_key, use_ssl=cfg.minio_secure, config=Config(signature_version="s3v4"))


def ensure_bucket() -> bool:
    try:
        client, bucket = s3_client(), get_settings().minio_bucket
        names = {x["Name"] for x in client.list_buckets().get("Buckets", [])}
        if bucket not in names:
            client.create_bucket(Bucket=bucket)
        return True
    except Exception:
        return False


def presigned(method: str, object_key: str, expires: int = 600) -> str:
    operation = "put_object" if method.upper() == "PUT" else "get_object"
    try:
        return s3_client().generate_presigned_url(operation, Params={"Bucket": get_settings().minio_bucket, "Key": object_key}, ExpiresIn=expires)
    except Exception:
        return ""
