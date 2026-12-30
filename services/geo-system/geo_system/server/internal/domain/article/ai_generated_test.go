package article

import "testing"

func TestArticleAfterFindPreservesStoredAIGenerated(t *testing.T) {
	tests := []struct {
		name string
		art  Article
		want bool
	}{
		{
			name: "new ai generated article defaults to manual display",
			art: Article{
				ModelSnapshot: "gpt-4o",
				AIGenerated:   false,
				ContentMD:     "测试正文",
			},
			want: false,
		},
		{
			name: "legacy backfilled ai article keeps true",
			art: Article{
				ModelSnapshot: "gpt-4o",
				AIGenerated:   true,
				ContentMD:     "历史正文",
			},
			want: true,
		},
		{
			name: "manual article keeps false",
			art: Article{
				ModelSnapshot: "",
				AIGenerated:   false,
				ContentMD:     "手动正文",
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := tt.art
			if err := a.AfterFind(nil); err != nil {
				t.Fatalf("AfterFind() error = %v", err)
			}
			if a.AIGenerated != tt.want {
				t.Fatalf("AIGenerated = %v, want %v", a.AIGenerated, tt.want)
			}
		})
	}
}
