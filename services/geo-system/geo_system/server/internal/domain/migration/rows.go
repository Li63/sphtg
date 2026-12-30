package migration

import (
	"database/sql"
	"strconv"
	"strings"
)

// queryRows 执行查询并把每行扫成 map[col]value。
// 扫到 *any 时 go-sql-driver 给出原生类型:整型→int64、浮点→float64、
// 文本/JSON/VARCHAR/DECIMAL→[]byte、DATETIME(parseTime)→time.Time、NULL→nil。
// 这些原值原样回传给 INSERT 参数即可正确落库,无需任何格式转换。
func queryRows(db *sql.DB, query string, args ...any) ([]map[string]any, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			m[c] = vals[i]
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// rowQuerier 抽象 *sql.DB 与 *sql.Tx 的只读查询能力(loadGeneratedColumns 在导出/导入两端复用)。
type rowQuerier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// loadGeneratedColumns 查当前库每张表的「生成列」集合(STORED/VIRTUAL GENERATED)。
//
// 背景:本系统用 STORED 生成列(uniq_* 等)实现"仅活跃行唯一"——活跃行取真实值、软删/空值转 NULL。
// 这些列由库按表达式自动派生,对其显式 INSERT/UPDATE 赋值会报 MySQL 3105
// (The value specified for generated column ... is not allowed)。而导出端 `SELECT *` 会带出它们,
// 故导入端拼 INSERT 前必须按表剔除、交给库重算(node 侧唯一约束照常生效);导出端也顺手剔除,
// 使迁移包不携带派生列(更小更干净,且兼容尚未更新的旧 node)。
//
// 用 information_schema 动态发现而非硬编码列表:schema 后续在任何表新增生成列时自动覆盖,
// 杜绝"漏改一处又撞 3105"的回归(0080/0082 已在 8 张被迁表上加了 10 个生成列即是前车之鉴)。
// GENERATION_EXPRESSION 对普通列恒为空串、对生成列为表达式文本,是判定生成列的可靠跨版本依据。
// 返回 map[表名]map[列名]bool;无生成列时返回空 map,调用方按"跳过空集"语义安全降级。
func loadGeneratedColumns(q rowQuerier) (map[string]map[string]bool, error) {
	rows, err := q.Query(
		"SELECT `TABLE_NAME`, `COLUMN_NAME` FROM `information_schema`.`COLUMNS` " +
			"WHERE `TABLE_SCHEMA` = DATABASE() AND `GENERATION_EXPRESSION` <> ''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			return nil, err
		}
		if out[table] == nil {
			out[table] = map[string]bool{}
		}
		out[table][col] = true
	}
	return out, rows.Err()
}

// buildInClause 把一组 id 拼成 "(?,?,...)" + 对应 args。空集合返回 ("", nil),调用方据此跳过。
func buildInClause(ids []any) (string, []any) {
	if len(ids) == 0 {
		return "", nil
	}
	ph := make([]string, len(ids))
	for i := range ids {
		ph[i] = "?"
	}
	return "(" + strings.Join(ph, ",") + ")", ids
}

// int64sToAny 把 []int64 转 []any(给 buildInClause 用)。
func int64sToAny(ids []int64) []any {
	out := make([]any, len(ids))
	for i, v := range ids {
		out[i] = v
	}
	return out
}

// toInt64 尽力把扫出来的值(int64/[]byte/string/float64)转成 int64;失败返回 0,false。
// 用于读 PK / 外键现值。
func toInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case float64:
		return int64(x), true
	case []byte:
		n, err := strconv.ParseInt(strings.TrimSpace(string(x)), 10, 64)
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

// toStr 尽力把值转成字符串(密文列读取用)。nil→"".
func toStr(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(x)
	case string:
		return x
	default:
		return ""
	}
}
