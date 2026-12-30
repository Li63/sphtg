// Package version 持有编译时通过 -ldflags 注入的版本信息。
//
// 注入方式（见 deploy.ps1）：
//
//	go build -ldflags "-X github.com/yuanxujie/geo-system/internal/pkg/version.Version=2.0.0 \
//	                    -X github.com/yuanxujie/geo-system/internal/pkg/version.BuildTag=v2.0.0 \
//	                    -X github.com/yuanxujie/geo-system/internal/pkg/version.Commit=abc1234 \
//	                    -X github.com/yuanxujie/geo-system/internal/pkg/version.BuildTime=2026-05-20T10:00:00Z"
package version

// 默认值为 dev，编译时被 ldflags 覆盖。
var (
	Version   = "0.0.0-dev"
	BuildTag  = "dev"
	Commit    = "unknown"
	BuildTime = "unknown"
)

// Info 版本信息聚合返回值。
type Info struct {
	Version   string `json:"version"`
	BuildTag  string `json:"build_tag"`
	Commit    string `json:"commit"`
	BuildTime string `json:"build_time"`
}

// Current 返回当前版本信息（拷贝值，调用方无法误改全局变量）。
func Current() Info {
	return Info{
		Version:   Version,
		BuildTag:  BuildTag,
		Commit:    Commit,
		BuildTime: BuildTime,
	}
}
