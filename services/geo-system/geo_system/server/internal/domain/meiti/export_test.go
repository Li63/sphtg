package meiti

import (
	"errors"
	"reflect"
	"testing"
)

func TestUniquePositiveIDs(t *testing.T) {
	got := uniquePositiveIDs([]int64{3, 0, 2, 3, -1, 2, 8})
	want := []int64{3, 2, 8}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("去重结果错误:got=%v want=%v", got, want)
	}
}

func TestPublishedOrdersByIDsRejectsEmptyAndInvalidIDs(t *testing.T) {
	svc := &Service{}
	for _, ids := range [][]int64{nil, {}, {1, 0}} {
		if _, err := svc.PublishedOrdersByIDs(1, ids); !errors.Is(err, ErrInvalidPublishedOrderSelection) {
			t.Fatalf("ids=%v 应返回无效选择,实际 %v", ids, err)
		}
	}
}
