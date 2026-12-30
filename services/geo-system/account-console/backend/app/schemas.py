from typing import Any, Literal

from pydantic import BaseModel, Field


class LoginBody(BaseModel):
    email: str
    password: str


class OrganizationCreate(BaseModel):
    name: str = Field(min_length=2, max_length=160)
    owner_email: str
    owner_name: str = "企业管理员"
    owner_password: str = Field(min_length=8)
    selfmedia_enabled: bool = True
    metric_enabled: bool = True


class MemberCreate(BaseModel):
    email: str
    name: str = ""
    password: str = Field(min_length=8)
    role: Literal["org_owner", "org_operator", "org_analyst", "org_viewer", "repair_reviewer"]
    features: list[Literal["selfmedia", "metric"]] = Field(default_factory=list)


class FeatureGrantUpdate(BaseModel):
    selfmedia: bool = False
    metric: bool = False


class MemberStatusUpdate(BaseModel):
    active: bool


class PasswordReset(BaseModel):
    password: str = Field(min_length=8, max_length=128)


class PlatformUpsert(BaseModel):
    name: str
    capability: Literal["selfmedia", "metric", "both"]
    enabled: bool = True
    rule: dict[str, Any] = Field(default_factory=dict)


class RuleRollout(BaseModel):
    percent: Literal[10, 50, 100]


class AccountImport(BaseModel):
    platform_code: str
    purpose: Literal["selfmedia", "metric", "both"] = "both"
    name: str
    login_name: str = ""
    cookie_bundle: dict[str, Any] = Field(default_factory=dict)
    proxy_url: str = ""


class LoginSessionStart(BaseModel):
    platform_code: str
    purpose: Literal["selfmedia", "metric"]
    account_name: str = ""
    account_id: str | None = None
    proxy_url: str = ""


class ArticleCreate(BaseModel):
    title: str = Field(min_length=1, max_length=300)
    content: str = ""
    summary: str = ""
    status: Literal["draft", "approved"] = "draft"


class PublishCreate(BaseModel):
    article_id: str
    account_ids: list[str] = Field(min_length=1)
    idempotency_key: str = Field(min_length=1, max_length=128)
    declare_ai_generated: bool = False


class MetricCreate(BaseModel):
    client_task_id: str = Field(min_length=1, max_length=128)
    name: str
    brand_names: list[str] = Field(min_length=1)
    questions: list[str] = Field(min_length=1)
    platforms: list[str] = Field(min_length=1)


class ToolEventBody(BaseModel):
    execution_id: str
    event_id: str = Field(min_length=1, max_length=128)
    event_type: str = Field(min_length=1, max_length=100)
    tool: Literal["selfmedia", "metric"]
    external_task_id: str | None = None
    owner_user_id: str | None = None
    platform_code: str = ""
    adapter_version: str = ""
    adapter_sha256: str = ""
    occurred_at: str = ""
    status: str
    send_state: str = "unknown"
    error: dict[str, Any] | None = None
    evidence: list[dict[str, Any]] = Field(default_factory=list)
    payload: dict[str, Any] = Field(default_factory=dict)


class CredentialGrantConsume(BaseModel):
    grant: str = ""
    execution_grant: str = ""


class RepairCandidateCreate(BaseModel):
    patch: list[dict[str, Any]]
    rationale: str = ""
    confidence: int = Field(default=0, ge=0, le=100)


class CanaryCreate(BaseModel):
    account_id: str
