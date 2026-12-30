package imagejob

import (
	"reflect"
	"testing"
)

// TestAbsolutizeImageRefs 覆盖「封面经常失败」根因修复:相对 Logo 路径必须被站点根补全或丢弃,
// 绝不把抓不到的相对路径塞给外部生图服务。
func TestAbsolutizeImageRefs(t *testing.T) {
	cases := []struct {
		name     string
		refs     []string
		siteBase string
		want     []string
	}{
		{
			name:     "相对路径用站点根补全",
			refs:     []string{"/uploads/branding/1/202606/abc.png"},
			siteBase: "https://geo.example.com",
			want:     []string{"https://geo.example.com/uploads/branding/1/202606/abc.png"},
		},
		{
			name:     "站点根带尾斜杠也只拼一个斜杠",
			refs:     []string{"/uploads/x.png"},
			siteBase: "https://geo.example.com/",
			want:     []string{"https://geo.example.com/uploads/x.png"},
		},
		{
			name:     "已是绝对 https 原样保留",
			refs:     []string{"https://cdn.duomi.com/y.png"},
			siteBase: "https://geo.example.com",
			want:     []string{"https://cdn.duomi.com/y.png"},
		},
		{
			name:     "站点根为空时丢弃相对路径而非传给外部服务",
			refs:     []string{"/uploads/logo.png"},
			siteBase: "",
			want:     []string{},
		},
		{
			name:     "空串与无法绝对化的怪 URL 一律丢弃",
			refs:     []string{"", "  ", "data:image/png;base64,xxx", "logo.png"},
			siteBase: "https://geo.example.com",
			want:     []string{},
		},
		{
			name:     "混合:保留绝对、补全相对、丢弃空与怪",
			refs:     []string{"https://a.com/1.png", "/uploads/2.png", "", "ftp://x/3.png"},
			siteBase: "https://geo.example.com",
			want:     []string{"https://a.com/1.png", "https://geo.example.com/uploads/2.png"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := absolutizeImageRefs(c.refs, c.siteBase)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("absolutizeImageRefs(%v, %q) = %v, want %v", c.refs, c.siteBase, got, c.want)
			}
		})
	}
}
