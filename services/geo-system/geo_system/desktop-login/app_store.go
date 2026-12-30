//go:build !bindings

package main

import "github.com/yuanxujie/geo-system/desktop-login/internal/securestore"

func newAppSecureStore() (securestore.Store, error) {
	return securestore.New()
}
