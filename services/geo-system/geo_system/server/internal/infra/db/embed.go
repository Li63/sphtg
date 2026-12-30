package db

import "embed"

//go:embed migrations
var migrationsFS embed.FS

// MigrationsFS 暴露给 geoctl 复用同一份 embed。
func MigrationsFS() embed.FS { return migrationsFS }
