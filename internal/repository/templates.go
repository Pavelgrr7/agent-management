package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"claude-mgmt/internal/model"
)

type TemplateRepo struct {
	pool *pgxpool.Pool
}

func NewTemplateRepo(pool *pgxpool.Pool) *TemplateRepo {
	return &TemplateRepo{pool: pool}
}

func (r *TemplateRepo) List(ctx context.Context) ([]model.Template, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, title, body, created_at FROM prompt_templates ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list templates: %w", err)
	}
	// CollectRows сам закрывает rows и сканирует каждую строку в структуру
	// по совпадению имён колонок и полей (title -> Title и т.д.).
	items, err := pgx.CollectRows(rows, pgx.RowToStructByName[model.Template])
	if err != nil {
		return nil, fmt.Errorf("scan templates: %w", err)
	}
	return items, nil
}

func (r *TemplateRepo) Create(ctx context.Context, in model.TemplateInput) (model.Template, error) {
	var t model.Template
	err := r.pool.QueryRow(ctx,
		`INSERT INTO prompt_templates (title, body) VALUES ($1, $2)
		 RETURNING id, title, body, created_at`,
		in.Title, in.Body,
	).Scan(&t.ID, &t.Title, &t.Body, &t.CreatedAt)
	if err != nil {
		return model.Template{}, fmt.Errorf("create template: %w", err)
	}
	return t, nil
}

func (r *TemplateRepo) Update(ctx context.Context, id int64, in model.TemplateInput) (model.Template, error) {
	var t model.Template
	err := r.pool.QueryRow(ctx,
		`UPDATE prompt_templates SET title = $2, body = $3 WHERE id = $1
		 RETURNING id, title, body, created_at`,
		id, in.Title, in.Body,
	).Scan(&t.ID, &t.Title, &t.Body, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Template{}, ErrNotFound
	}
	if err != nil {
		return model.Template{}, fmt.Errorf("update template: %w", err)
	}
	return t, nil
}

func (r *TemplateRepo) Delete(ctx context.Context, id int64) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM prompt_templates WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete template: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
