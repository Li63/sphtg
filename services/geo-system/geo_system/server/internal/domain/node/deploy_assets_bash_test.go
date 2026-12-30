package node

import (
	"os/exec"
	"strings"
	"testing"
)

// TestEmbeddedCertScriptsBashValid 校验打进发布包的两个 shell 脚本(以 Go 原始字符串内嵌)语法合法。
// 防手改内嵌脚本时引入 bash 语法错误——打进包后才在客户机暴露就晚了。无 bash 的开发机自动跳过。
func TestEmbeddedCertScriptsBashValid(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("无 bash,跳过内嵌脚本语法校验")
	}
	for name, body := range map[string]string{
		"geo-cert-setup.sh": nodeCertSetupSh,
		"geo-cert-cron.sh":  nodeCertCronSh,
	} {
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(body)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s bash -n 不通过: %v\n%s", name, err, out)
		}
	}
}
