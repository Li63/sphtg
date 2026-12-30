package pybrowser

import (
	"strings"
	"testing"
)

// childBaseEnv 必须剔除继承环境里残留的 GEO_PYBROWSER_* 受管键(否则与 launch 注入的权威值形成重复键,
// 子进程按 first/last-wins 可能读到旧 token → 401 "invalid or missing bearer token"),同时原样保留其它变量。
func TestChildBaseEnvStripsManagedKeysKeepsOthers(t *testing.T) {
	// 残留一个 docker 时代的旧 token + 一个受管端口(都应被剔除),外加一个无关变量(应保留)。
	t.Setenv("GEO_PYBROWSER_TOKEN", "stale-orphan-token")
	t.Setenv("GEO_PYBROWSER_PORT", "9999")
	t.Setenv("GEO_PYBROWSER_UNRELATED_KEEP_XYZ", "keep-me")

	env := childBaseEnv()

	// 所有受管键都应被剔除(launch 随后追加权威值)。
	for _, k := range managedEnvKeys {
		for _, kv := range env {
			if strings.HasPrefix(kv, k+"=") {
				t.Fatalf("受管键 %s 应被剔除,却仍在 base env 中: %q", k, kv)
			}
		}
	}

	// 非受管变量必须原样保留(哪怕前缀相近)。
	var kept bool
	for _, kv := range env {
		if kv == "GEO_PYBROWSER_UNRELATED_KEEP_XYZ=keep-me" {
			kept = true
			break
		}
	}
	if !kept {
		t.Fatal("childBaseEnv 误删了非受管环境变量")
	}
}
