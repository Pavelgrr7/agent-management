// Package repository — доступ к PostgreSQL через pgxpool (без ORM).
// Все запросы параметризованы ($1, $2...), поэтому SQL-инъекции невозможны.
package repository

import (
	"context"
	_ "embed" // нужен для директивы //go:embed ниже
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound возвращается, когда запись не найдена (pgx.ErrNoRows / 0 строк).
// Сервисный слой превращает её в понятную клиенту ошибку 404.
var ErrNotFound = errors.New("record not found")

// schemaSQL — содержимое schema.sql, вшитое в бинарник при компиляции.
//
//go:embed schema.sql
var schemaSQL string

// Connect создаёт пул соединений и ждёт, пока база станет доступна.
// В docker compose Postgres может стартовать дольше приложения, поэтому
// делаем несколько попыток с паузой, а не падаем сразу.
func Connect(ctx context.Context, dsn string, log *slog.Logger) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		// Не оборачиваем err: в его тексте может оказаться DSN с паролем.
		return nil, errors.New("invalid database configuration")
	}
	cfg.MaxConns = 5 // одному пользователю больше не нужно

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}

	const attempts = 15
	for i := 1; ; i++ {
		pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = pool.Ping(pingCtx)
		cancel()
		if err == nil {
			return pool, nil
		}
		if i == attempts {
			pool.Close()
			return nil, fmt.Errorf("database is unreachable after %d attempts: %w", attempts, err)
		}
		log.Warn("database not ready, retrying", "attempt", i, "err", err)
		select {
		case <-ctx.Done():
			pool.Close()
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// Migrate создаёт таблицы, если их ещё нет.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	return nil
}
