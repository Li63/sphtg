// 一次性运维工具:用 config 里的 jwt secret 铸一个 portal token,供本地真站发布联测调用 API。
// 用完即删,不进发布包。
package main

import (
	"fmt"
	"time"

	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

func main() {
	signer, err := jwt.New(
		"adc44d492950762302e9c0a5d704da67da294fd7572b306f8de391e7e1eb5aa637f79e267eb402c182b950263c656330",
		"geo-server",
	)
	if err != nil {
		panic(err)
	}
	tok, err := signer.Sign(2, 1, jwt.RoleOrgAdmin, 4*time.Hour)
	if err != nil {
		panic(err)
	}
	fmt.Print(tok)
}
