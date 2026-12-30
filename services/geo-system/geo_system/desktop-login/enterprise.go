package main

import (
	"fmt"
	"net/url"

	"github.com/yuanxujie/geo-system/desktop-login/internal/origin"
)

// compiledEnterpriseOrigin is fixed by the product build. It is deliberately
// not configurable by desktop users. Private deployments may replace it with
// -ldflags "-X main.compiledEnterpriseOrigin=https://enterprise.example.com".
var compiledEnterpriseOrigin = "https://geo.shanxiqilaike.com"

func enterpriseBase() (*url.URL, error) {
	base, err := origin.Parse(compiledEnterpriseOrigin)
	if err != nil {
		return nil, fmt.Errorf("客户端内置企业地址无效: %w", err)
	}
	return base, nil
}

func portalLoginURL(base *url.URL) string {
	if base == nil {
		return ""
	}
	return base.ResolveReference(&url.URL{Path: "/portal/login"}).String()
}
