package articleshare

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestValidateIDs(t *testing.T) {
	got, err := validateIDs([]int64{9, 2, 5})
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != 2 || got[1] != 5 || got[2] != 9 {
		t.Fatalf("ids not sorted: %v", got)
	}
	for _, ids := range [][]int64{nil, {1, 1}, {0}, {-1}} {
		if _, err := validateIDs(ids); !errors.Is(err, ErrInvalidIDs) {
			t.Fatalf("validateIDs(%v) error = %v", ids, err)
		}
	}
	tooMany := make([]int64, MaxBatch+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	if _, err := validateIDs(tooMany); !errors.Is(err, ErrInvalidIDs) {
		t.Fatalf("too many ids error = %v", err)
	}
}

func TestTokenIsOpaqueAndHashStable(t *testing.T) {
	token, hash, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(token) < 40 || strings.ContainsAny(token, "+/=") {
		t.Fatalf("token is not URL-safe: %q", token)
	}
	if got := hashToken(token); got != hash || len(hash) != 64 {
		t.Fatalf("hash mismatch: %q != %q", got, hash)
	}
	if DefaultTTL != 7*24*time.Hour {
		t.Fatalf("DefaultTTL = %s", DefaultTTL)
	}
}
