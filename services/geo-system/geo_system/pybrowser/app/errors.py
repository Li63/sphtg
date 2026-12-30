"""错误码契约 —— 必须与 Go 侧 1:1。

Go 据 error_code 决定转投 / 标 banned / 退避 / 退费,所以这些码是**稳定契约**,
不可随意增删改名。Python 内部用异常类承载语义,出口序列化成下列稳定码之一。

对应现状 Go:
  prober.ErrLoginRequired / ErrCaptcha / ErrRateLimit / ErrAccountBanned /
  ErrPlatformDown / ErrUnknown  +  platform.ErrContentRejected / ErrUnsupported
"""

from __future__ import annotations

from enum import Enum
from typing import Any


class ErrorCode(str, Enum):
    LOGIN_REQUIRED = "login_required"      # cookie 失效/未登录 → Go 触发重新扫码
    CAPTCHA = "captcha"                    # 人机验证拦截(自动过码失败时)
    RATE_LIMIT = "rate_limit"             # 平台限流 → Go 退避重试
    CONTENT_REJECTED = "content_rejected"  # 内容被平台审核拒绝 → 不重试
    ACCOUNT_BANNED = "account_banned"      # 账号被封 → Go 冻结账号
    PLATFORM_DOWN = "platform_down"        # 平台/浏览器不可用 → Go 退避或回落
    UNSUPPORTED = "unsupported"           # 不支持的平台/动作
    UNKNOWN = "unknown"                    # 兜底
    FORMAT_REPAIR_EXHAUSTED = "format_repair_exhausted"  # 兼容旧错误码；实际表示正文写入未完成


class PyBrowserError(Exception):
    """所有可归一为 ErrorCode 的执行异常基类。"""

    code: ErrorCode = ErrorCode.UNKNOWN

    def __init__(self, message: str = "", *, detail: str = "") -> None:
        super().__init__(message or self.code.value)
        self.message = message or self.code.value
        self.detail = detail


class LoginRequiredError(PyBrowserError):
    code = ErrorCode.LOGIN_REQUIRED


class CaptchaError(PyBrowserError):
    code = ErrorCode.CAPTCHA


class RateLimitError(PyBrowserError):
    code = ErrorCode.RATE_LIMIT


class ContentRejectedError(PyBrowserError):
    code = ErrorCode.CONTENT_REJECTED


class AccountBannedError(PyBrowserError):
    code = ErrorCode.ACCOUNT_BANNED


class PlatformDownError(PyBrowserError):
    code = ErrorCode.PLATFORM_DOWN


class UnsupportedError(PyBrowserError):
    code = ErrorCode.UNSUPPORTED


class UnknownError(PyBrowserError):
    code = ErrorCode.UNKNOWN


class FormatRepairExhaustedError(PlatformDownError):
    """正文写入未完成；沿用旧错误码兼容已有记录。

    ``format_validation`` 只允许携带结构计数和稳定枚举，不得放入正文、
    HTML、Cookie 或原始异常文本。
    """

    code = ErrorCode.FORMAT_REPAIR_EXHAUSTED

    def __init__(
        self,
        message: str = "正文写入未完成，未点击发布",
        *,
        detail: str = "",
        format_validation: dict[str, Any] | None = None,
    ) -> None:
        super().__init__(message, detail=detail)
        self.format_validation = dict(format_validation or {})


def code_of(exc: BaseException) -> ErrorCode:
    """把任意异常归一为 ErrorCode(未知一律 UNKNOWN,绝不泄漏内部细节给上层契约)。"""
    if isinstance(exc, PyBrowserError):
        return exc.code
    return ErrorCode.UNKNOWN
