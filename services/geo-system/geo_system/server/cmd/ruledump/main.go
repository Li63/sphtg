// ruledump 一次性把某平台的内建测评规则(rule.BuiltinRules)序列化成 JSON 打印,
// 用于本地给 Python metric devtest 喂规则(Python 不读 DB)。纯只读,不连 DB。
//
//	go run ./cmd/ruledump -platform doubao > rule-doubao.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
)

func main() {
	platform := flag.String("platform", "", "doubao/deepseek/qianwen/tencent_yuanbao/kimi/wenxin")
	flag.Parse()
	rules := rule.BuiltinRules()
	for i := range rules {
		if rules[i].PlatformCode == *platform {
			b, err := json.MarshalIndent(rules[i], "", "  ")
			if err != nil {
				fmt.Fprintln(os.Stderr, "marshal err:", err)
				os.Exit(1)
			}
			os.Stdout.Write(b)
			return
		}
	}
	fmt.Fprintf(os.Stderr, "platform %q not found in builtin rules\n", *platform)
	os.Exit(2)
}
