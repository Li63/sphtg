"""Pydantic Rule 模型 —— 逐字段镜像 Go rule.Rule(metric_rules 表)。

Go 侧字段是 json.RawMessage,从 DB 读出后由 prober unmarshal;Python 不读 DB,
规则 DSL 经请求(AskRequest.rule)整块传入,这里直接解析成强类型嵌套模型。

字段名与 Go 的 json tag 完全一致(snake_case),admin 端配置零改即可复用 ——
所有内嵌 JS 字符串(generating_js / extra_js / prepare_steps[].script / share_config
等)原样落到对应 str 字段,移植引擎用 page.evaluate 直接执行。
"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, model_validator


class _Base(BaseModel):
    # extra=ignore:容忍 Go 端多带字段(如 created_at/updated_at);None→默认由下方 validator 兜底。
    model_config = ConfigDict(extra="ignore", populate_by_name=True)

    @model_validator(mode="before")
    @classmethod
    def _drop_nulls(cls, data):
        # 把值为 None 的键剔掉,让 pydantic 用 default/default_factory(对齐 Go Unmarshal 空→零值)。
        if isinstance(data, dict):
            return {k: v for k, v in data.items() if v is not None}
        return data


class CaptchaStrategy(_Base):
    # 仅对真实页面校准过的形态配置；空选择器不触发猜测式点击。
    kind: str = ""  # slider / rotate / click / char
    frame_url_contains: str = ""
    image_selector: str = ""
    handle_selector: str = ""
    track_selector: str = ""
    sub_image_selector: str = ""
    prompt_selector: str = ""
    answer_selector: str = ""
    submit_selector: str = ""
    type_code: int = 0


class CaptchaConfig(_Base):
    selectors: list[str] = Field(default_factory=list)
    keywords: list[str] = Field(default_factory=list)
    strategies: list[CaptchaStrategy] = Field(default_factory=list)


class PrepareStep(_Base):
    action: str = ""
    texts: list[str] = Field(default_factory=list)
    selector: str = ""
    value: int = 0
    script: str = ""
    ensure_active: bool = False


class DoneDetection(_Base):
    mode: str = ""  # content_stable / extra_js / both / ""
    # 空值沿用 JS dispatch -> CDP click -> Enter；cdp_click 用可信 CDP click
    # 优先发送；cdp_enter 在任何 click 前只发一次可信 Enter。未知值按空值兼容处理。
    send_strategy: str = ""
    stable_for_ms: int = 0
    interval_ms: int = 0
    min_length: int = 0
    extra_js: str = ""
    # nil(未给) = 默认推导(Mode!="content_stable" 即视为发送后清空输入框);显式 = 覆盖。
    input_clears_on_send: bool | None = None
    generating_js: str = ""
    hard_stable_for_ms: int = 0
    stable_selectors: list[str] = Field(default_factory=list)
    # true 时 DOM 正文只有在 wait_content_stable 确认完成后才可投影；超时抓到的
    # 局部段落必须失败。网络层完整答案不受此开关影响。
    require_stable_response: bool = False


class AnswerAPIConfig(_Base):
    """网络层答案抽取 DSL —— 镜像 Go rule.AnswerAPIConfig。
    个别平台(纳米AI)答案不进 light DOM 但走流式 API;配了它,prober 抓该 API 响应体解析出答案。"""

    url_pattern: str = ""   # 匹配答案流 API 的 URL 子串,如 "nami_ai/chat"
    format: str = ""        # sse / jsonl / json
    text_path: str = ""     # 答案文本字段点路径,如 "message.content"
    type_path: str = ""     # 可选:消息类型字段路径
    type_value: str = ""    # 可选:只取该类型增量
    prefer_longest: bool = False  # 取最长单条(末尾全文)而非拼接增量
    # render_via_reload:答案流完成后,重载当前会话 URL 让 DOM 渲染答案(供截图/分享/DOM抽取)。
    # 纳米AI 命门:发送时的客户端导航在无头下不触发 React 挂载(页面空白),但**直接重载会话 URL 就渲染**。
    render_via_reload: bool = False

    def enabled(self) -> bool:
        return bool(self.url_pattern and self.text_path)


class CitationAPIConfig(_Base):
    """网络层信源抽取 DSL —— 镜像 Go rule.CitationAPIConfig。
    个别平台(元宝)联网搜索信源 URL 不在 DOM 只走对话流 API;配了它,prober 抓该 API 响应体按 docs 解析信源。"""

    url_pattern: str = ""   # 匹配对话流 API 的 URL 子串,如 "/api/chat/"
    format: str = ""        # sse / jsonl / json
    type_path: str = ""     # 可选:消息类型字段路径
    type_value: str = ""    # 可选:只取该类型对象(如 searchGuid)
    docs_path: str = ""     # 信源数组字段路径,如 "docs"
    url_field: str = ""     # 每条信源的 URL 字段,如 "url"
    title_field: str = ""   # 每条信源的标题字段,如 "title"

    def enabled(self) -> bool:
        return bool(self.url_pattern and self.docs_path and self.url_field)


class AccountNameAPIConfig(_Base):
    """网络层账号名抽取 DSL —— 镜像 Go rule.AccountNameAPIConfig。
    平台 profile API 带鉴权(裸 fetch 401/404),故被动捕获页面自身请求的响应,按 name_path 取昵称。"""

    url_pattern: str = ""   # 匹配 profile API 的 URL 子串,如 "/alice/profile/self"
    name_path: str = ""     # 昵称字段点路径,如 "data.profile_brief.nickname"

    def enabled(self) -> bool:
        return bool(self.url_pattern and self.name_path)


class ScreenshotConfig(_Base):
    mode: str = ""  # fullpage / element / tall_element / long_expand
    expand_css: str = ""
    scroll_repeats: int = 0
    selector: str = ""
    emulate_print: bool = False
    crop_selector: str = ""


class ShareConfig(_Base):
    enabled: bool = False
    steps: list[PrepareStep] = Field(default_factory=list)
    link_selector: str = ""
    from_clipboard: bool = False
    link_regex: str = ""
    wait_ms: int = 0


class LoginCheckRule(_Base):
    kind: str = ""
    texts: list[str] = Field(default_factory=list)
    selectors: list[str] = Field(default_factory=list)
    url_prefix: str = ""
    match: str = ""  # equal(默认) / contains
    min_width: int = 0
    min_height: int = 0


class LoginCheckConfig(_Base):
    all_of: list[LoginCheckRule] = Field(default_factory=list)
    any_of: list[LoginCheckRule] = Field(default_factory=list)
    js: str = ""

    def is_empty(self) -> bool:
        return not self.all_of and not self.any_of and not self.js


class HealthCheck(_Base):
    url: str = ""
    success_selector: str = ""
    expired_selector: str = ""
    banned_selector: str = ""
    all_of: list[LoginCheckRule] = Field(default_factory=list)
    any_of: list[LoginCheckRule] = Field(default_factory=list)


class QRCaptureConfig(_Base):
    text_anchors: list[list[str]] = Field(default_factory=list)
    size_min: int = 0
    size_max: int = 0
    strategies: list[str] = Field(default_factory=list)
    svg_min_circles: int = 0
    ancestor_lookup: int = 0


class Rule(_Base):
    """metric_rules 一条规则。Ask 引擎只读其中一部分字段;登录/健康相关字段一并镜像备用。"""

    platform_code: str = ""
    platform_name: str = ""
    enabled: int = 1
    home_url: str = ""
    login_url: str = ""

    input_selectors: list[str] = Field(default_factory=list)
    send_selectors: list[str] = Field(default_factory=list)
    response_selectors: list[str] = Field(default_factory=list)
    logged_in_selectors: list[str] = Field(default_factory=list)
    logged_in_check_js: str = ""

    # qr / login 相关(Ask 不用,保留以便后续移植 Login/Health)
    login_prepare_steps: list[PrepareStep] = Field(default_factory=list)
    qrcode_selectors: list[str] = Field(default_factory=list)
    qr_capture: QRCaptureConfig = Field(default_factory=QRCaptureConfig)
    login_check: LoginCheckConfig = Field(default_factory=LoginCheckConfig)

    captcha_config: CaptchaConfig = Field(default_factory=CaptchaConfig)
    prepare_steps: list[PrepareStep] = Field(default_factory=list)
    done_detection: DoneDetection = Field(default_factory=DoneDetection)
    screenshot_config: ScreenshotConfig = Field(default_factory=ScreenshotConfig)
    share_config: ShareConfig = Field(default_factory=ShareConfig)
    citation_selectors: list[str] = Field(default_factory=list)
    answer_api: AnswerAPIConfig = Field(default_factory=AnswerAPIConfig)
    citation_api: CitationAPIConfig = Field(default_factory=CitationAPIConfig)
    # account_name_js:可选,返回账号显示名的 JS(登录后抓平台用户名存为账号备注);空=走通用启发式。
    account_name_js: str = ""
    # account_name_api:可选,从被动捕获的 profile API 响应取昵称(doubao/deepseek/nano_ai 等需鉴权头的平台)。
    account_name_api: AccountNameAPIConfig = Field(default_factory=AccountNameAPIConfig)
    health_check: HealthCheck = Field(default_factory=HealthCheck)
    ask_timeout_sec: int = 240


def parse_rule(raw: dict | Rule | None) -> Rule:
    """把请求里的规则 dict 解析成 Rule;None/空 → 空规则(由调用方校验 home_url 等必填)。"""
    if raw is None:
        return Rule()
    if isinstance(raw, Rule):
        return raw
    return Rule.model_validate(raw)
