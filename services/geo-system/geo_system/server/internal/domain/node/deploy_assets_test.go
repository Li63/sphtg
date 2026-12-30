package node

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestNodeDeployAssets 校验自有域名随包资产:集合完整、脚本带 shebang 且可执行、
// 并用 bash -n 做语法校验(避免内嵌脚本字符串里藏 shell 语法错误,到节点上才暴露)。
func TestNodeDeployAssets(t *testing.T) {
	want := map[string]bool{
		"deploy/nginx/geo-node-customer-domains.conf": false,
		"deploy/nginx/geo-customer-domains.conf":      false,
		"deploy/scripts/geo-cert-setup.sh":            false,
		"deploy/scripts/geo-cert-cron.sh":             false,
		"deploy/README-custom-domain.md":              false,
	}

	dir := t.TempDir()
	bash, _ := exec.LookPath("bash") // 无 bash 时跳过语法校验(如纯 Windows CI)

	for _, a := range nodeDeployAssets() {
		seen, ok := want[a.path]
		if !ok {
			t.Errorf("非预期的随包资产路径: %s", a.path)
			continue
		}
		if seen {
			t.Errorf("随包资产路径重复: %s", a.path)
		}
		want[a.path] = true

		if strings.TrimSpace(a.body) == "" {
			t.Errorf("随包资产 %s 内容为空", a.path)
		}

		if strings.HasSuffix(a.path, ".sh") {
			if !a.exec {
				t.Errorf("脚本 %s 应标记为可执行(exec=true)", a.path)
			}
			if !strings.HasPrefix(a.body, "#!/usr/bin/env bash") {
				t.Errorf("脚本 %s 缺少 bash shebang", a.path)
			}
			if bash != "" {
				p := filepath.Join(dir, filepath.Base(a.path))
				if err := os.WriteFile(p, []byte(a.body), 0o644); err != nil {
					t.Fatal(err)
				}
				if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
					t.Errorf("bash -n 校验失败 %s: %v\n%s", a.path, err, out)
				}
			}
		}
	}

	for p, seen := range want {
		if !seen {
			t.Errorf("缺少预期的随包资产: %s", p)
		}
	}
}

// TestNodeReadmeFormat 校验 README 模板的 fmt 占位与实参匹配(多余 % 会在打包期产出 %!s 乱码)。
func TestNodeReadmeFormat(t *testing.T) {
	out := fmt.Sprintf(nodeReadme, "1.2.3", "linux/amd64")
	if strings.Contains(out, "%!") {
		t.Errorf("README fmt 占位与实参不匹配(出现 %%! 乱码):\n%s", out)
	}
	if !strings.Contains(out, "1.2.3") || !strings.Contains(out, "linux/amd64") {
		t.Error("README 未正确填入 version / target")
	}
}

// TestNodeStartScriptsSyntax 用 bash -n 校验后台 start/stop/restart 脚本语法(内嵌字符串易藏 shell 错)。
func TestNodeStartScriptsSyntax(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("无 bash,跳过语法校验")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"start.sh":   nodeStartSh,
		"stop.sh":    nodeStopSh,
		"restart.sh": nodeRestartSh,
	} {
		if !strings.HasPrefix(body, "#!/usr/bin/env bash") {
			t.Errorf("%s 缺少 bash shebang", name)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
			t.Errorf("bash -n 校验失败 %s: %v\n%s", name, err, out)
		}
	}
}
