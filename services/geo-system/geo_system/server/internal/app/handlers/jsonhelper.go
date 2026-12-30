// jsonhelper.go 共享给 handlers 包的小 JSON 辅助。
package handlers

import "encoding/json"

// marshalTags 把任意 JSON 兼容值序列化成 json.RawMessage,失败返回 nil。
// 用于 handler 接到 any 类型的 JSON 字段后落库前的统一处理。
func marshalTags(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
