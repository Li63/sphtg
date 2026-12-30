package securestore

import (
	"errors"
	"testing"
)

func TestMemoryStoreCopiesAndDeletes(t *testing.T) {
	store := newMemoryStore()
	value := []byte("secret")
	if err := store.Put("refresh-token", value); err != nil {
		t.Fatal(err)
	}
	value[0] = 'X'
	got, err := store.Get("refresh-token")
	if err != nil || string(got) != "secret" {
		t.Fatalf("Get=%q err=%v", got, err)
	}
	got[0] = 'Y'
	again, _ := store.Get("refresh-token")
	if string(again) != "secret" {
		t.Fatalf("stored value mutated: %q", again)
	}
	if err := store.Delete("refresh-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("refresh-token"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete err=%v", err)
	}
}
