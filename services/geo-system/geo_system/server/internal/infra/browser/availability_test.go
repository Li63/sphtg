package browser

import (
	"testing"
	"time"
)

func TestAvailableDoesNotWaitForBrowserOperations(t *testing.T) {
	m := &Manager{}
	m.mu.Lock()
	defer m.mu.Unlock()

	result := make(chan bool, 1)
	go func() { result <- m.Available() }()
	select {
	case available := <-result:
		if !available {
			t.Fatal("new manager should be available")
		}
	case <-time.After(time.Second):
		t.Fatal("availability check waited for browser operation lock")
	}

	m.closed.Store(true)
	if m.Available() {
		t.Fatal("closed manager reported available")
	}
}
