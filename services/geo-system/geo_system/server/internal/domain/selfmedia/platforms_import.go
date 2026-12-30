package selfmedia

// 空导入触发各平台 publisher 子包的 init() → platform.Register(code, ctor)。
// 不导入则注册表为空,platform.Build 找不到任何平台。
//
// 这是「自媒体发文上线接线」的关键一环:8 个 Go publisher 历史上已写好且 init() 自注册,
// 但此前 app 从未 import 它们 → 注册从未执行、功能休眠。本文件把它们接上。
// (博客园已彻底删除;Python-only 平台不在此注册,走 geo-pybrowser。)
import (
	_ "github.com/yuanxujie/geo-system/internal/domain/platform/baijiahao"
	_ "github.com/yuanxujie/geo-system/internal/domain/platform/bilibili"
	_ "github.com/yuanxujie/geo-system/internal/domain/platform/csdn"
	_ "github.com/yuanxujie/geo-system/internal/domain/platform/jianshu"
	_ "github.com/yuanxujie/geo-system/internal/domain/platform/netease"
	_ "github.com/yuanxujie/geo-system/internal/domain/platform/sohu"
	_ "github.com/yuanxujie/geo-system/internal/domain/platform/toutiao"
	_ "github.com/yuanxujie/geo-system/internal/domain/platform/zhihu"
)
