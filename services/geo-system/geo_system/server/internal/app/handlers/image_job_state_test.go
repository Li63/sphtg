package handlers

import (
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/imagejob"
)

func TestArticleImageStateNameKeepsTerminalFailureVisible(t *testing.T) {
	tests := []struct {
		state imagejob.ArticleImageState
		want  string
	}{
		{imagejob.ArticleImageState{Pending: 1, Failed: 2, Total: 3}, "generating"},
		{imagejob.ArticleImageState{Pending: 0, Failed: 2, Total: 2}, "failed"},
		{imagejob.ArticleImageState{Total: 2}, "ready"},
		{imagejob.ArticleImageState{}, "none"},
	}
	for _, tt := range tests {
		if got := articleImageStateName(tt.state); got != tt.want {
			t.Fatalf("state %+v => %q, want %q", tt.state, got, tt.want)
		}
	}
}
