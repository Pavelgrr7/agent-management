package service

import (
	"context"
	"errors"
	"fmt"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
	"claude-mgmt/internal/repository"
)

type TemplateRepository interface {
	List(ctx context.Context) ([]model.Template, error)
	Create(ctx context.Context, in model.TemplateInput) (model.Template, error)
	Update(ctx context.Context, id int64, in model.TemplateInput) (model.Template, error)
	Delete(ctx context.Context, id int64) error
}

type TemplateService struct {
	repo TemplateRepository
}

func NewTemplateService(repo TemplateRepository) *TemplateService {
	return &TemplateService{repo: repo}
}

func (s *TemplateService) List(ctx context.Context) ([]model.Template, error) {
	items, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []model.Template{}
	}
	return items, nil
}

func (s *TemplateService) Create(ctx context.Context, in model.TemplateInput) (model.Template, error) {
	in.Normalize()
	if err := in.Validate(); err != nil {
		return model.Template{}, err
	}
	return s.repo.Create(ctx, in)
}

func (s *TemplateService) Update(ctx context.Context, id int64, in model.TemplateInput) (model.Template, error) {
	in.Normalize()
	if err := in.Validate(); err != nil {
		return model.Template{}, err
	}
	t, err := s.repo.Update(ctx, id, in)
	if errors.Is(err, repository.ErrNotFound) {
		return model.Template{}, templateNotFound(id)
	}
	return t, err
}

func (s *TemplateService) Delete(ctx context.Context, id int64) error {
	err := s.repo.Delete(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return templateNotFound(id)
	}
	return err
}

func templateNotFound(id int64) error {
	return apperr.NotFound(fmt.Sprintf("Шаблон с id=%d не найден", id))
}
