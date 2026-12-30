package handlers

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

// NodeDistHandler 中心给节点分发预置静态产物(pybrowser 浏览器子进程包)。
// 受 /api/v1/node/* 的 NodeLicense 中间件保护:无有效 license(X-Node-License)不可下载。
// 与 release.go 现编现打的 geo-node-*.zip 不同:这是运维预置的固定产物,按文件名直取,不入 Release 表。
type NodeDistHandler struct {
	DistDir string // = <exeDir>/dist 的绝对路径(pybrowser.DefaultDistDir;与 deploy 落点 + 中心 supervisor 同源)
}

// distAllowed 白名单:只放行已知的分发资产名,杜绝任意路径读取(纵深防御,叠加防穿越校验)。
var distAllowed = map[string]bool{
	"pybrowser/geo-pybrowser-linux-amd64.tar.gz":        true,
	"pybrowser/geo-pybrowser-linux-amd64.tar.gz.sha256": true,
}

// PyBrowser GET /api/v1/node/dist/pybrowser/:asset  (license 鉴权)
// asset ∈ {geo-pybrowser-linux-amd64.tar.gz, geo-pybrowser-linux-amd64.tar.gz.sha256}
func (h *NodeDistHandler) PyBrowser(c *gin.Context) {
	asset := strings.TrimSpace(c.Param("asset"))
	rel := "pybrowser/" + asset
	// 防路径穿越:asset 不得含分隔符/.. ;且必须在白名单内。
	if asset == "" || strings.ContainsAny(asset, `/\`) || strings.Contains(asset, "..") || !distAllowed[rel] {
		c.JSON(http.StatusNotFound, gin.H{"error": "分发产物不存在"})
		return
	}
	full := filepath.Join(h.DistDir, filepath.FromSlash(rel))
	if st, err := os.Stat(full); err != nil || st.IsDir() {
		c.JSON(http.StatusNotFound, gin.H{"error": "分发产物未就绪,请联系平台"})
		return
	}
	// .sha256 用 inline 让节点直接读取文本;tar.gz 用 attachment 流式下发。
	if strings.HasSuffix(asset, ".sha256") {
		c.Header("Content-Type", "text/plain; charset=utf-8")
		c.File(full)
		return
	}
	c.FileAttachment(full, asset)
}
