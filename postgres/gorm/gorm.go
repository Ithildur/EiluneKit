// Package gorm provides GORM helpers for Postgres.
// Package gorm 提供 Postgres 的 GORM 辅助函数。
package gorm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/EiluneKit/contextutil"
	pgdsn "github.com/Ithildur/EiluneKit/postgres/internal/dsn"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const defaultPingTimeout = 5 * time.Second

// Config configures Connect.
// Config 配置 Connect。
type Config struct {
	Host                 string
	Port                 int
	User                 string
	Password             string
	Database             string
	SSLMode              string
	MaxOpenConns         int
	MaxIdleConns         int
	ConnMaxLifetime      time.Duration
	PreferSimpleProtocol bool
	// Logger overrides the default logger, which omits SQL parameter values.
	// Logger 覆盖默认日志器；默认日志器不输出 SQL 参数值。
	Logger logger.Interface
}

// BuildDSN returns the Postgres DSN for cfg.
// BuildDSN 返回 cfg 的 Postgres DSN。
func BuildDSN(cfg Config) (string, error) {
	return pgdsn.Build(pgdsn.Config{
		Host:     cfg.Host,
		Port:     cfg.Port,
		User:     cfg.User,
		Password: cfg.Password,
		Database: cfg.Database,
		SSLMode:  cfg.SSLMode,
	})
}

// Connect opens and verifies a Postgres-backed GORM DB.
// Call Connect(ctx, Config{...}).
// Connect 打开并验证基于 Postgres 的 GORM DB。
// 调用 Connect(ctx, Config{...})。
//
// Example / 示例:
//
//	db, _ := gorm.Connect(ctx, gorm.Config{Host: "localhost", Port: 5432, User: "app", Database: "db"})
func Connect(ctx context.Context, cfg Config) (*gorm.DB, error) {
	ctx = contextutil.Require(ctx)
	dsn, err := BuildDSN(cfg)
	if err != nil {
		return nil, err
	}

	if cfg.Logger == nil {
		cfg.Logger = parameterizedLogger{logger.Default}
	}

	db, err := gorm.Open(postgres.New(postgres.Config{
		DSN:                  dsn,
		PreferSimpleProtocol: cfg.PreferSimpleProtocol,
	}), &gorm.Config{DisableAutomaticPing: true, Logger: cfg.Logger})
	if err != nil {
		return nil, fmt.Errorf("open gorm postgres: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("extract sql.DB: %w", err)
	}

	if cfg.MaxOpenConns > 0 {
		sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	}
	if cfg.MaxIdleConns > 0 {
		sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	}
	if cfg.ConnMaxLifetime > 0 {
		sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	}

	if err := ping(ctx, sqlDB); err != nil {
		return nil, errors.Join(err, sqlDB.Close())
	}

	return db, nil
}

// Ping checks connectivity through db.DB().
// Ping 通过 db.DB() 检查连通性。
func Ping(ctx context.Context, db *gorm.DB) error {
	ctx = contextutil.Require(ctx)
	if db == nil {
		return fmt.Errorf("gorm db is nil")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("extract sql.DB: %w", err)
	}

	return ping(ctx, sqlDB)
}

func ping(ctx context.Context, db *sql.DB) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultPingTimeout)
		defer cancel()
	}
	return db.PingContext(ctx)
}
