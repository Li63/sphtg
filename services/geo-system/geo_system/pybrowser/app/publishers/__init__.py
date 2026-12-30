"""自媒体平台 publisher(移植自 Go domain/platform/*)。

base.py     Publisher 抽象基类(对齐 platform.Publisher 接口)
registry.py code → publisher 注册表(对齐 platform/registry.go)
<平台>.py   各平台实现,阶段5 按 低(cnblogs/jianshu)→ 中(csdn/zhihu/baijiahao/sohu)
            → 高(toutiao/bilibili/netease)逐个移植,逐平台 flag 真站验证后放量。
"""
