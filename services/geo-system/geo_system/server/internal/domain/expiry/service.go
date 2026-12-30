package expiry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/pkg/wecombot"
)

const (
	DailyCron = "30 10 * * *"
	// Only resume unattempted parts of an existing 10:30 snapshot.
	ResumeCron   = "35-59/5 10 * * *"
	partInterval = 3100 * time.Millisecond
)

type Service struct {
	db   *gorm.DB
	log  *zap.Logger
	send func(context.Context, string) error
	wait func(context.Context, time.Duration) error
}

func New(db *gorm.DB, log *zap.Logger, webhook string) (*Service, error) {
	webhook = strings.TrimSpace(webhook)
	if err := wecombot.ValidateURL(webhook); err != nil {
		return nil, err
	}
	client := wecombot.NewClient()
	return &Service{
		db: db, log: log, wait: sleep,
		send: func(ctx context.Context, body string) error {
			return wecombot.Post(ctx, client, webhook, "markdown", body)
		},
	}, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type part struct {
	ReminderDay string
	PartNo      int
	Content     string
	Status      string
}

func (part) TableName() string { return "enterprise_expiry_reminders" }

// Run freezes the whole ordered list before sending. A conflicting primary key
// rolls back the entire insert, even if the other server saw a different list.
func (s *Service) Run(ctx context.Context, now time.Time) error {
	db := s.db.WithContext(ctx)
	rows, err := candidates(db, now)
	if err != nil {
		return err
	}
	bodies, err := messages(now, rows)
	if err != nil || len(bodies) == 0 {
		return err
	}
	day := now.In(beijing).Format(time.DateOnly)
	parts := make([]part, len(bodies))
	for i, body := range bodies {
		parts[i] = part{ReminderDay: day, PartNo: i + 1, Content: body, Status: "pending"}
	}
	// 重复键在多实例下是正常竞争，避免 GORM 把包含整份客户清单的 INSERT 写入日志。
	err = db.Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		return tx.CreateInBatches(&parts, 100).Error
	})
	if err != nil {
		var conflict *mysql.MySQLError
		if errors.As(err, &conflict) && conflict.Number == 1062 {
			return nil
		}
		return err
	}
	return s.deliver(ctx, day, parts)
}

// Resume never rebuilds the list. Leave active senders alone, including during
// a rate-limit pause. Only pending parts can be claimed after a restart.
func (s *Service) Resume(ctx context.Context, now time.Time) error {
	day := now.In(beijing).Format(time.DateOnly)
	var pending []part
	db := s.db.WithContext(ctx)
	recent := db.Model(&part{}).Select("1").Where("reminder_day = ? AND updated_at > CURRENT_TIMESTAMP(3) - INTERVAL 2 MINUTE", day)
	err := db.Select("part_no, content").Where("reminder_day = ? AND status = 'pending'", day).
		Where("NOT EXISTS (?)", recent).Order("part_no").Find(&pending).Error
	if err != nil {
		return err
	}
	return s.deliver(ctx, day, pending)
}

func (s *Service) deliver(ctx context.Context, day string, parts []part) error {
	for i, p := range parts {
		if i > 0 {
			if err := s.wait(ctx, partInterval); err != nil {
				return err
			}
		}
		// Commit before the POST. A crash or lost receipt leaves an unknown part,
		// never a pending one. Concurrent recovery stops if another sender won.
		key := func(db *gorm.DB) *gorm.DB {
			return db.Model(&part{}).Where("reminder_day = ? AND part_no = ?", day, p.PartNo)
		}
		claim := key(s.db.WithContext(ctx)).Where("status = 'pending'").Updates(map[string]any{
			"status": "unknown", "attempts": 1, "content": "", "last_error": "待核查发送结果",
		})
		if claim.Error != nil || claim.RowsAffected == 0 {
			return claim.Error
		}
		sendErr := s.send(ctx, p.Content)
		if sendErr == wecombot.Rejection(-1) || sendErr == wecombot.Rejection(45009) {
			// One retry only after an explicit busy/rate-limit response.
			if s.wait(ctx, time.Minute) == nil {
				if err := key(s.db.WithContext(ctx)).Update("attempts", 2).Error; err != nil {
					return err
				}
				sendErr = s.send(ctx, p.Content)
			}
		}

		status, reason := "sent", ""
		if sendErr != nil {
			status, reason = "unknown", sendErr.Error()
			var rejection wecombot.Rejection
			if errors.As(sendErr, &rejection) {
				status = "failed"
			}
			s.log.Warn("enterprise expiry notification not confirmed", zap.String("day", day),
				zap.Int("part", p.PartNo), zap.String("status", status), zap.Error(sendErr))
		}
		// Even if the job deadline elapsed during POST, persist its receipt.
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err := key(s.db.WithContext(saveCtx)).Updates(map[string]any{"status": status, "last_error": reason}).Error
		cancel()
		if err != nil {
			return fmt.Errorf("save expiry notification result for part %d: %w", p.PartNo, err)
		}
	}
	return nil
}

// Register leaves reminders disabled when the central service has no webhook.
func Register(add func(string, string, func()), db *gorm.DB, log *zap.Logger, webhook string) {
	if strings.TrimSpace(webhook) == "" {
		return
	}
	s, err := New(db, log, webhook)
	if err != nil {
		log.Error("enterprise expiry reminders disabled", zap.Error(err))
		return
	}
	schedule := func(name, spec string, run func(context.Context, time.Time) error) {
		add(name, spec, func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
			defer cancel()
			if err := run(ctx, time.Now()); err != nil {
				log.Error("enterprise expiry job failed", zap.String("job", name), zap.Error(err))
			}
		})
	}
	schedule("enterprise-expiry", DailyCron, s.Run)
	schedule("enterprise-expiry-resume", ResumeCron, s.Resume)
}
