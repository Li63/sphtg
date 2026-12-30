"""账号发布参数只读发现结果。"""

from __future__ import annotations

from dataclasses import dataclass, field


@dataclass(slots=True)
class OptionDiscoveryResult:
    """动态下拉选项及其在当前父级条件下的表单语义。"""

    options: list[dict[str, str]] = field(default_factory=list)
    applicable: bool = True
    required: bool = False
