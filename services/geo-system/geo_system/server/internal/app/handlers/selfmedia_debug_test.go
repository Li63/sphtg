package handlers

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestExtractAndStripDebugBundlePath(t *testing.T) {
	extra := json.RawMessage(`{"kind":"selfmedia","current_step":"发布失败","debug_bundle_path":"selfmedia_debug/2026-06-29/x","account_name":"张三"}`)

	if got := extractDebugBundlePath(extra); got != "selfmedia_debug/2026-06-29/x" {
		t.Fatalf("extractDebugBundlePath = %q", got)
	}

	stripped := stripExtraKeys(extra, "debug_bundle_path")
	var m map[string]any
	if err := json.Unmarshal(stripped, &m); err != nil {
		t.Fatalf("unmarshal stripped: %v", err)
	}
	if _, ok := m["debug_bundle_path"]; ok {
		t.Fatalf("debug_bundle_path 应已被剥离:%s", stripped)
	}
	// 其它键必须原样保留(剥离不能误伤展示字段)。
	if m["account_name"] != "张三" || m["current_step"] != "发布失败" {
		t.Fatalf("剥离误伤了其它键:%s", stripped)
	}

	// 无该键时原样返回(不重排、不破坏)。
	noBundle := json.RawMessage(`{"kind":"selfmedia"}`)
	if got := string(stripExtraKeys(noBundle, "debug_bundle_path")); got != `{"kind":"selfmedia"}` {
		t.Fatalf("无该键应原样返回,got %s", got)
	}
	// 空 extra 安全。
	if extractDebugBundlePath(nil) != "" {
		t.Fatalf("nil extra 应返回空")
	}
}

func TestNewRecordDTOGating(t *testing.T) {
	// 注:newRecordDTO 入参是 publish.Record,这里验证内部字段剥离 + 仅 canDebug 才置可用位。
	extra := json.RawMessage(`{"debug_bundle_path":"selfmedia_debug/2026-06-29/x","submit_state":"final_submit_started","desktop_attempt_id":"attempt-a","desktop_assets":[{"id":"cover","source_ref":"https://private.example/cover.png"}],"desktop_snapshot_digest":"private-digest","submitted_title":"最终人工标题","checkpoint_snapshot_digest":"content-or-config-oracle","pre_submit_diagnostic":{"stage":"draft_reload"},"post_submit_diagnostic":{"request_state":"response_2xx"},"verification_revocation":{"admin_user_id":9,"reason":"旧稿误判"},"verification":{"stage":"manual_required","reason":"verification_revoked","attempts":1},"kind":"selfmedia"}`)

	// canDebug=false(普通租户):不暴露可用位,且 extra 里路径被剥离。
	rec := publish.Record{Extra: extra}
	dto := newRecordDTO(rec, "标题", false)
	if !dto.FinalSubmitProtected {
		t.Fatalf("legacy submit_state must be exposed as a protected record")
	}
	if dto.DebugBundleAvailable {
		t.Fatalf("非代入时 DebugBundleAvailable 必须为 false")
	}
	if extractDebugBundlePath(dto.Extra) != "" {
		t.Fatalf("对外 extra 必须已剥离 debug_bundle_path")
	}
	var publicExtra map[string]any
	if err := json.Unmarshal(dto.Extra, &publicExtra); err != nil {
		t.Fatalf("unmarshal public extra: %v", err)
	}
	if _, ok := publicExtra["submit_state"]; ok {
		t.Fatalf("对外 extra 必须已剥离 submit_state: %s", dto.Extra)
	}
	if _, ok := publicExtra["desktop_attempt_id"]; ok {
		t.Fatalf("对外 extra 必须已剥离 desktop_attempt_id: %s", dto.Extra)
	}
	if _, ok := publicExtra["desktop_assets"]; ok {
		t.Fatalf("对外 extra 必须已剥离 desktop_assets: %s", dto.Extra)
	}
	if _, ok := publicExtra["desktop_snapshot_digest"]; ok {
		t.Fatalf("对外 extra 必须已剥离 desktop_snapshot_digest: %s", dto.Extra)
	}
	if _, ok := publicExtra["submitted_title"]; ok {
		t.Fatalf("对外 extra 必须已剥离 submitted_title: %s", dto.Extra)
	}
	if _, ok := publicExtra["checkpoint_snapshot_digest"]; ok {
		t.Fatalf("对外 extra 必须已剥离 checkpoint_snapshot_digest: %s", dto.Extra)
	}
	if _, ok := publicExtra["pre_submit_diagnostic"]; ok {
		t.Fatalf("对外 extra 必须已剥离 pre_submit_diagnostic: %s", dto.Extra)
	}
	if _, ok := publicExtra["post_submit_diagnostic"]; ok {
		t.Fatalf("对外 extra 必须已剥离 post_submit_diagnostic: %s", dto.Extra)
	}
	if _, ok := publicExtra["verification_revocation"]; ok {
		t.Fatalf("管理员撤销审计详情不得进入租户 DTO: %s", dto.Extra)
	}
	if _, ok := publicExtra["verification"]; !ok {
		t.Fatalf("租户 DTO 应保留脱敏核验进度: %s", dto.Extra)
	}
	if publicExtra["kind"] != "selfmedia" {
		t.Fatalf("剥离内部字段时误伤展示字段: %s", dto.Extra)
	}

	// canDebug=true(超管代入)且有包:置可用位;路径仍剥离(前端只拿布尔位)。
	dto2 := newRecordDTO(publish.Record{Extra: extra}, "标题", true)
	if !dto2.DebugBundleAvailable {
		t.Fatalf("代入且有包时 DebugBundleAvailable 必须为 true")
	}
	if extractDebugBundlePath(dto2.Extra) != "" {
		t.Fatalf("即便可下载,对外 extra 也必须剥离路径(前端走专用端点取)")
	}

	// canDebug=true 但无包:不置可用位。
	dto3 := newRecordDTO(publish.Record{Extra: json.RawMessage(`{"kind":"selfmedia"}`)}, "标题", true)
	if dto3.DebugBundleAvailable {
		t.Fatalf("无包时即便代入也不应置可用位")
	}
	if dto3.FinalSubmitProtected {
		t.Fatalf("无最终提交证据的普通记录不应被标记为受保护")
	}
}

func TestNewRecordDTOPreservesDesktopStatusSyncFields(t *testing.T) {
	now := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	rec := publish.Record{
		ID: 12, ExecutionChannel: publish.ExecutionDesktop, AttemptID: "attempt-a",
		ExecutorRevision: "2.7.0", DeviceID: "device-a", CurrentAgent: "AssetAgent",
		CurrentStep: "正在校验素材", ControlMode: "human_active", ProgressPercent: 37,
		EventSequence: 9, LastHeartbeatAt: &now, ManualInterventionAt: &now,
		FinalSubmitStartedAt: &now,
	}
	dto := newRecordDTO(rec, "桌面发布文章", false)
	encoded, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(encoded, &body); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{
		"execution_channel": "desktop", "attempt_id": "attempt-a", "executor_revision": "2.7.0",
		"device_id": "device-a", "current_agent": "AssetAgent", "current_step": "正在校验素材",
		"control_mode": "human_active", "progress_percent": float64(37), "event_sequence": float64(9),
	} {
		if body[key] != want {
			t.Fatalf("desktop status field %s = %#v, want %#v; body=%s", key, body[key], want, encoded)
		}
	}
	for _, key := range []string{"last_heartbeat_at", "manual_intervention_at", "final_submit_started_at"} {
		if body[key] == nil || body[key] == "" {
			t.Fatalf("desktop timestamp %s was lost; body=%s", key, encoded)
		}
	}
}

func TestSafeBundleDirTraversalGuard(t *testing.T) {
	root := t.TempDir()
	// 造一个真实调试包目录。
	bundleRel := "selfmedia_debug/2026-06-29/120000_bilibili_acc7_x"
	abs := filepath.Join(root, filepath.FromSlash(bundleRel))
	if err := os.MkdirAll(abs, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	h := &SelfMediaHandler{DebugBundleRoot: root}

	// 合法路径解析成功。
	got, err := h.safeBundleDir(bundleRel)
	if err != nil {
		t.Fatalf("合法路径应通过:%v", err)
	}
	if filepath.Clean(got) != filepath.Clean(abs) {
		t.Fatalf("解析路径不符:%s vs %s", got, abs)
	}

	// 路径穿越必须拒绝。
	for _, bad := range []string{
		"selfmedia_debug/../../etc/passwd",
		"../../../etc/passwd",
		"uploads/2026/x", // 不在 selfmedia_debug 下
		"selfmedia_debug/2026-06-29/不存在",
	} {
		if _, err := h.safeBundleDir(bad); err == nil {
			t.Fatalf("非法/越界路径必须拒绝:%q", bad)
		}
	}

	// 根未配置时不可用。
	empty := &SelfMediaHandler{}
	if _, err := empty.safeBundleDir(bundleRel); err == nil {
		t.Fatalf("DebugBundleRoot 空时必须报错")
	}
}

func TestSafeBundleDirRejectsTopLevelAndEscapingSymlinks(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "selfmedia_debug")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "linked")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	h := &SelfMediaHandler{DebugBundleRoot: root}
	if _, err := h.safeBundleDir("selfmedia_debug/linked"); err == nil {
		t.Fatal("top-level bundle-directory symlink must be rejected")
	}
	if err := os.MkdirAll(filepath.Join(outside, "bundle"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.safeBundleDir("selfmedia_debug/linked/bundle"); err == nil {
		t.Fatal("path resolving outside the debug root must be rejected")
	}
}

func writeValidSelfmediaDebugBundle(t *testing.T, dir string, extras map[string]string) {
	t.Helper()
	files := map[string]string{
		"network.json": "[]",
		"error.txt":    "error_code: platform_down\nexc_type: TimeoutError\npage_url: https://example.com\n",
	}
	for name, content := range extras {
		files[name] = content
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	counts := map[string]any{"network": 0, "console": 0, "pageerrors": 0, "frames": 0}
	if raw, ok := files["network.json"]; ok {
		var entries []any
		if err := json.Unmarshal([]byte(raw), &entries); err == nil {
			counts["network"] = len(entries)
		}
	}
	if raw, ok := files["console.log"]; ok && raw != "" {
		counts["console"] = len(strings.Split(raw, "\n"))
	}
	if raw, ok := files["pageerrors.log"]; ok && raw != "" {
		counts["pageerrors"] = len(strings.Split(raw, "\n\n"))
	}
	manifest := map[string]any{
		"schema": "geo-pybrowser/selfmedia-debug-bundle@2", "captured_at": "2026-10-11T09:40:00+00:00",
		"platform_code": "bilibili", "error_code": "platform_down", "error_detail": "",
		"failure_phase": "navigation", "control_class": "generic_control", "exc_type": "TimeoutError",
		"driver": "playwright", "headless": true, "proxy": "", "page_url": "https://example.com",
		"account": nil, "article": nil, "opts": nil,
		"counts":           counts,
		"network_failures": []any{}, "frames": []any{}, "files": names,
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRequireSanitizedDebugBundleAcceptsCurrentPythonV2Shapes(t *testing.T) {
	dir := t.TempDir()
	writeValidSelfmediaDebugBundle(t, dir, map[string]string{
		"dom_shape.json": `{"tags":{"html":1,"body":1,"div":12},"editable_count":1,"iframe_count":0,"input_count":2,"button_count":3}`,
		"network.json":   `[{"seq":1,"started":"2026-10-11T09:40:00+00:00","method":"GET","url":"https://example.com:443","resource_type":"xhr","status":204,"status_text":"","request_headers":{"content-type":"application/json; charset=utf-8"},"response_headers":{"content-length":"0"},"from_cache":false,"failure":"","duration_ms":12}]`,
		"console.log":    "[2026-10-11T09:40:00+00:00] warning: <redacted>  @https://example.com:17",
		"pageerrors.log": "TimeoutError\n\nTypeError",
	})
	if err := requireSanitizedDebugBundle(dir); err != nil {
		t.Fatalf("current Python @2 shape rejected: %v", err)
	}
}

func TestRequireSanitizedDebugBundleRejectsLegacyArtifacts(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"schema":"geo-pybrowser/selfmedia-debug-bundle@1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := requireSanitizedDebugBundle(dir); err == nil {
		t.Fatal("legacy bundle must be blocked")
	}
	writeValidSelfmediaDebugBundle(t, dir, nil)
	if err := requireSanitizedDebugBundle(dir); err != nil {
		t.Fatalf("sanitized bundle rejected: %v", err)
	}
	for _, forbidden := range []string{"cookies.json", "page.html", "screenshot.png"} {
		path := filepath.Join(dir, forbidden)
		if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := requireSanitizedDebugBundle(dir); err == nil {
			t.Fatalf("新版清单夹带 %s 必须整包拒绝", forbidden)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	writeValidSelfmediaDebugBundle(t, dir, map[string]string{"dom_shape.json": `{"tags":{"div":4},"editable_count":1,"iframe_count":0,"input_count":1,"button_count":2}`})
	if err := requireSanitizedDebugBundle(dir); err != nil {
		t.Fatalf("白名单结构文件被错误拒绝: %v", err)
	}
}

func TestRequireSanitizedDebugBundleRejectsSemanticStuffing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, dir string)
	}{
		{name: "unknown manifest field cookie", mutate: func(t *testing.T, dir string) {
			raw, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
			var value map[string]any
			_ = json.Unmarshal(raw, &value)
			value["cookie"] = "sid=secret"
			raw, _ = json.Marshal(value)
			_ = os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600)
		}},
		{name: "html in error allowlisted file", mutate: func(t *testing.T, dir string) {
			_ = os.WriteFile(filepath.Join(dir, "error.txt"), []byte("<html>article secret</html>"), 0o600)
		}},
		{name: "cookie header in network json", mutate: func(t *testing.T, dir string) {
			network := `[{"seq":1,"started":"2026-10-11T09:40:00Z","method":"POST","url":"https://example.com","resource_type":"xhr","status":500,"status_text":"","request_headers":{"cookie":"sid=secret"},"response_headers":{},"from_cache":false,"failure":"","duration_ms":10}]`
			_ = os.WriteFile(filepath.Join(dir, "network.json"), []byte(network), 0o600)
			raw, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
			var value map[string]any
			_ = json.Unmarshal(raw, &value)
			value["counts"].(map[string]any)["network"] = 1
			raw, _ = json.Marshal(value)
			_ = os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600)
		}},
		{name: "token path in origin-only URL", mutate: func(t *testing.T, dir string) {
			raw, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
			var value map[string]any
			_ = json.Unmarshal(raw, &value)
			value["page_url"] = "https://example.com/editor?token=secret"
			raw, _ = json.Marshal(value)
			_ = os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600)
		}},
		{name: "png bytes in json allowlisted file", mutate: func(t *testing.T, dir string) {
			_ = os.WriteFile(filepath.Join(dir, "network.json"), []byte("\x89PNG\r\n\x1a\nsecret"), 0o600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeValidSelfmediaDebugBundle(t, dir, nil)
			tc.mutate(t, dir)
			if err := requireSanitizedDebugBundle(dir); err == nil {
				t.Fatal("semantically unsafe bundle was accepted")
			}
		})
	}
}

// TestZipDirSkipsSymlinks:包内若被植入软链(指向包外敏感文件),zipDir 必须跳过、绝不把目标内容打进 zip。
func TestZipDirSkipsSymlinks(t *testing.T) {
	dir := t.TempDir()
	// 包内一个正常文件。
	if err := os.WriteFile(filepath.Join(dir, "screenshot.png"), []byte("PNG"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	// 包外一个"敏感"文件 + 包内指向它的软链。
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET-COOKIE"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "evil.txt")); err != nil {
		t.Skipf("当前平台/权限无法创建软链(Windows 非管理员常见),跳过:%v", err)
	}

	var buf bytes.Buffer
	if err := zipDir(&buf, dir); err != nil {
		t.Fatalf("zipDir: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	for _, f := range zr.File {
		if f.Name == "evil.txt" {
			t.Fatalf("软链不应进 zip")
		}
		rc, _ := f.Open()
		content := new(bytes.Buffer)
		_, _ = content.ReadFrom(rc)
		_ = rc.Close()
		if bytes.Contains(content.Bytes(), []byte("TOP-SECRET-COOKIE")) {
			t.Fatalf("软链目标内容泄漏进 zip:%s", f.Name)
		}
	}
	// 正常文件应在。
	var hasShot bool
	for _, f := range zr.File {
		if f.Name == "screenshot.png" {
			hasShot = true
		}
	}
	if !hasShot {
		t.Fatalf("正常文件 screenshot.png 应被打包")
	}
}
