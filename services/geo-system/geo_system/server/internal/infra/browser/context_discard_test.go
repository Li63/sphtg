package browser

import (
	"strings"
	"testing"

	"github.com/go-rod/rod"
)

func TestDiscardAllAccountContextsOnlyRemovesTargetAccount(t *testing.T) {
	m := New(Options{})
	m.contexts[contextKey("proxy-a", 7)] = rod.New()
	m.contexts[contextKey("proxy-b", 7)] = rod.New()
	m.contexts[contextKey("proxy-a", 8)] = rod.New()

	// The disconnected rod clients may report a close error; map eviction is
	// the contract under test and must happen before any CDP disposal attempt.
	_ = m.DiscardAllAccountContexts(7)
	if _, ok := m.contexts[contextKey("proxy-a", 7)]; ok {
		t.Fatal("target account context on proxy-a was retained")
	}
	if _, ok := m.contexts[contextKey("proxy-b", 7)]; ok {
		t.Fatal("target account context on proxy-b was retained")
	}
	if _, ok := m.contexts[contextKey("proxy-a", 8)]; !ok {
		t.Fatal("another account sharing the proxy was removed")
	}
}

func TestMetricContextIdentityUsesProcessKeyedCredentialDigest(t *testing.T) {
	m := New(Options{})
	material := []byte(`{"cookies":[{"name":"sid","value":"credential-secret"}]}`)
	key1 := m.metricContextMapKey("proxy-a", 7, material, "normal")
	key2 := m.metricContextMapKey("proxy-a", 7, append([]byte(nil), material...), "normal")
	changed := m.metricContextMapKey("proxy-a", 7, []byte(`{"cookies":[{"name":"sid","value":"changed"}]}`), "normal")
	otherScope := m.metricContextMapKey("proxy-a", 7, material, "manual-candidate:3")
	if key1 != key2 {
		t.Fatalf("same credential identity did not reuse key: %q != %q", key1, key2)
	}
	if key1 == changed {
		t.Fatal("changed credential reused the same metric context key")
	}
	if key1 == otherScope {
		t.Fatal("manual candidate scope reused the normal credential context key")
	}
	if strings.Contains(key1, "credential-secret") || strings.Contains(key1, "normal") {
		t.Fatalf("raw credential material or scope leaked into context key: %q", key1)
	}

	otherProcessKey := New(Options{}).metricContextMapKey("proxy-a", 7, material, "normal")
	if key1 == otherProcessKey {
		t.Fatal("independent manager unexpectedly reused the process-random HMAC identity")
	}
}

func TestDiscardAccountContextRemovesAllMetricCredentialVariantsForProxy(t *testing.T) {
	m := New(Options{})
	legacy := contextKey("proxy-a", 7)
	metricOld := m.metricContextMapKey("proxy-a", 7, []byte("old"), "")
	metricNew := m.metricContextMapKey("proxy-a", 7, []byte("new"), "")
	metricOtherProxy := m.metricContextMapKey("proxy-b", 7, []byte("new"), "")
	metricOtherAccount := m.metricContextMapKey("proxy-a", 8, []byte("new"), "")
	for _, key := range []string{legacy, metricOld, metricNew, metricOtherProxy, metricOtherAccount} {
		m.contexts[key] = rod.New()
	}

	_ = m.DiscardAccountContext(7, "proxy-a")
	for _, key := range []string{legacy, metricOld, metricNew} {
		if _, ok := m.contexts[key]; ok {
			t.Fatalf("target account/proxy credential variant retained: %q", key)
		}
	}
	for _, key := range []string{metricOtherProxy, metricOtherAccount} {
		if _, ok := m.contexts[key]; !ok {
			t.Fatalf("unrelated metric context removed: %q", key)
		}
	}

	_ = m.DiscardAllAccountContexts(7)
	if _, ok := m.contexts[metricOtherProxy]; ok {
		t.Fatal("DiscardAllAccountContexts retained another proxy digest variant")
	}
	if _, ok := m.contexts[metricOtherAccount]; !ok {
		t.Fatal("DiscardAllAccountContexts removed another account")
	}
}

func TestDiscardManualMetricContextPreservesActiveAsk(t *testing.T) {
	m := New(Options{})
	const accountID int64 = 42
	material := []byte("same saved login")
	askKey := m.metricContextMapKey("proxy-a", accountID, material, "")
	manualKey := m.metricContextMapKey("proxy-a", accountID, material, "manual-session:71")
	m.contexts[askKey] = rod.New()
	m.contexts[manualKey] = rod.New()

	// Closing the separate operator window must never dispose the context
	// currently used by a Go-engine query, even with the same credentials.
	_ = m.DiscardMetricContext(accountID, "proxy-a", material, "manual-session:71")
	if _, ok := m.contexts[manualKey]; ok {
		t.Fatal("manual browser context was retained")
	}
	if _, ok := m.contexts[askKey]; !ok {
		t.Fatal("in-flight Ask context was removed")
	}
}
