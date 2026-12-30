package auth

import (
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/yuanxujie/geo-system/desktop-login/internal/securestore"
)

const refreshStateName = "device-refresh-session"

type PersistedRefresh struct {
	Origin           string    `json:"origin"`
	DeviceID         string    `json:"device_id"`
	RefreshToken     string    `json:"refresh_token"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
}

type MemoryState struct {
	mu          sync.RWMutex
	accessToken string
	expiresAt   time.Time
	user        User
	deviceID    string
}

type User struct {
	ID          int64  `json:"id"`
	TenantID    int64  `json:"tenant_id"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	DisplayName string `json:"display_name"`
}

func (s *MemoryState) Set(token string, expiresAt time.Time, user User, deviceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accessToken = token
	s.expiresAt = expiresAt
	s.user = user
	s.deviceID = deviceID
}

func (s *MemoryState) AccessToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.accessToken == "" || (!s.expiresAt.IsZero() && time.Now().After(s.expiresAt)) {
		return ""
	}
	return s.accessToken
}

func (s *MemoryState) Snapshot() (User, string, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.user, s.deviceID, s.expiresAt
}

func (s *MemoryState) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accessToken = ""
	s.expiresAt = time.Time{}
	s.user = User{}
	s.deviceID = ""
}

func SaveRefresh(store securestore.Store, state PersistedRefresh) error {
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return store.Put(refreshStateName, encoded)
}

func LoadRefresh(store securestore.Store) (PersistedRefresh, error) {
	encoded, err := store.Get(refreshStateName)
	if err != nil {
		return PersistedRefresh{}, err
	}
	var state PersistedRefresh
	if err := json.Unmarshal(encoded, &state); err != nil {
		return PersistedRefresh{}, err
	}
	if state.DeviceID == "" || state.RefreshToken == "" || state.Origin == "" {
		return PersistedRefresh{}, errors.New("stored refresh session is incomplete")
	}
	if !state.RefreshExpiresAt.IsZero() && time.Now().After(state.RefreshExpiresAt) {
		return PersistedRefresh{}, errors.New("stored refresh session expired")
	}
	return state, nil
}

func DeleteRefresh(store securestore.Store) error {
	return store.Delete(refreshStateName)
}
