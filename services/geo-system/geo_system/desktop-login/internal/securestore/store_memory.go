package securestore

import (
	"fmt"
	"sync"
)

// memoryStore is intentionally non-persistent and is used only by tests and
// unsupported development platforms. Production Windows and macOS builds use
// OS-protected credential stores.
type memoryStore struct {
	mu   sync.RWMutex
	data map[string][]byte
}

func newMemoryStore() *memoryStore {
	return &memoryStore{data: make(map[string][]byte)}
}

// NewEphemeralForTesting returns an isolated store that never touches the
// user's real DPAPI or Keychain entries.
func NewEphemeralForTesting() Store {
	return newMemoryStore()
}

func (s *memoryStore) Get(name string) ([]byte, error) {
	if !validName(name) {
		return nil, fmt.Errorf("invalid secure value name")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.data[name]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *memoryStore) Put(name string, value []byte) error {
	if !validName(name) {
		return fmt.Errorf("invalid secure value name")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[name] = append([]byte(nil), value...)
	return nil
}

func (s *memoryStore) Delete(name string) error {
	if !validName(name) {
		return fmt.Errorf("invalid secure value name")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, name)
	return nil
}
