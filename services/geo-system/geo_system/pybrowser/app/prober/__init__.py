"""测评询问引擎(移植自 Go metric/prober)。

架构对齐 Go:规则驱动 + 通用引擎。
  - common.py      平台共用工具(stealth/流式等待/文本清洗/截图基操)
  - rule_prober.py 唯一实现:按 metric_rules JSON DSL(含内嵌 JS)跑通用询问引擎

阶段4 实现。新增平台不写代码:admin 端 metric_rules 加一条规则即可(行为与 Go 一致)。
"""

from __future__ import annotations

from importlib import import_module

from .rule import Rule, parse_rule

__all__ = ["Rule", "parse_rule", "RuleProber", "detect_logged_in_by_rule"]


def __getattr__(name: str):
    """Keep read-only login detection independent of the asking engine."""
    if name == "detect_logged_in_by_rule":
        module = import_module(".login_detector", __name__)
        return getattr(module, name)
    if name == "RuleProber":
        module = import_module(".rule_prober", __name__)
        return getattr(module, name)
    raise AttributeError(name)
