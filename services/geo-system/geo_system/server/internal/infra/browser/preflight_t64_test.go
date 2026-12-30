package browser

import "testing"

// TestBuildInstallCmd_AptT64 锁定「Ubuntu 24.04+/Debian 13+ 的 time_t(t64)改名」修复:
//   - 受影响包(libasound2 等)在 apt 命令里被包成 $(t <pkg>) 运行时解析
//   - 未受影响包(libgbm1 等)原样直出
//   - 出现受影响包时,命令前缀注入 t() 探测函数
//   - 命令必须先 `apt-get update` 再安装,保证 apt-cache 看到的是刷新后的列表
//
// 纯字符串拼装、无 exec,跨平台可跑(不依赖 Linux/apt)。
func TestBuildInstallCmd_AptT64(t *testing.T) {
	d := Distro{ID: "ubuntu", PackageManager: "apt", NeedsSudo: false}
	missing := []MissingLib{
		{SoName: "libgbm.so.1", AptPackage: "libgbm1"},
		{SoName: "libasound.so.2", AptPackage: "libasound2"},
		{SoName: "libcups.so.2", AptPackage: "libcups2"},
		{SoName: "libatk-1.0.so.0", AptPackage: "libatk1.0-0"},
		{SoName: "libatk-bridge-2.0.so.0", AptPackage: "libatk-bridge2.0-0"},
		{SoName: "libgtk-3.so.0", AptPackage: "libgtk-3-0"},
	}
	cmd := buildInstallCmd(missing, d)

	mustContain := []string{
		"t(){ apt-cache show",       // t() 探测函数已注入
		"apt-get update && apt-get", // 先 update 再装(保证 apt-cache 列表新鲜)
		"$(t libasound2)",           // 多 provider 虚拟包,正是用户踩的那个
		"$(t libcups2)",
		"$(t libatk1.0-0)",
		"$(t libatk-bridge2.0-0)",
		"$(t libgtk-3-0)",
		"libgbm1", // 未受影响包原样直出
	}
	for _, sub := range mustContain {
		if !contains(cmd, sub) {
			t.Errorf("apt 安装命令缺少 %q\n实际: %s", sub, cmd)
		}
	}
	// 未受影响包绝不能被包成 $(t ...)
	if contains(cmd, "$(t libgbm1)") {
		t.Errorf("libgbm1 不该被 t64 包裹\n实际: %s", cmd)
	}
	// 旧实现的裸 libasound2 直装会报 "no installation candidate",必须已消除
	if contains(cmd, "install -y libgbm1 libasound2 ") || contains(cmd, " libasound2 libxshmfence") {
		t.Errorf("仍残留裸 libasound2 直装(t64 系统会失败)\n实际: %s", cmd)
	}
}

// TestBuildInstallCmd_AptNoT64WhenUnaffected 没有受影响包时不应注入 t() 噪音。
func TestBuildInstallCmd_AptNoT64WhenUnaffected(t *testing.T) {
	d := Distro{ID: "ubuntu", PackageManager: "apt", NeedsSudo: true}
	missing := []MissingLib{
		{SoName: "libgbm.so.1", AptPackage: "libgbm1"},
		{SoName: "libnss3.so", AptPackage: "libnss3"},
	}
	cmd := buildInstallCmd(missing, d)
	if contains(cmd, "t(){") {
		t.Errorf("无受影响包时不应注入 t() 函数\n实际: %s", cmd)
	}
	if !contains(cmd, "sudo apt-get update && sudo apt-get install -y ") {
		t.Errorf("NeedsSudo 时应带 sudo 前缀\n实际: %s", cmd)
	}
}

// TestBuildInstallCmd_FontPkgKeepsFcCache 装字体包仍要 fc-cache,且 t64 与 fc-cache 共存正确。
func TestBuildInstallCmd_FontPkgKeepsFcCache(t *testing.T) {
	d := Distro{ID: "ubuntu", PackageManager: "apt", NeedsSudo: false}
	missing := []MissingLib{
		{SoName: "libasound.so.2", AptPackage: "libasound2"},
		cjkFontPackage,
	}
	cmd := buildInstallCmd(missing, d)
	if !contains(cmd, "$(t libasound2)") {
		t.Errorf("应包含 t64 解析\n实际: %s", cmd)
	}
	if !contains(cmd, "&& ( fc-cache -fv 2>&1 || true )") {
		t.Errorf("装字体包应追加 fc-cache\n实际: %s", cmd)
	}
}

// TestBuildInstallCmd_YumUnaffectedByT64 yum/dnf 路径不受 t64 逻辑影响(只 apt 有 t64 改名)。
func TestBuildInstallCmd_YumUnaffectedByT64(t *testing.T) {
	d := Distro{ID: "centos", PackageManager: "yum", NeedsSudo: false}
	missing := []MissingLib{
		{SoName: "libasound.so.2", YumPackage: "alsa-lib"},
		{SoName: "libgbm.so.1", YumPackage: "mesa-libgbm"},
	}
	cmd := buildInstallCmd(missing, d)
	if contains(cmd, "t(){") || contains(cmd, "$(t ") {
		t.Errorf("yum 路径不该有 t64 逻辑\n实际: %s", cmd)
	}
	if !contains(cmd, "yum install -y alsa-lib mesa-libgbm") {
		t.Errorf("yum 命令不对\n实际: %s", cmd)
	}
}

// contains 简易子串判断,避免引入 strings 仅为测试(包内已有 strings 但保持测试自洽)。
func contains(s, sub string) bool {
	if sub == "" {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
