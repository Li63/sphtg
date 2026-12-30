"""PyInstaller 入口脚本(也可本地 `python run.py` 直接起服务)。

`--selfcheck`:冻结包自检 —— 在【冻结环境】里真正 import + 初始化关键可选运行时,构建末尾跑一次,
不过即让构建失败。杜绝「ddddocr/onnxruntime 没被 PyInstaller 收进 _internal,打出来的包 OCR 起不来、
直到线上 B站 发文触发验证码才发现过不了」这类静默事故(见 geo_pybrowser.spec 对 ddddocr/onnxruntime 的收集)。
"""

import sys


def _selfcheck() -> int:
    """验证关键运行时在冻结环境可加载;退出码 0=全通过,非 0=有 fatal 运行时缺失。"""
    fatal_ok = True

    # B站字符验证码 OCR:ddddocr 必须能 import 且能实例化(实例化会加载内置 onnx 模型,等于连 onnxruntime 一起验)。
    try:
        import ddddocr  # noqa: PLC0415

        ddddocr.DdddOcr(show_ad=False)
        print("[selfcheck] ddddocr (B站验证码 OCR) OK")
    except Exception as exc:  # noqa: BLE001
        fatal_ok = False
        print(f"[selfcheck] FATAL ddddocr 不可用(B站验证码将过不了): {exc}")

    # onnxruntime 单独再验一次(ddddocr 之外的直接依赖;缺它 ddddocr 必挂)。
    try:
        import onnxruntime  # noqa: PLC0415

        print(f"[selfcheck] onnxruntime OK (v{getattr(onnxruntime, '__version__', '?')})")
    except Exception as exc:  # noqa: BLE001
        fatal_ok = False
        print(f"[selfcheck] FATAL onnxruntime 不可用: {exc}")

    # AI 测评引擎由 app.prober.__getattr__ 通过 importlib 延迟加载。这类导入
    # PyInstaller 静态分析无法发现，必须在真实冻结包自检，防止线上子进程启动崩溃。
    try:
        from app.prober import RuleProber, detect_logged_in_by_rule  # noqa: PLC0415

        if not all(callable(item) for item in (RuleProber, detect_logged_in_by_rule)):
            raise TypeError("prober exports are not callable")
        print("[selfcheck] app.prober.rule_prober OK")
    except Exception as exc:  # noqa: BLE001
        fatal_ok = False
        print(f"[selfcheck] FATAL app.prober.rule_prober 不可用: {exc}")

    # 非致命可选依赖(缺了只影响对应功能,不阻断构建,但应可见)。
    for mod, what in (("fitz", "知识库 PDF 导入"), ("PIL", "图片转码")):
        try:
            __import__(mod)
            print(f"[selfcheck] {mod} ({what}) OK")
        except Exception as exc:  # noqa: BLE001
            print(f"[selfcheck] WARN {mod} ({what}) 缺失: {exc}")

    print(f"[selfcheck] result: {'PASS' if fatal_ok else 'FAIL'}")
    return 0 if fatal_ok else 1


if __name__ == "__main__":
    if "--selfcheck" in sys.argv:
        raise SystemExit(_selfcheck())
    from app.main import main

    main()
