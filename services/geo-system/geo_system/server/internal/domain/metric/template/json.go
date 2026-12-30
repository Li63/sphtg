package template

import "encoding/json"

// jsonMarshalImpl 把 marshal 集中起来便于将来插入 hooks(比如 sort key 等)。
func jsonMarshalImpl(v any) ([]byte, error) {
	return json.Marshal(v)
}
