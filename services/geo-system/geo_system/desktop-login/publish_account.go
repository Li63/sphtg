package main

import (
	"github.com/yuanxujie/geo-system/desktop-login/internal/api"
	"github.com/yuanxujie/geo-system/desktop-login/internal/sidecar"
)

// publishAccountFromTask forwards the server-bound platform subject to the
// sidecar unchanged. Display names are not a stable account identity.
func publishAccountFromTask(account api.PublishTaskAccount) sidecar.PublishAccount {
	return sidecar.PublishAccount{
		ID:                  account.ID,
		TenantID:            account.TenantID,
		PlatformCode:        account.PlatformCode,
		AccountName:         account.AccountName,
		LoginName:           account.LoginName,
		PlatformSubjectHash: account.PlatformSubjectHash,
		Cookies:             sidecar.BundleFromAPI(account.Cookies),
		ExtraConfig:         account.ExtraConfig,
		SensitiveConfig:     account.SensitiveConfig,
	}
}
