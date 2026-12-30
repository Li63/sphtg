// handlers/selfmedia_debug.go 发文失败现场调试包(super_admin 代入取用)。
//
// Python(geo-pybrowser)发文失败时把脱敏 DOM 形状、网络元数据和稳定错误分类落到
// <storage 根>/selfmedia_debug/…,相对路径写进 publish_records.extra.debug_bundle_path。
//
// 安全铁律:
//   - 新包禁止包含正文、标题、Cookie/Storage、请求响应正文、原始控制台文本和截图；历史包仍按
//     敏感诊断数据处理，绝不放对外只读的 /uploads，只经本端点下载。
//   - 仅【超管代入企业】(claims.Impersonator != 0)可下载;普通租户即便看到失败记录也无此权限。
//   - extra.debug_bundle_path、submit_state、桌面任务素材快照、最终标题和内容证据摘要是内部字段,
//     经 newRecordDTO 从对外响应里【剥离】;
//     前端只拿到 DebugBundleAvailable 布尔位决定是否显示「下载调试包」按钮。
//   - 路径防穿越:解析出的绝对路径必须落在 <root>/selfmedia_debug 之内,否则拒绝。
package handlers

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/yuanxujie/geo-system/internal/app/middleware"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/selfmedia"
)

// canDownloadDebug 当前请求是否有权取用调试包:仅超管代入企业(impersonating)放行。
// 调试包根未配置(DebugBundleRoot 空)时一律 false。
func (h *SelfMediaHandler) canDownloadDebug(c *gin.Context) bool {
	if h.DebugBundleRoot == "" {
		return false
	}
	cl := middleware.MustClaims(c)
	return cl.Impersonator != 0
}

// newRecordDTO 构造列表/详情 DTO:
//   - 从 extra 中剥掉 debug_bundle_path(内部服务器路径,绝不外露)和内部提交检查点;
//   - 仅当 canDebug 且该记录确有调试包时,置 DebugBundleAvailable=true。
func newRecordDTO(rec publish.Record, title string, canDebug bool) selfMediaRecordDTO {
	hasBundle := extractDebugBundlePath(rec.Extra) != ""
	finalSubmitProtected := selfmedia.RecordHasFinalSubmitEvidence(rec)
	manualReviewToken := selfmedia.ManualReviewToken(rec)
	rec.Extra = stripExtraKeys(
		rec.Extra,
		"debug_bundle_path",
		"submit_state",
		"desktop_attempt_id",
		"desktop_assets",
		"desktop_snapshot_digest",
		"submitted_title",
		"checkpoint_snapshot_digest",
		"pre_submit_diagnostic",
		"post_submit_diagnostic",
		"verification_revocation",
		"pre_submit_review",
		"receipt_supplement",
	)
	return selfMediaRecordDTO{Record: rec, ArticleTitle: title, FinalSubmitProtected: finalSubmitProtected,
		ManualReviewToken:    manualReviewToken,
		DebugBundleAvailable: canDebug && hasBundle}
}

// extractDebugBundlePath 从 extra JSON 取调试包相对路径(无则空串)。
func extractDebugBundlePath(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m struct {
		DebugBundlePath string `json:"debug_bundle_path"`
	}
	_ = json.Unmarshal(raw, &m)
	return strings.TrimSpace(m.DebugBundlePath)
}

// stripExtraKeys 返回去掉指定键后的 extra JSON;无该键/解析失败时原样返回。
func stripExtraKeys(raw json.RawMessage, keys ...string) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return raw
	}
	changed := false
	for _, k := range keys {
		if _, ok := m[k]; ok {
			delete(m, k)
			changed = true
		}
	}
	if !changed {
		return raw
	}
	b, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return b
}

// DownloadDebugBundle 把某条失败记录的调试包目录打成 zip 流式下载(仅超管代入)。
func (h *SelfMediaHandler) DownloadDebugBundle(c *gin.Context) {
	tid, ok := h.gate(c)
	if !ok {
		return
	}
	// 鉴权:仅超管代入企业可取；历史包可能仍含旧版敏感现场数据。
	if !h.canDownloadDebug(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权下载调试包"})
		return
	}
	id, ok := parsePositiveID(c, "id")
	if !ok {
		return
	}
	rec, err := h.Svc.GetRecord(tid, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "记录不存在"})
		return
	}
	rel := extractDebugBundlePath(rec.Extra)
	if rel == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "该记录没有调试包"})
		return
	}
	dir, err := h.safeBundleDir(rel)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := requireSanitizedDebugBundle(dir); err != nil {
		c.JSON(http.StatusGone, gin.H{"error": "旧版调试包可能包含敏感现场数据，已禁止下载；请由运维安全归档并轮换相关凭据"})
		return
	}

	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"selfmedia-debug-%d.zip\"", id))
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	// 流式打包:已开始写响应体后无法再改状态码,打包途中出错只能截断(日志兜底)。
	if err := zipDir(c.Writer, dir); err != nil {
		_ = c.Error(err) // gin 记录;响应可能已截断
	}
}

func requireSanitizedDebugBundle(dir string) error {
	dirInfo, err := os.Lstat(dir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("调试包目录类型非法")
	}
	allowed := map[string]int64{
		"manifest.json":  64 << 10,
		"dom_shape.json": 128 << 10,
		"network.json":   512 << 10,
		"console.log":    128 << 10,
		"pageerrors.log": 64 << 10,
		"error.txt":      16 << 10,
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("调试包不可读")
	}
	contents := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		limit, ok := allowed[entry.Name()]
		if !ok || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("调试包包含非白名单文件")
		}
		info, statErr := entry.Info()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() > limit {
			return fmt.Errorf("调试包文件类型或大小非法")
		}
		raw, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil || int64(len(raw)) > limit || !utf8.Valid(raw) || strings.ContainsRune(string(raw), '\x00') {
			return fmt.Errorf("调试包文件内容非法")
		}
		contents[entry.Name()] = raw
	}
	raw, ok := contents["manifest.json"]
	if !ok {
		return fmt.Errorf("调试包缺少安全清单")
	}
	manifest, valid := validSelfmediaManifest(raw, contents)
	if !valid || !validSelfmediaError(contents["error.txt"], manifest) ||
		!validSelfmediaNetwork(contents["network.json"], manifest) {
		return fmt.Errorf("调试包不是已脱敏版本")
	}
	if data, exists := contents["dom_shape.json"]; exists && !validDOMShapeJSON(data) {
		return fmt.Errorf("调试包 DOM 结构非法")
	}
	if data, exists := contents["console.log"]; exists {
		if !validSelfmediaConsole(data, manifest.Counts.Console) {
			return fmt.Errorf("调试包控制台格式非法")
		}
	} else if manifest.Counts.Console != 0 {
		return fmt.Errorf("调试包控制台计数非法")
	}
	if data, exists := contents["pageerrors.log"]; exists {
		if !validSelfmediaPageErrors(data, manifest.Counts.PageErrors) {
			return fmt.Errorf("调试包页面错误格式非法")
		}
	} else if manifest.Counts.PageErrors != 0 {
		return fmt.Errorf("调试包页面错误计数非法")
	}
	return nil
}

// safeBundleDir 把相对路径解析成绝对路径并做防穿越校验:必须落在 <root>/selfmedia_debug 之内且为目录。
func (h *SelfMediaHandler) safeBundleDir(rel string) (string, error) {
	if h.DebugBundleRoot == "" {
		return "", fmt.Errorf("storage 未配置,调试包不可用")
	}
	root, err := filepath.Abs(h.DebugBundleRoot)
	if err != nil {
		return "", fmt.Errorf("storage 根非法")
	}
	base := filepath.Join(root, "selfmedia_debug")
	// rel 由 Python 产出,通常形如 selfmedia_debug/2026-06-29/…;按 root 拼绝对路径后规整。
	abs := filepath.Clean(filepath.Join(root, filepath.FromSlash(rel)))
	if abs != base && !strings.HasPrefix(abs, base+string(os.PathSeparator)) {
		return "", fmt.Errorf("非法调试包路径")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("非法调试包路径")
	}
	fi, err := os.Lstat(abs)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || !resolvedPathWithin(root, base, abs) {
		return "", fmt.Errorf("调试包不存在或已被清理")
	}
	return abs, nil
}

type selfmediaDOMShape struct {
	Tags          map[string]int `json:"tags"`
	EditableCount int            `json:"editable_count"`
	IframeCount   int            `json:"iframe_count"`
	InputCount    int            `json:"input_count"`
	ButtonCount   int            `json:"button_count"`
}

type selfmediaFrame struct {
	Index int               `json:"index"`
	URL   string            `json:"url"`
	Shape selfmediaDOMShape `json:"shape"`
}

type selfmediaAccountMeta struct {
	ID           int64  `json:"id"`
	TenantID     int64  `json:"tenant_id"`
	PlatformCode string `json:"platform_code"`
}

type selfmediaArticleMeta struct {
	ID               int64 `json:"id"`
	InlineImageCount int   `json:"inline_image_count"`
	ContentLen       int   `json:"content_len"`
}

type selfmediaOptsMeta struct {
	DryRun             bool  `json:"dry_run"`
	DeclareAIGenerated bool  `json:"declare_ai_generated"`
	RecordID           int64 `json:"record_id"`
}

type selfmediaCounts struct {
	Network    int `json:"network"`
	Console    int `json:"console"`
	PageErrors int `json:"pageerrors"`
	Frames     int `json:"frames"`
}

type selfmediaNetworkFailure struct {
	Seq     int    `json:"seq"`
	Method  string `json:"method"`
	URL     string `json:"url"`
	Status  *int   `json:"status"`
	Failure string `json:"failure"`
}

type selfmediaManifest struct {
	Schema          string                    `json:"schema"`
	CapturedAt      string                    `json:"captured_at"`
	PlatformCode    string                    `json:"platform_code"`
	ErrorCode       string                    `json:"error_code"`
	ErrorDetail     string                    `json:"error_detail"`
	FailurePhase    string                    `json:"failure_phase"`
	ControlClass    string                    `json:"control_class"`
	ExcType         string                    `json:"exc_type"`
	Driver          string                    `json:"driver"`
	Headless        *bool                     `json:"headless"`
	Proxy           string                    `json:"proxy"`
	PageURL         string                    `json:"page_url"`
	Account         *selfmediaAccountMeta     `json:"account"`
	Article         *selfmediaArticleMeta     `json:"article"`
	Opts            *selfmediaOptsMeta        `json:"opts"`
	Counts          selfmediaCounts           `json:"counts"`
	NetworkFailures []selfmediaNetworkFailure `json:"network_failures"`
	Frames          []selfmediaFrame          `json:"frames"`
	Files           []string                  `json:"files"`
}

type selfmediaNetworkEntry struct {
	Seq             int               `json:"seq"`
	Started         string            `json:"started"`
	Method          string            `json:"method"`
	URL             string            `json:"url"`
	ResourceType    string            `json:"resource_type"`
	Status          *int              `json:"status"`
	StatusText      string            `json:"status_text"`
	RequestHeaders  map[string]string `json:"request_headers"`
	ResponseHeaders map[string]string `json:"response_headers"`
	FromCache       bool              `json:"from_cache"`
	Failure         string            `json:"failure"`
	DurationMS      *int              `json:"duration_ms"`
}

var (
	debugTagRE         = regexp.MustCompile(`^[a-z][a-z0-9:-]{0,63}$`)
	selfmediaConsoleRE = regexp.MustCompile(`^\[([^]]+)\] ([A-Za-z0-9_.:-]{1,32}): <redacted>(?:  @(https?://[^[:space:]]+):([0-9]+))?$`)
	selfmediaPageErrRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]{0,127}$`)
	contentLengthRE    = regexp.MustCompile(`^[0-9]{1,20}$`)
)

func validSelfmediaManifest(data []byte, contents map[string][]byte) (selfmediaManifest, bool) {
	var m selfmediaManifest
	if !decodeStrictDebugJSON(data, &m) || m.Schema != "geo-pybrowser/selfmedia-debug-bundle@2" ||
		!validRFC3339(m.CapturedAt) || !debugTokenRE.MatchString(m.PlatformCode) ||
		!debugTokenRE.MatchString(m.ErrorCode) || m.ErrorDetail != "" ||
		!debugTokenRE.MatchString(m.FailurePhase) || !debugTokenRE.MatchString(m.ControlClass) ||
		(m.ExcType != "" && !debugTokenRE.MatchString(m.ExcType)) ||
		(m.Driver != "" && !debugTokenRE.MatchString(m.Driver)) || !validDebugProxy(m.Proxy) ||
		(m.PageURL != "" && !validDebugOrigin(m.PageURL)) {
		return m, false
	}
	if m.Account != nil && (m.Account.ID < 0 || m.Account.TenantID < 0 || !debugTokenRE.MatchString(m.Account.PlatformCode)) {
		return m, false
	}
	if m.Article != nil && (m.Article.ID < 0 || !validDebugCount(m.Article.InlineImageCount) || !validDebugCount(m.Article.ContentLen)) {
		return m, false
	}
	if m.Opts != nil && m.Opts.RecordID < 0 {
		return m, false
	}
	for _, n := range []int{m.Counts.Network, m.Counts.Console, m.Counts.PageErrors, m.Counts.Frames} {
		if !validDebugCount(n) {
			return m, false
		}
	}
	if len(m.NetworkFailures) > 40 || len(m.Frames) > 12 || len(m.Frames) != m.Counts.Frames {
		return m, false
	}
	for _, failure := range m.NetworkFailures {
		if failure.Seq < 1 || !debugMethodRE.MatchString(failure.Method) ||
			(failure.URL != "" && !validDebugOrigin(failure.URL)) || !validHTTPStatus(failure.Status) ||
			(failure.Failure != "" && failure.Failure != "request_failed") {
			return m, false
		}
	}
	for _, frame := range m.Frames {
		if frame.Index < 0 || frame.Index >= 12 || (frame.URL != "" && !validDebugOrigin(frame.URL)) || !validDOMShape(frame.Shape) {
			return m, false
		}
	}
	wantFiles := make([]string, 0, len(contents)-1)
	for name := range contents {
		if name != "manifest.json" {
			wantFiles = append(wantFiles, name)
		}
	}
	sort.Strings(wantFiles)
	gotFiles := append([]string(nil), m.Files...)
	sort.Strings(gotFiles)
	if strings.Join(wantFiles, "\x00") != strings.Join(gotFiles, "\x00") || hasDuplicateStrings(m.Files) ||
		contents["network.json"] == nil || contents["error.txt"] == nil {
		return m, false
	}
	return m, true
}

func validSelfmediaNetwork(data []byte, manifest selfmediaManifest) bool {
	var entries []selfmediaNetworkEntry
	if !decodeStrictDebugJSON(data, &entries) || len(entries) != manifest.Counts.Network || len(entries) > 400 {
		return false
	}
	bySeq := make(map[int]selfmediaNetworkEntry, len(entries))
	for _, e := range entries {
		if e.Seq < 1 || bySeq[e.Seq].Seq != 0 || !validRFC3339(e.Started) || !debugMethodRE.MatchString(e.Method) ||
			(e.URL != "" && !validDebugOrigin(e.URL)) || (e.ResourceType != "" && !debugResourceRE.MatchString(e.ResourceType)) ||
			!validHTTPStatus(e.Status) || e.StatusText != "" || !validSafeHeaders(e.RequestHeaders) ||
			!validSafeHeaders(e.ResponseHeaders) || (e.Failure != "" && e.Failure != "request_failed") ||
			(e.DurationMS != nil && (*e.DurationMS < 0 || *e.DurationMS > 86400000)) {
			return false
		}
		bySeq[e.Seq] = e
	}
	for _, f := range manifest.NetworkFailures {
		e, ok := bySeq[f.Seq]
		if !ok || e.Method != f.Method || e.URL != f.URL || e.Failure != f.Failure || !equalOptionalInt(e.Status, f.Status) ||
			(f.Failure == "" && (f.Status == nil || *f.Status < 400)) {
			return false
		}
	}
	return true
}

func validSelfmediaError(data []byte, manifest selfmediaManifest) bool {
	want := "error_code: " + manifest.ErrorCode + "\nexc_type: " + manifest.ExcType + "\npage_url: " + manifest.PageURL + "\n"
	return string(data) == want
}

func validDOMShapeJSON(data []byte) bool {
	var shape selfmediaDOMShape
	return decodeStrictDebugJSON(data, &shape) && validDOMShape(shape)
}

func validDOMShape(shape selfmediaDOMShape) bool {
	for _, n := range []int{shape.EditableCount, shape.IframeCount, shape.InputCount, shape.ButtonCount} {
		if !validDebugCount(n) {
			return false
		}
	}
	if len(shape.Tags) > 2048 {
		return false
	}
	for tag, count := range shape.Tags {
		if !debugTagRE.MatchString(tag) || !validDebugCount(count) {
			return false
		}
	}
	return true
}

func validSelfmediaConsole(data []byte, expected int) bool {
	count := 0
	ok := validDebugLines(data, func(line string) bool {
		count++
		parts := selfmediaConsoleRE.FindStringSubmatch(line)
		if parts == nil || !validRFC3339(parts[1]) {
			return false
		}
		if parts[3] != "" && !validDebugOrigin(parts[3]) {
			return false
		}
		return true
	})
	return ok && count <= 500 && count == expected
}

func validSelfmediaPageErrors(data []byte, expected int) bool {
	if len(data) == 0 || !utf8.Valid(data) {
		return false
	}
	parts := strings.Split(string(data), "\n\n")
	if len(parts) > 120 {
		return false
	}
	for _, part := range parts {
		if !selfmediaPageErrRE.MatchString(part) {
			return false
		}
	}
	return len(parts) == expected
}

func validSafeHeaders(headers map[string]string) bool {
	if len(headers) > 2 {
		return false
	}
	for key, value := range headers {
		switch key {
		case "content-type":
			if len(value) > 256 {
				return false
			}
			mediaType, _, err := mime.ParseMediaType(value)
			if err != nil || !strings.Contains(mediaType, "/") {
				return false
			}
		case "content-length":
			if !contentLengthRE.MatchString(value) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func validDebugProxy(value string) bool {
	if value == "" || value == "<redacted>" {
		return true
	}
	if strings.Contains(value, "://") {
		u, err := url.Parse(value)
		return err == nil && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "socks4" || u.Scheme == "socks5") &&
			u.User == nil && u.Hostname() != "" && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
	}
	u, err := url.Parse("http://" + value)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		return err == nil && n >= 1 && n <= 65535
	}
	return true
}

func validDebugCount(n int) bool { return n >= 0 && n <= 10000000 }

func validHTTPStatus(status *int) bool { return status == nil || (*status >= 100 && *status <= 599) }

func equalOptionalInt(a, b *int) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func hasDuplicateStrings(values []string) bool {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			return true
		}
		seen[value] = struct{}{}
	}
	return false
}

// zipDir 把 dir 下所有文件流式写入 zip(相对 dir 的路径作为 zip 内条目名)。
func zipDir(w io.Writer, dir string) error {
	zw := zip.NewWriter(w)
	defer func() { _ = zw.Close() }()
	return filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // 单文件遍历失败跳过,不中断整包
		}
		if info.IsDir() {
			return nil
		}
		// 安全:跳过符号链接。filepath.Walk 不跟随软链(对软链返回 lstat 信息),但下方 os.Open 会跟随 →
		// 若包内被植入指向 /etc/passwd 之类的软链,内容会被打进 zip。调试包本应只含 Python 写的常规文件
		// (截图/json/log/html),故一律跳过软链(纵深防御,即便有人能写入该目录也无法借此外读任意文件)。
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return nil
		}
		hdr, herr := zip.FileInfoHeader(info)
		if herr != nil {
			return nil
		}
		hdr.Name = filepath.ToSlash(rel)
		hdr.Method = zip.Deflate
		fw, cerr := zw.CreateHeader(hdr)
		if cerr != nil {
			return nil
		}
		f, oerr := os.Open(path)
		if oerr != nil {
			return nil
		}
		defer func() { _ = f.Close() }()
		_, _ = io.Copy(fw, f)
		return nil
	})
}
