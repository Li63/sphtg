package selfmedia

import "testing"

func TestHasUnresolvedInlinePlaceholder(t *testing.T) {
	tests := []struct {
		name     string
		contents []string
		want     bool
	}{
		{name: "none", contents: []string{"正文", "![图](/uploads/a.jpg)"}, want: false},
		{name: "content", contents: []string{"![图](inline://1)", ""}, want: true},
		{name: "content md", contents: []string{"正文", "<img src=\"inline://2\">"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasUnresolvedInlinePlaceholder(tt.contents...); got != tt.want {
				t.Fatalf("hasUnresolvedInlinePlaceholder() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFailedImageAfterPlaceholderCleanupCanPublishButPlatformImageRulesRemain(t *testing.T) {
	title, content := "合格标题", "正文生成成功，配图任务已经失败并清除了占位符。"
	if hasUnresolvedInlinePlaceholder(content) {
		t.Fatal("clean body must not be blocked as an unfinished image")
	}

	permissive := Spec{TitleMin: 2, ContentMin: 2}
	if reasons := permissive.Validate(title, content, "", false); len(reasons) != 0 {
		t.Fatalf("failed optional image should not block publishing: %v", reasons)
	}

	requiresImage := Spec{TitleMin: 2, ContentMin: 2, CoverRequired: true}
	if reasons := requiresImage.Validate(title, content, "", false); len(reasons) == 0 {
		t.Fatal("platform-specific required-image rule must still block")
	}
}
