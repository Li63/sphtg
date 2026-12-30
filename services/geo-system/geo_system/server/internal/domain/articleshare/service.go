package articleshare

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	MaxBatch   = 200
	DefaultTTL = 7 * 24 * time.Hour
)

var (
	ErrInvalidIDs = errors.New("article_ids must contain 1 to 200 unique ids")
	ErrNotFound   = errors.New("one or more articles not found")
	ErrGone       = errors.New("share link expired or revoked")
)

type Share struct {
	ID          int64     `gorm:"primaryKey"`
	TenantID    int64     `gorm:"not null"`
	ArticleID   int64     `gorm:"not null"`
	TokenHash   string    `gorm:"size:64;not null"`
	TokenCipher string    `gorm:"size:255;not null;default:''"`
	CreatedBy   int64     `gorm:"not null;default:0"`
	ExpiresAt   time.Time `gorm:"not null"`
	RevokedAt   *time.Time
	CreatedAt   time.Time
}

func (Share) TableName() string { return "article_shares" }

type Created struct {
	ArticleID int64     `json:"article_id"`
	Title     string    `json:"title"`
	Path      string    `json:"share_path"`
	ExpiresAt time.Time `json:"expires_at"`
	Available bool      `json:"available"`
}

type Service struct {
	db     *gorm.DB
	cipher *appcrypto.Cipher
	now    func() time.Time
}

func NewService(db *gorm.DB, cipher *appcrypto.Cipher) *Service {
	return &Service{db: db, cipher: cipher, now: time.Now}
}

func tokenAAD(articleID int64) []byte {
	return []byte("article-share:" + strconv.FormatInt(articleID, 10))
}

func validateIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 || len(ids) > MaxBatch {
		return nil, ErrInvalidIDs
	}
	seen := make(map[int64]struct{}, len(ids))
	out := append([]int64(nil), ids...)
	for _, id := range out {
		if id <= 0 {
			return nil, ErrInvalidIDs
		}
		if _, ok := seen[id]; ok {
			return nil, ErrInvalidIDs
		}
		seen[id] = struct{}{}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func newToken() (string, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(sum[:]), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Service) CreateBatch(tenantID, userID int64, ids []int64) ([]Created, error) {
	if tenantID <= 0 {
		return nil, ErrNotFound
	}
	sortedIDs, err := validateIDs(ids)
	if err != nil {
		return nil, err
	}
	var result []Created
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var articles []article.Article
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_id = ? AND id IN ?", tenantID, sortedIDs).
			Order("id ASC").Find(&articles).Error; err != nil {
			return err
		}
		if len(articles) != len(sortedIDs) {
			return ErrNotFound
		}
		now := s.now().UTC()
		expires := now.Add(DefaultTTL)
		if err := tx.Model(&Share{}).
			Where("tenant_id = ? AND article_id IN ? AND revoked_at IS NULL AND expires_at > ?", tenantID, sortedIDs, now).
			Update("revoked_at", now).Error; err != nil {
			return err
		}
		result = make([]Created, 0, len(articles))
		for _, art := range articles {
			token, tokenHash, err := newToken()
			if err != nil {
				return fmt.Errorf("generate token: %w", err)
			}
			tokenCipher, err := s.cipher.EncryptWithAAD([]byte(token), tokenAAD(art.ID))
			if err != nil {
				return fmt.Errorf("encrypt token: %w", err)
			}
			row := Share{TenantID: tenantID, ArticleID: art.ID, TokenHash: tokenHash, TokenCipher: tokenCipher, CreatedBy: userID, ExpiresAt: expires, CreatedAt: now}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			result = append(result, Created{
				ArticleID: art.ID,
				Title:     art.Title,
				Path:      "/article-share/" + token,
				ExpiresAt: expires,
				Available: true,
			})
		}
		return nil
	})
	return result, err
}

func (s *Service) ListActive(tenantID int64, ids []int64) ([]Created, error) {
	if tenantID <= 0 || len(ids) == 0 {
		return []Created{}, nil
	}
	sortedIDs, err := validateIDs(ids)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	type activeRow struct {
		ArticleID   int64
		Title       string
		TokenCipher string
		ExpiresAt   time.Time
	}
	var rows []activeRow
	if err := s.db.Table("article_shares AS shares").
		Select("shares.article_id, articles.title, shares.token_cipher, shares.expires_at").
		Joins("JOIN articles ON articles.id = shares.article_id AND articles.tenant_id = shares.tenant_id AND articles.deleted_at IS NULL").
		Where("shares.tenant_id = ? AND shares.article_id IN ? AND shares.revoked_at IS NULL AND shares.expires_at > ?", tenantID, sortedIDs, now).
		Order("shares.article_id ASC, shares.id DESC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	seen := make(map[int64]struct{}, len(rows))
	out := make([]Created, 0, len(rows))
	for _, row := range rows {
		if _, exists := seen[row.ArticleID]; exists {
			continue
		}
		seen[row.ArticleID] = struct{}{}
		item := Created{ArticleID: row.ArticleID, Title: row.Title, ExpiresAt: row.ExpiresAt}
		if row.TokenCipher != "" {
			if plain, err := s.cipher.DecryptWithAAD(row.TokenCipher, tokenAAD(row.ArticleID)); err == nil {
				item.Path = "/article-share/" + string(plain)
				item.Available = true
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *Service) Resolve(token string) (*article.Article, *Share, error) {
	if token == "" {
		return nil, nil, ErrGone
	}
	var share Share
	if err := s.db.Where("token_hash = ?", hashToken(token)).First(&share).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrGone
		}
		return nil, nil, err
	}
	if share.RevokedAt != nil || !share.ExpiresAt.After(s.now().UTC()) {
		return nil, nil, ErrGone
	}
	var art article.Article
	if err := s.db.Where("tenant_id = ? AND id = ?", share.TenantID, share.ArticleID).First(&art).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrGone
		}
		return nil, nil, err
	}
	return &art, &share, nil
}
