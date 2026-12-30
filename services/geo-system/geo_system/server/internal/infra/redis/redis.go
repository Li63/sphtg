// Package redis 封装 go-redis 客户端的初始化。
package redis

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"

	"github.com/yuanxujie/geo-system/internal/config"
)

// Open 用配置打开 Redis 客户端并做 ping 验证。
func Open(cfg config.RedisConfig) (*redis.Client, error) {
	c := redis.NewClient(&redis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Ping(ctx).Err(); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return c, nil
}

// CheckPersistence 尽力探测 Redis 是否开启持久化(AOF 或 RDB),返回 (是否持久化, 告警文案)。
//
// 背景:批量生成队列(geo:queue:generate)是普通 Redis List,Redis 若无持久化,重启 /
// maxmemory 逐出会丢未消费的 job。CONFIG GET 在部分托管 Redis 被禁用,探测不可用时
// 返回 (true, "") —— 宁可不报也不误报。
func CheckPersistence(c *redis.Client) (bool, string) {
	if c == nil {
		return true, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	aof, err1 := c.ConfigGet(ctx, "appendonly").Result()
	save, err2 := c.ConfigGet(ctx, "save").Result()
	if err1 != nil || err2 != nil {
		return true, "" // 探测不可用(CONFIG 被禁用等),不误报
	}

	// CONFIG GET 返回 [name, value] 形态。
	aofOn := len(aof) >= 2 && strings.EqualFold(strings.TrimSpace(fmt.Sprint(aof[1])), "yes")
	saveOn := len(save) >= 2 && strings.TrimSpace(fmt.Sprint(save[1])) != ""
	if aofOn || saveOn {
		return true, ""
	}
	return false, "Redis 未开启 AOF/RDB 持久化:重启或内存逐出会丢失未消费的批量生成任务,建议开启持久化"
}
