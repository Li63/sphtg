from functools import lru_cache

from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_prefix="CONSOLE_", env_file=".env", extra="ignore")
    database_url: str = "postgresql+psycopg://account_console:account_console@postgres:5432/account_console"
    jwt_secret: str = "change-this-in-production"
    jwt_ttl_minutes: int = 480
    cookie_secure: bool = True
    master_key: str = "change-this-master-key"
    bootstrap_email: str = "admin@example.com"
    bootstrap_password: str = "Admin123!"
    redis_url: str = "redis://redis:6379/0"
    minio_endpoint: str = "http://minio:9000"
    minio_access_key: str = "minioadmin"
    minio_secret_key: str = "minioadmin"
    minio_bucket: str = "account-console-private"
    minio_secure: bool = False
    selfmedia_tool_url: str = "http://selfmedia-tool:8080"
    metric_tool_url: str = "http://metric-tool:8080"
    selfmedia_jwt_secret: str = "change-me-service-jwt-secret"
    selfmedia_jwt_audience: str = "selfmedia-service"
    metric_jwt_secret: str = "dev-service-jwt-secret-change-me"
    metric_jwt_audience: str = "metric-runner"
    selfmedia_callback_secret: str = "change-me-signing-secret"
    metric_callback_secret: str = "dev-callback-secret-change-me"
    internal_base_url: str = "http://api:8080"
    repair_model_url: str = ""
    repair_model_token: str = ""
    demo_mode: bool = True
    start_worker: bool = True
    initialize_object_storage: bool = True


@lru_cache
def get_settings() -> Settings:
    return Settings()
