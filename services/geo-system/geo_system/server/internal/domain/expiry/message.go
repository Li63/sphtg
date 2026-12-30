// Package expiry sends daily enterprise service reminders from the central platform.
package expiry

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

const markdownLimit = 4096

var beijing = time.FixedZone("UTC+8", 8*60*60)

func midnight(t time.Time) time.Time {
	y, m, d := t.In(beijing).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, beijing)
}

type enterprise struct {
	Name        string
	ExpiresUnix int64
}

func candidates(db *gorm.DB, now time.Time) ([]enterprise, error) {
	var rows []enterprise
	// service_expires_at is a MySQL TIMESTAMP. Compare instants without relying on
	// the server, MySQL session and Go driver sharing the same local time zone.
	end := midnight(now).AddDate(0, 0, 11)
	err := db.Model(&tenant.Organization{}).
		Select("name, UNIX_TIMESTAMP(service_expires_at) AS expires_unix").
		Where("org_type = 'enterprise' AND parent_agent_id = 0 AND status = 1").
		Where("migration_status <> 'migrated'").
		Where("service_expires_at > FROM_UNIXTIME(?) AND service_expires_at < FROM_UNIXTIME(?)", now.Unix(), end.Unix()).
		Order("service_expires_at, id").Find(&rows).Error
	return rows, err
}

// Tenant-controlled names must not create markdown links, mentions or new rows.
var neutralize = strings.NewReplacer(
	"<", "＜", ">", "＞", "[", "［", "]", "］", "*", "＊", "\x60", "｀", "@", "＠", "\\", "＼", "&", "＆",
)

func messages(now time.Time, rows []enterprise) ([]string, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	today := midnight(now)
	lines := make([]string, 0, len(rows))
	due := 0
	for _, row := range rows {
		expires := time.Unix(row.ExpiresUnix, 0).In(beijing)
		days := int(midnight(expires).Sub(today) / (24 * time.Hour))
		icon, label := "🟢", fmt.Sprintf("剩余 %d 天", days)
		switch {
		case days == 0:
			icon, label = "🔴", "**今日到期**"
			due++
		case days <= 3:
			icon = "🔴"
		case days <= 7:
			icon = "🟠"
		}
		name := neutralize.Replace(strings.Join(strings.Fields(row.Name), " "))
		lines = append(lines, fmt.Sprintf("%s **%s**\n%s 到期（%s）\n", icon, name, expires.Format("2006-01-02 15:04"), label))
	}
	title := "🔔 **企业服务期到期提醒**"
	summary := fmt.Sprintf("\n%s · 共 %d 家，今日到期 %d 家\n请及时跟进续费，避免服务中断。\n", today.Format("2006-01-02"), len(rows), due)
	body := strings.Join(lines, "")
	if len(title)+len(summary)+len(body) <= markdownLimit {
		return []string{title + summary + body}, nil
	}

	// Reserve enough bytes for the longest possible part label before splitting.
	budget := markdownLimit - len(title) - len(summary) - len(fmt.Sprintf("（%d/%d）", len(rows), len(rows)))
	var parts []string
	var chunk strings.Builder
	for _, line := range lines {
		if len(line) > budget {
			return nil, errors.New("单家企业的提醒超出消息长度上限")
		}
		if chunk.Len()+len(line) > budget {
			parts = append(parts, chunk.String())
			chunk.Reset()
		}
		chunk.WriteString(line)
	}
	parts = append(parts, chunk.String())
	for i, part := range parts {
		parts[i] = fmt.Sprintf("%s（%d/%d）%s%s", title, i+1, len(parts), summary, part)
	}
	return parts, nil
}
