package apiprovider

import (
	"bytes"
	"testing"
	"time"
)

func TestInheritProviderUpdateFieldsPreservesCreatedAtAndSecrets(t *testing.T) {
	createdAt := time.Date(2025, time.January, 2, 3, 4, 5, 0, time.UTC)
	old := &Provider{
		CreatedAt:    createdAt,
		APIKeyCipher: "ciphertext",
		Extra:        []byte(`{"poll_timeout_sec":600}`),
	}
	next := &Provider{ID: 7}

	inheritProviderUpdateFields(next, old)

	if !next.CreatedAt.Equal(createdAt) || next.CreatedAt.IsZero() {
		t.Fatalf("created_at=%v want %v", next.CreatedAt, createdAt)
	}
	if next.APIKeyCipher != old.APIKeyCipher {
		t.Fatalf("api_key_cipher=%q want inherited value", next.APIKeyCipher)
	}
	if !bytes.Equal(next.Extra, old.Extra) {
		t.Fatalf("extra=%s want %s", next.Extra, old.Extra)
	}
}

func TestInheritProviderUpdateFieldsKeepsExplicitExtra(t *testing.T) {
	old := &Provider{Extra: []byte(`{"old":true}`)}
	next := &Provider{Extra: []byte(`{"new":true}`)}

	inheritProviderUpdateFields(next, old)

	if !bytes.Equal(next.Extra, []byte(`{"new":true}`)) {
		t.Fatalf("explicit extra was overwritten: %s", next.Extra)
	}
}

func TestDefaultProviderEnabledPreservesDisabledUpdate(t *testing.T) {
	updated := &Provider{ID: 7, Enabled: 0}
	defaultProviderEnabled(updated)
	if updated.Enabled != 0 {
		t.Fatalf("updated enabled=%d want 0", updated.Enabled)
	}

	created := &Provider{Enabled: 0}
	defaultProviderEnabled(created)
	if created.Enabled != 1 {
		t.Fatalf("created enabled=%d want default 1", created.Enabled)
	}
}
