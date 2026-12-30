//go:build darwin

package securestore

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestDarwinKeychainPersistsAcrossStoreInstances(t *testing.T) {
	name := fmt.Sprintf("test-%d-%d", os.Getpid(), time.Now().UnixNano())
	first, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Delete(name) })
	if err := first.Put(name, []byte("non-production-test-value")); err != nil {
		t.Fatal(err)
	}
	second, err := New()
	if err != nil {
		t.Fatal(err)
	}
	got, err := second.Get(name)
	if err != nil || string(got) != "non-production-test-value" {
		t.Fatalf("Get=%q err=%v", got, err)
	}
	if err := second.Delete(name); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Get(name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete err=%v", err)
	}
}
