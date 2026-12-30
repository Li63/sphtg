package migration

import "testing"

// TestNormalizeInsertArg_EmptyStringSurvivesGobRoundTrip 复现并守护迁入空串列报 NOT NULL 的回归:
//
// driver 把非 NULL 的空字符串列扫成空 []byte{};gob 编解码后它收敛成 typed-nil []byte,
// 若直接当 INSERT 参数会被 database/sql 写成 SQL NULL,撞 NOT NULL 列(如 organizations.address)。
// normalizeInsertArg 必须把它复原成空串,同时保持"真正 NULL(untyped nil)"与"非空 []byte"不变。
func TestNormalizeInsertArg_EmptyStringSurvivesGobRoundTrip(t *testing.T) {
	rows := []map[string]any{{
		"address":    []byte{},       // 非 NULL 空字符串列(NOT NULL DEFAULT '')
		"name":       []byte("acme"), // 普通非空文本列
		"deleted_at": nil,            // 真正可空列的 SQL NULL
	}}

	enc, err := encodeRows(rows)
	if err != nil {
		t.Fatalf("encodeRows: %v", err)
	}
	out, err := decodeRows(enc)
	if err != nil {
		t.Fatalf("decodeRows: %v", err)
	}
	got := out[0]

	// 关键:空串列经 gob 往返变成 typed-nil []byte,必须被复原成 "",否则插入 NOT NULL 列报错。
	if v := normalizeInsertArg(got["address"]); v != "" {
		t.Fatalf("空字符串列应复原为空串,got %#v", v)
	}
	// 非空文本字节不丢。
	if v, ok := normalizeInsertArg(got["name"]).([]byte); !ok || string(v) != "acme" {
		t.Fatalf("非空文本列应原样保留为 []byte(\"acme\"),got %#v", got["name"])
	}
	// 真正的 NULL 必须保持 nil(不能被误填成空串,否则可空时间戳/外键列语义被破坏)。
	if v := normalizeInsertArg(got["deleted_at"]); v != nil {
		t.Fatalf("真正的 NULL 必须保持 nil,got %#v", v)
	}
}

// TestInsertableCols_SkipsPKAndGeneratedColumns 守护迁入拼 INSERT 时跳过自增主键与生成列:
//
// 生成列(uniq_* 等 STORED GENERATED)由库按表达式自动派生,显式赋值会报 MySQL 3105
// (导出端 SELECT * 会带出它们)。insertableCols 必须按 skip 集剔除生成列、按 omitPK 剔除自增主键,
// 其余列原样保留且排序;skip 为 nil 时不得 panic、不跳过任何非主键列。
func TestInsertableCols_SkipsPKAndGeneratedColumns(t *testing.T) {
	row := map[string]any{
		"id":        int64(7),  // 自增主键:omitPK 时跳过
		"name":      "acme",    // 普通列
		"email":     "a@b.com", // 普通列
		"uniq_name": "acme",    // 生成列:必须跳过(否则 3105)
	}
	skip := map[string]bool{"uniq_name": true}

	eq := func(label string, got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s 列集不符: got %v want %v", label, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s 列序/内容不符: got %v want %v", label, got, want)
			}
		}
	}

	// 自增主键:跳过 id 与生成列 uniq_name,保留 email/name(已排序)。
	eq("omitPK", insertableCols(row, true, "id", skip), []string{"email", "name"})
	// 非自增主键:保留主键 id,仍跳过生成列。
	eq("keepPK", insertableCols(row, false, "id", skip), []string{"email", "id", "name"})
	// skip 为 nil:不 panic,且只按 omitPK 跳主键。
	eq("nilSkip", insertableCols(row, true, "id", nil), []string{"email", "name", "uniq_name"})
}

// TestNormalizeInsertArg_Cases 直接覆盖各取值分支。
func TestNormalizeInsertArg_Cases(t *testing.T) {
	if got := normalizeInsertArg([]byte(nil)); got != "" {
		t.Fatalf("typed-nil []byte 应 → 空串,got %#v", got)
	}
	if got := normalizeInsertArg([]byte{}); got != "" {
		t.Fatalf("空 []byte 应 → 空串,got %#v", got)
	}
	if got := normalizeInsertArg(nil); got != nil {
		t.Fatalf("untyped nil(真正 NULL)应保持 nil,got %#v", got)
	}
	if got, ok := normalizeInsertArg([]byte("x")).([]byte); !ok || string(got) != "x" {
		t.Fatalf("非空 []byte 应原样保留,got %#v", normalizeInsertArg([]byte("x")))
	}
	if got := normalizeInsertArg(int64(7)); got != int64(7) {
		t.Fatalf("整型应原样保留,got %#v", got)
	}
}
