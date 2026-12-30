package selfmedia

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

func TestValidateWeixinMPPublishResult(t *testing.T) {
	tests := []struct {
		name   string
		result platform.PublishResult
		wantOK bool
	}{
		{
			name: "real permanent link and id",
			result: platform.PublishResult{
				URL:            "https://mp.weixin.qq.com/s/opaque-slug",
				PlatformPostID: "opaque-slug",
			},
			wantOK: true,
		},
		{
			name: "validated permanent link is enough when id is a placeholder",
			result: platform.PublishResult{
				URL:            "https://mp.weixin.qq.com/s/opaque-slug",
				PlatformPostID: "published",
			},
			wantOK: true,
		},
		{
			name: "stable id is enough without permanent link",
			result: platform.PublishResult{
				PlatformPostID: "opaque-slug",
			},
			wantOK: true,
		},
		{
			name: "content manager link is not a public article",
			result: platform.PublishResult{
				URL:            "https://mp.weixin.qq.com/cgi-bin/appmsgpublish?action=list",
				PlatformPostID: "published",
			},
		},
		{
			name: "foreign host is rejected",
			result: platform.PublishResult{
				URL:            "https://example.com/s/opaque-slug",
				PlatformPostID: "published",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, ok := validatedPublishSuccessEvidence("weixin_mp", tt.result)
			if ok != tt.wantOK {
				t.Fatalf("success evidence accepted=%v, want %v", ok, tt.wantOK)
			}
		})
	}
}
