package handlers

import (
	"fmt"
	"reflect"
	"testing"
)

func TestFocusKeywordsFromSources(t *testing.T) {
	tests := []struct {
		name     string
		explicit []string
		expanded []string
		index    int
		want     []string
	}{
		{
			name:     "custom keyword takes priority",
			explicit: []string{"一次性自定义词"},
			expanded: []string{"矩阵词一", "矩阵词二"},
			index:    1,
			want:     []string{"一次性自定义词"},
		},
		{
			name:     "legacy matrix keyword is selected",
			expanded: []string{"矩阵词一", "矩阵词二"},
			index:    1,
			want:     []string{"矩阵词二"},
		},
		{
			name:     "missing keyword sources stay empty",
			explicit: []string{"  "},
			expanded: []string{"", "  "},
			want:     nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := focusKeywordsFromSources(tt.explicit, tt.expanded, tt.index)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("focusKeywordsFromSources() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestResolveFocusKeywordAcceptsCustomKeywordWithoutMatrixService(t *testing.T) {
	h := &ArticleHandler{}
	want := []string{"一次性自定义词"}
	got := h.resolveFocusKeyword(1, 0, "random", want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveFocusKeyword() = %#v, want %#v", got, want)
	}
}

func TestFocusKeywordsFromSourcesCanSelectBeyondFormerExpandLimit(t *testing.T) {
	words := make([]string, 401)
	for i := range words {
		words[i] = fmt.Sprintf("keyword-%03d", i)
	}
	if got, want := focusKeywordsFromSources(nil, words, 350), []string{"keyword-350"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("focusKeywordsFromSources() = %#v, want %#v", got, want)
	}
	if got, want := focusKeywordsFromSources(nil, words, len(words)+350), []string{"keyword-350"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("wrapped focusKeywordsFromSources() = %#v, want %#v", got, want)
	}
}
