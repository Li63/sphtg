package imagejob

import (
	"reflect"
	"testing"
)

func TestFoldArticleImageStatesTreatsFinalizingAsPendingAndCancelledAsFailed(t *testing.T) {
	got := foldArticleImageStates([]articleImageStateRow{
		{RelatedID: 11, Status: string(StatusPending), Cnt: 1},
		{RelatedID: 11, Status: string(StatusFinalizing), Cnt: 2},
		{RelatedID: 11, Status: string(StatusCancelled), Cnt: 3},
		{RelatedID: 11, Status: string(StatusSucceeded), Cnt: 4},
		{RelatedID: 22, Status: string(StatusFailed), Cnt: 2},
	})
	want := map[int64]ArticleImageState{
		11: {Pending: 3, Failed: 3, Total: 10},
		22: {Failed: 2, Total: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("states=%+v, want %+v", got, want)
	}
}
