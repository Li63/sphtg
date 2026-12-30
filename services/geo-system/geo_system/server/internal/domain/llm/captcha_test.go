package llm

import (
	"reflect"
	"testing"
)

func TestParseCaptchaCells(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		cellCount int
		want      []int
		wantOK    bool
	}{
		{"plain", `{"cells":[1,3,5]}`, 9, []int{1, 3, 5}, true},
		{"code fence + dedup", "```json\n{\"cells\":[2,2,9]}\n```", 9, []int{2, 9}, true},
		{"legit empty", `{"cells":[]}`, 9, []int{}, true},
		{"surrounding text", `模型判定:{"cells":[1,6]} 以上`, 9, []int{1, 6}, true},
		{"not json", `无法识别`, 9, nil, false},
		{"no cells key", `{"foo":1}`, 9, nil, false},
		{"null cells", `{"cells":null}`, 9, nil, false},
		{"range invalid", `{"cells":[0,10,4]}`, 9, nil, false},
		{"string cell", `{"cells":["1",2]}`, 9, nil, false},
		{"cells not array", `{"cells":1}`, 9, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := parseCaptchaCells(c.raw, c.cellCount)
			if ok != c.wantOK {
				t.Fatalf("ok=%v want %v", ok, c.wantOK)
			}
			if c.wantOK && !reflect.DeepEqual(got, c.want) {
				t.Fatalf("cells=%v want %v", got, c.want)
			}
		})
	}
}
