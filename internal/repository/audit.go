package repository

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"claude-mgmt/internal/model"
)

type AuditRepo struct {
	pool *pgxpool.Pool
}

func NewAuditRepo(pool *pgxpool.Pool) *AuditRepo {
	return &AuditRepo{pool: pool}
}

func (r *AuditRepo) Insert(ctx context.Context, sessionName, actionType, payload string) error {
	_, err := r.pool.Exec(ctx,
		`INSERT INTO command_audit_log (session_name, action_type, payload) VALUES ($1, $2, $3)`,
		sessionName, actionType, payload,
	)
	if err != nil {
		return fmt.Errorf("insert audit: %w", err)
	}
	return nil
}

func (r *AuditRepo) List(ctx context.Context, limit int) ([]model.AuditEntry, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, session_name, action_type, payload, created_at
		 FROM command_audit_log ORDER BY id DESC LIMIT $1`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list audit: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByName[model.AuditEntry])
	if err != nil {
		return nil, fmt.Errorf("scan audit: %w", err)
	}
	return items, nil
}
