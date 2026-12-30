// handlers/metric_debug.go 测评失败现场调试包(super_admin 代入下载)。
//
// pyEngine 在 /v1/metric/ask 失败时把 Python 回传的现场包(base64 zip)落到
// <storage根>/metric_debug/<taskID>/<queryID>-debug.zip(见 domain/metric/prober/engine_py.go)。
//
// 安全铁律(对齐 selfmedia_debug.go):
//   - 新版包只含脱敏结构元数据；可能含 cookie/localStorage 的旧版包拒绝下载。
//   - 仅【超管代入企业】(claims.Impersonator != 0)可下载;普通租户即便看到失败记录也无此权限。
//   - 内部服务器路径绝不下发;前端只拿 Query.DebugBundleAvailable 布尔位决定是否显示「下载调试包」。
//   - 路径防越界:解析出的绝对路径必须落在 <root>/metric_debug 之内且为普通文件。
package handlers

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
)

// canDownloadDebug 仅超管代入(impersonating)且调试包根已配置时放行。
func (h *MetricHandler) canDownloadDebug(c *gin.Context) bool {
	if h.DebugBundleRoot == "" {
		return false
	}
	return middleware.MustClaims(c).Impersonator != 0
}

// availableDebugBundles 列出某任务下已落盘的失败现场调试包,返回有包的 queryID 集合。
// 一次 ReadDir 取代逐 query stat;目录不存在/读失败返回空集(视为无包)。
func (h *MetricHandler) availableDebugBundles(taskID int64) map[int64]bool {
	out := map[int64]bool{}
	if h.DebugBundleRoot == "" {
		return out
	}
	dir := filepath.Join(h.DebugBundleRoot, "metric_debug", strconv.FormatInt(taskID, 10))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "-debug.zip") {
			continue
		}
		idStr := strings.TrimSuffix(e.Name(), "-debug.zip")
		path := filepath.Join(dir, e.Name())
		if id, perr := strconv.ParseInt(idStr, 10, 64); perr == nil && isSanitizedMetricDebugZip(path) {
			out[id] = true
		}
	}
	return out
}

// safeDebugBundlePath 拼绝对路径并做防越界校验:必须落在 <root>/metric_debug 之内且为普通文件。
// taskID/queryID 是已解析的正整数(无穿越字符),前缀校验为纵深防御。
func (h *MetricHandler) safeDebugBundlePath(taskID, queryID int64) (string, error) {
	if h.DebugBundleRoot == "" {
		return "", errors.New("storage 未配置,调试包不可用")
	}
	root, err := filepath.Abs(h.DebugBundleRoot)
	if err != nil {
		return "", errors.New("storage 根非法")
	}
	base := filepath.Join(root, "metric_debug")
	abs := filepath.Clean(filepath.Join(base, strconv.FormatInt(taskID, 10), fmt.Sprintf("%d-debug.zip", queryID)))
	if abs != base && !strings.HasPrefix(abs, base+string(os.PathSeparator)) {
		return "", errors.New("非法调试包路径")
	}
	fi, err := os.Lstat(abs)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode()&os.ModeSymlink != 0 || !resolvedPathWithin(root, base, abs) {
		return "", errors.New("调试包不存在或已被清理")
	}
	return abs, nil
}

// DownloadDebugBundle GET /api/v1/portal/metric/tasks/:id/queries/:queryID/debug-bundle
// 把某条失败 query 的已脱敏现场调试包 zip 下载(仅超管代入)。
func (h *MetricHandler) DownloadDebugBundle(c *gin.Context) {
	cl := middleware.MustClaims(c)
	taskID, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	queryID, ok := parsePositiveID(c, "queryID")
	if !ok {
		return
	}
	// 鉴权:仅超管代入企业可取；旧版敏感包会在下方版本门禁拒绝。
	if !h.canDownloadDebug(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权下载调试包"})
		return
	}
	// 归属校验:任务必须属于该租户(GetTaskLite 内部按 tenant 过滤)。
	if _, err := h.Svc.GetTaskLite(c.Request.Context(), cl.TenantID, taskID); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
		return
	}
	// 文件是否存在不是授权依据。先校验 query 属于该租户和该任务，再拒绝任何
	// guidance-locked / guided-result / 历史引导查询，防止猜 ID 直接下载两轮现场包。
	allowed, err := h.Svc.CanExposeQueryDebugBundle(c.Request.Context(), cl.TenantID, taskID, queryID)
	if err != nil || !allowed {
		c.JSON(http.StatusNotFound, gin.H{"error": "调试包不存在或已被清理"})
		return
	}
	abs, err := h.safeDebugBundlePath(taskID, queryID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "调试包不存在或已被清理"})
		return
	}
	if !isSanitizedMetricDebugZip(abs) {
		c.JSON(http.StatusGone, gin.H{"error": "旧版调试包可能包含敏感现场数据，已禁止下载；请由运维安全归档并轮换相关凭据"})
		return
	}
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"metric-debug-%d.zip\"", queryID))
	c.Header("Cache-Control", "no-store")
	c.File(abs)
}

func isSanitizedMetricDebugZip(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return false
	}
	defer zr.Close()
	allowed := map[string]uint64{
		"meta.json":   64 << 10,
		"error.txt":   16 << 10,
		"network.log": 512 << 10,
		"console.log": 128 << 10,
		"frames.txt":  64 << 10,
	}
	seen := make(map[string]bool, len(zr.File))
	contents := make(map[string][]byte, len(zr.File))
	for _, file := range zr.File {
		limit, ok := allowed[file.Name]
		if !ok || seen[file.Name] || !file.FileInfo().Mode().IsRegular() ||
			file.FileInfo().Mode()&os.ModeSymlink != 0 ||
			file.UncompressedSize64 > limit {
			return false
		}
		seen[file.Name] = true
		r, err := file.Open()
		if err != nil {
			return false
		}
		data, readErr := io.ReadAll(io.LimitReader(r, int64(limit)+1))
		_ = r.Close()
		if readErr != nil || uint64(len(data)) > limit || !utf8.Valid(data) {
			return false
		}
		contents[file.Name] = data
	}
	if !seen["meta.json"] || !seen["error.txt"] || !validMetricMeta(contents["meta.json"]) ||
		!validMetricError(contents["error.txt"]) {
		return false
	}
	return (!seen["network.log"] || validMetricNetworkLog(contents["network.log"])) &&
		(!seen["console.log"] || validMetricConsoleLog(contents["console.log"])) &&
		(!seen["frames.txt"] || validOriginLines(contents["frames.txt"], false))
}

var (
	debugTokenRE     = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	debugMethodRE    = regexp.MustCompile(`^[A-Za-z]{1,16}$`)
	debugResourceRE  = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,32}$`)
	metricResponseRE = regexp.MustCompile(`^[0-9]{3} [A-Za-z]{1,16} [A-Za-z0-9_.:-]{1,32}$`)
	metricFailedRE   = regexp.MustCompile(`^FAILED [A-Za-z]{1,16}$`)
	metricConsoleRE  = regexp.MustCompile(`^\[(?:[A-Za-z0-9_.:-]{1,32}|pageerror:[A-Za-z0-9_.:-]{1,128})\]$`)
)

type metricDebugMeta struct {
	Schema              string   `json:"schema"`
	Platform            string   `json:"platform"`
	ErrorCode           string   `json:"error_code"`
	Origin              *string  `json:"origin,omitempty"`
	CaptchaMatchedCount *int     `json:"captcha_matched_count,omitempty"`
	CaptchaFrameCount   *int     `json:"captcha_frame_count,omitempty"`
	VisionImageCount    *int     `json:"vision_image_count,omitempty"`
	VisionMetadataKeys  []string `json:"vision_metadata_keys,omitempty"`
	CapturedAt          string   `json:"captured_at"`
}

func validMetricMeta(data []byte) bool {
	var meta metricDebugMeta
	if !decodeStrictDebugJSON(data, &meta) || meta.Schema != "geo-pybrowser/metric-debug-bundle@2" ||
		!debugTokenRE.MatchString(meta.Platform) || !debugTokenRE.MatchString(meta.ErrorCode) || !validRFC3339(meta.CapturedAt) {
		return false
	}
	if meta.Origin != nil && *meta.Origin != "" && !validDebugOrigin(*meta.Origin) {
		return false
	}
	for _, n := range []*int{meta.CaptchaMatchedCount, meta.CaptchaFrameCount, meta.VisionImageCount} {
		if n != nil && (*n < 0 || *n > 100000) {
			return false
		}
	}
	if len(meta.VisionMetadataKeys) > 256 {
		return false
	}
	for _, key := range meta.VisionMetadataKeys {
		if len(key) > 64 || !debugTokenRE.MatchString(key) {
			return false
		}
	}
	return true
}

func validMetricError(data []byte) bool {
	line := strings.TrimSuffix(string(data), "\n")
	return !strings.Contains(line, "\n") && strings.HasPrefix(line, "error_code=") &&
		debugTokenRE.MatchString(strings.TrimPrefix(line, "error_code="))
}

func validMetricNetworkLog(data []byte) bool {
	return validDebugLines(data, func(line string) bool {
		return metricFailedRE.MatchString(line) || metricResponseRE.MatchString(line)
	})
}

func validMetricConsoleLog(data []byte) bool {
	return validDebugLines(data, metricConsoleRE.MatchString)
}

func validOriginLines(data []byte, allowEmpty bool) bool {
	return validDebugLines(data, func(line string) bool { return (allowEmpty && line == "") || validDebugOrigin(line) })
}

func validDebugLines(data []byte, valid func(string) bool) bool {
	if len(data) == 0 || !utf8.Valid(data) || strings.ContainsRune(string(data), '\x00') {
		return false
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if !valid(line) {
			return false
		}
	}
	return true
}

func decodeStrictDebugJSON(data []byte, dst any) bool {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil {
		return false
	}
	var trailing any
	return dec.Decode(&trailing) == io.EOF
}

func validRFC3339(value string) bool {
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

func validDebugOrigin(value string) bool {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if u.Hostname() == "" {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

func pathWithin(base, target string) bool {
	return target == base || strings.HasPrefix(target, base+string(os.PathSeparator))
}

func resolvedPathWithin(root, base, target string) bool {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	resolvedBase, err := filepath.EvalSymlinks(base)
	if err != nil || !pathWithin(resolvedRoot, resolvedBase) {
		return false
	}
	resolvedTarget, err := filepath.EvalSymlinks(target)
	return err == nil && pathWithin(resolvedBase, resolvedTarget)
}
