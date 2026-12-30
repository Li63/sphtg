package db

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4/source/iofs"
)

// migFileRe 解析迁移文件名: "0063_rename_xxx.up.sql" → 版本 "0063" + 方向 "up"。
var migFileRe = regexp.MustCompile(`^(\d+)_.+\.(up|down)\.sql$`)

// TestEmbeddedMigrations_NoDuplicateOrGap 守护「嵌入迁移集」的健康度。
//
// 背景(真实事故):曾把改名迁移误编号成已被占用的 0062(与 0062_image_pricing_new_ratio 撞号),
// 导致 node 独立部署安装向导报:
//
//	migrate: iofs source: failed to init driver with path migrations:
//	duplicate migration file: 0062_rename_chaojimeijie_to_meiti.down.sql
//
// golang-migrate 的 iofs 在「解析嵌入文件」阶段(连库之前)就会因同一 version+direction
// 出现两次而直接失败,使安装向导整体起不来。该错误一旦随二进制编译进去,必须重新打包才能修。
// 本测试在编译期 / CI 就拦住这类问题,避免再随产物发布出去 —— 这是该 bug 的根因防线。
func TestEmbeddedMigrations_NoDuplicateOrGap(t *testing.T) {
	// 1) 最直接的守护:用 golang-migrate 自己的解析器初始化 iofs。
	//    撞号(同 version+direction 两次)会在这里复现安装向导的同款 error。
	if _, err := iofs.New(migrationsFS, migrationsRoot); err != nil {
		t.Fatalf("嵌入迁移无法初始化(极可能存在撞号 / 命名不规范): %v", err)
	}

	// 2) 更细致的体检:每个版本号必须恰好 1 个 up + 1 个 down。
	entries, err := fs.ReadDir(migrationsFS, migrationsRoot)
	if err != nil {
		t.Fatalf("读取嵌入迁移目录失败: %v", err)
	}
	ups := map[int]string{}
	downs := map[int]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		m := migFileRe.FindStringSubmatch(name)
		if m == nil {
			t.Errorf("迁移目录存在不符合命名规范的文件: %q (应形如 0001_xxx.up.sql / .down.sql)", name)
			continue
		}
		ver, err := strconv.Atoi(m[1]) // "0062" → 62,前导零安全
		if err != nil {
			t.Errorf("无法解析版本号: %q", name)
			continue
		}
		switch m[2] {
		case "up":
			if prev, ok := ups[ver]; ok {
				t.Errorf("版本 %d 存在重复 up 文件: %q 与 %q (撞号)", ver, prev, name)
			}
			ups[ver] = name
		case "down":
			if prev, ok := downs[ver]; ok {
				t.Errorf("版本 %d 存在重复 down 文件: %q 与 %q (撞号)", ver, prev, name)
			}
			downs[ver] = name
		}
	}
	if len(ups) == 0 {
		t.Fatal("没有解析到任何迁移文件")
	}

	// 3) up / down 必须成对(缺一半会让 Up/Down 行为异常)。
	versions := make([]int, 0, len(ups))
	for v, upName := range ups {
		versions = append(versions, v)
		if _, ok := downs[v]; !ok {
			t.Errorf("版本 %d 只有 up(%q),缺少对应 down", v, upName)
		}
	}
	for v, downName := range downs {
		if _, ok := ups[v]; !ok {
			t.Errorf("版本 %d 只有 down(%q),缺少对应 up", v, downName)
		}
	}

	// 4) 断号检测:本项目约定迁移版本号严格连续递增,断号通常意味着误删文件。
	//    golang-migrate 本身不强制连续,故仅告警(若确为有意压缩历史,可忽略本提示)。
	sort.Ints(versions)
	for i := 1; i < len(versions); i++ {
		if versions[i] != versions[i-1]+1 {
			t.Logf("提示: 迁移版本号断号 %d → %d (中间缺 %04d);若非有意请检查是否漏文件",
				versions[i-1], versions[i], versions[i-1]+1)
		}
	}
}

// TestEmbeddedMigrations_KeepPublishedWorkflowVersions prevents a rollback from
// deleting migrations that may already be recorded in a production database.
// golang-migrate must still be able to resolve both directions at the current
// database version even when the application feature itself has been reverted.
func TestEmbeddedMigrations_KeepPublishedWorkflowVersions(t *testing.T) {
	for _, name := range []string{
		"migrations/0208_selfmedia_workflow_attempt.up.sql",
		"migrations/0208_selfmedia_workflow_attempt.down.sql",
		"migrations/0209_selfmedia_workflow_registry.up.sql",
		"migrations/0209_selfmedia_workflow_registry.down.sql",
	} {
		if _, err := fs.Stat(migrationsFS, name); err != nil {
			t.Errorf("已发布迁移不得删除 %q: %v", name, err)
		}
	}
}

// TestValidateSourceMigrations 守护「中心现编现打 node 发布包」的编译前校验:
// 复刻真实事故 —— tar 解压新发布包覆盖旧 source/ 时,旧版本残留的 0062_rename_* 成孤儿,
// 与现版本的 0062_image_pricing 撞号。ValidateSourceMigrations 应在 go build 前就拦下。
func TestValidateSourceMigrations(t *testing.T) {
	root := t.TempDir()
	migDir := filepath.Join(root, filepath.FromSlash(MigrationsSubpath))
	if err := os.MkdirAll(migDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(migDir, name), []byte("-- noop\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 合法集:每版本成对 up/down
	write("0001_init.up.sql")
	write("0001_init.down.sql")
	write("0062_image_pricing_new_ratio.up.sql")
	write("0062_image_pricing_new_ratio.down.sql")
	write("0063_rename_chaojimeijie_to_meiti.up.sql")
	write("0063_rename_chaojimeijie_to_meiti.down.sql")
	if err := ValidateSourceMigrations(root); err != nil {
		t.Fatalf("合法迁移集不应报错: %v", err)
	}

	// 注入孤儿 0062_rename(复刻 tar 覆盖残留)→ 与 0062_image_pricing 同版本同方向撞号
	write("0062_rename_chaojimeijie_to_meiti.up.sql")
	write("0062_rename_chaojimeijie_to_meiti.down.sql")
	err := ValidateSourceMigrations(root)
	if err == nil {
		t.Fatal("撞号迁移集应校验失败,却通过了")
	}
	if !strings.Contains(err.Error(), "duplicate migration file") {
		t.Errorf("错误信息应含 \"duplicate migration file\",实际: %v", err)
	}
}
