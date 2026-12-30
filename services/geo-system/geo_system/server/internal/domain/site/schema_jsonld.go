package site

import (
	"encoding/json"
	"errors"
	"strings"
)

// MaxSchemaJSONLDBytes 单页结构化数据大小上限(防超大 JSON 拖慢渲染/塞爆列)。
const MaxSchemaJSONLDBytes = 50 * 1024

// ValidateSchemaJSONLD 校验 schema.org JSON-LD:
//   - 空(含纯空白)→ 合法,表示"清除/无结构化数据",由调用方落 NULL;
//   - 非空必须是合法 JSON 的【对象】或【对象数组】,且(每个)根对象带 @context;
//   - 大小不超过上限。
//
// 只做"结构合法性"校验,不做 schema.org 全字段语义校验(那需要整套 vocabulary,过重)。
// 注入安全(<script> 闭合/转义)由渲染层 canonicalize 时统一 Go json.Marshal 转义 < > & 兜底。
func ValidateSchemaJSONLD(raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > MaxSchemaJSONLDBytes {
		return errors.New("结构化数据过大(上限 50KB)")
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return errors.New("结构化数据不是合法 JSON")
	}
	switch root := v.(type) {
	case map[string]any:
		if !schemaHasContext(root) {
			return errors.New(`结构化数据缺少 @context(应为 "https://schema.org")`)
		}
	case []any:
		if len(root) == 0 {
			return errors.New("结构化数据数组为空")
		}
		for _, it := range root {
			obj, ok := it.(map[string]any)
			if !ok || !schemaHasContext(obj) {
				return errors.New("结构化数据数组每一项都应是带 @context 的对象")
			}
		}
	default:
		return errors.New("结构化数据应为 JSON 对象或对象数组")
	}
	return nil
}

func schemaHasContext(m map[string]any) bool {
	_, ok := m["@context"]
	return ok
}

// schemaUpdateBytes 把 UpdatePage 收到的 schema_jsonld 值(经 gin 反序列化后可能是 string /
// []byte / json.RawMessage / map / slice)统一取成原始字节,供 ValidateSchemaJSONLD 校验。
func schemaUpdateBytes(v any) []byte {
	switch x := v.(type) {
	case nil:
		return nil
	case []byte:
		return x
	case json.RawMessage:
		return []byte(x)
	case string:
		return []byte(x)
	default:
		b, _ := json.Marshal(x)
		return b
	}
}
