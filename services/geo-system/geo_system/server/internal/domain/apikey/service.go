package apikey

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/user"
	"github.com/yuanxujie/geo-system/internal/pkg/jwt"
)

const (
	defaultTouchInterval = 60 * time.Second
	rawKeyRandomBytes    = 32
	maxClientIPLen       = 45
)

// Service manages enterprise portal API key lifecycle and authentication resolution.
type Service struct {
	db            *gorm.DB
	touchMu       sync.Mutex
	lastTouched   map[int64]time.Time
	touchInterval time.Duration
	now           func() time.Time
	syncTouch     bool
}

// NewService creates a new API key domain service.
func NewService(db *gorm.DB) *Service {
	return &Service{
		db:            db,
		lastTouched:   make(map[int64]time.Time),
		touchInterval: defaultTouchInterval,
		now:           time.Now,
	}
}

// Create validates input, binds the key to an active enterprise user in the tenant,
// inserts the hashed key record, and returns the view along with the one-time plaintext key.
func (s *Service) Create(ctx context.Context, in CreateInput) (*CreateResult, error) {
	name := strings.TrimSpace(in.Name)
	nameLen := utf8.RuneCountInString(name)
	if nameLen < 1 || nameLen > 100 {
		return nil, ErrInvalidName
	}

	bindUserID := in.BindUserID
	if bindUserID == 0 {
		bindUserID = in.CreatorID
	}

	var boundUser user.User
	if err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", bindUserID, in.TenantID).
		First(&boundUser).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInvalidBindUser
		}
		return nil, err
	}
	if boundUser.Status != 1 || !isAllowedPortalRole(boundUser.Role) {
		return nil, ErrInvalidBindUser
	}

	rawKey, prefix, hash, err := generateKey()
	if err != nil {
		return nil, err
	}

	row := APIKey{
		TenantID:  in.TenantID,
		UserID:    boundUser.ID,
		CreatedBy: in.CreatorID,
		Name:      name,
		KeyPrefix: prefix,
		KeyHash:   hash,
		Status:    StatusActive,
		ExpiresAt: in.ExpiresAt,
	}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return nil, err
	}

	return &CreateResult{
		Item:     buildView(row, &boundUser),
		PlainKey: rawKey,
	}, nil
}

// List returns all API keys belonging to the tenant ordered by id DESC,
// enriched with the bound user's display name, email, and role.
func (s *Service) List(ctx context.Context, tenantID int64) ([]APIKeyView, error) {
	var rows []APIKey
	if err := s.db.WithContext(ctx).
		Where("tenant_id = ?", tenantID).
		Order("id DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []APIKeyView{}, nil
	}

	userIDSet := make(map[int64]struct{}, len(rows))
	userIDs := make([]int64, 0, len(rows))
	for _, r := range rows {
		if _, exists := userIDSet[r.UserID]; !exists {
			userIDSet[r.UserID] = struct{}{}
			userIDs = append(userIDs, r.UserID)
		}
	}

	var users []user.User
	if err := s.db.WithContext(ctx).Unscoped().
		Select("id", "username", "display_name", "email", "role").
		Where("id IN ?", userIDs).
		Find(&users).Error; err != nil {
		return nil, err
	}
	userMap := make(map[int64]*user.User, len(users))
	for i := range users {
		u := users[i]
		userMap[u.ID] = &u
	}

	views := make([]APIKeyView, 0, len(rows))
	for _, r := range rows {
		views = append(views, buildView(r, userMap[r.UserID]))
	}
	return views, nil
}

// Revoke disables an API key scoped by tenant_id and records revoked_at.
func (s *Service) Revoke(ctx context.Context, tenantID, keyID int64) error {
	var row APIKey
	if err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", keyID, tenantID).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	if row.Status == StatusRevoked && row.RevokedAt != nil {
		return nil
	}

	now := s.now()
	return s.db.WithContext(ctx).
		Model(&APIKey{}).
		Where("id = ? AND tenant_id = ?", keyID, tenantID).
		Updates(map[string]any{
			"status":     StatusRevoked,
			"revoked_at": now,
		}).Error
}

// Resolve validates a raw API key, verifies key status/expiry and bound user status/role,
// and triggers a debounced update of last_used_at and last_used_ip.
func (s *Service) Resolve(ctx context.Context, rawKey, clientIP string) (*ResolvedKey, error) {
	if !strings.HasPrefix(rawKey, KeyPrefix) || len(rawKey) <= len(KeyPrefix) {
		return nil, ErrInvalidKey
	}

	hash := HashKey(rawKey)
	var row APIKey
	if err := s.db.WithContext(ctx).
		Where("key_hash = ?", hash).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInvalidKey
		}
		return nil, err
	}

	if row.Status != StatusActive || row.RevokedAt != nil {
		return nil, ErrKeyRevoked
	}
	if row.ExpiresAt != nil && !row.ExpiresAt.After(s.now()) {
		return nil, ErrKeyExpired
	}

	var boundUser user.User
	if err := s.db.WithContext(ctx).
		Select("id", "tenant_id", "role", "status").
		Where("id = ?", row.UserID).
		First(&boundUser).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserDisabled
		}
		return nil, err
	}
	if boundUser.TenantID != row.TenantID || boundUser.Status != 1 || !isAllowedPortalRole(boundUser.Role) {
		return nil, ErrUserDisabled
	}

	s.touchLastUsed(row.ID, clientIP)

	return &ResolvedKey{
		KeyID:    row.ID,
		UserID:   boundUser.ID,
		TenantID: row.TenantID,
		Role:     jwt.Role(boundUser.Role),
	}, nil
}

// HashKey returns the lowercase hex SHA-256 digest of rawKey.
func HashKey(rawKey string) string {
	sum := sha256.Sum256([]byte(rawKey))
	return hex.EncodeToString(sum[:])
}

func (s *Service) touchLastUsed(keyID int64, clientIP string) {
	now := s.now()
	s.touchMu.Lock()
	if prev, ok := s.lastTouched[keyID]; ok && now.Sub(prev) < s.touchInterval {
		s.touchMu.Unlock()
		return
	}
	s.lastTouched[keyID] = now
	s.touchMu.Unlock()

	ip := strings.TrimSpace(clientIP)
	if len(ip) > maxClientIPLen {
		ip = ip[:maxClientIPLen]
	}

	update := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.db.WithContext(ctx).
			Model(&APIKey{}).
			Where("id = ?", keyID).
			Updates(map[string]any{
				"last_used_at": now,
				"last_used_ip": ip,
			}).Error
	}

	if s.syncTouch {
		update()
		return
	}
	go update()
}

func generateKey() (rawKey, prefix, hash string, err error) {
	buf := make([]byte, rawKeyRandomBytes)
	if _, err = rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("generate api key entropy: %w", err)
	}
	rawKey = KeyPrefix + base64.RawURLEncoding.EncodeToString(buf)
	if len(rawKey) >= keyPrefixDisplayLen {
		prefix = rawKey[:keyPrefixDisplayLen]
	} else {
		prefix = rawKey
	}
	hash = HashKey(rawKey)
	return rawKey, prefix, hash, nil
}

func isAllowedPortalRole(role string) bool {
	switch jwt.Role(role) {
	case jwt.RoleOrgAdmin, jwt.RoleOrgUser:
		return true
	default:
		return false
	}
}

func buildView(row APIKey, u *user.User) APIKeyView {
	view := APIKeyView{APIKey: row}
	if u != nil {
		name := strings.TrimSpace(u.DisplayName)
		if name == "" {
			name = u.Username
		}
		view.UserName = name
		view.UserEmail = u.Email
		view.UserRole = u.Role
	}
	return view
}
