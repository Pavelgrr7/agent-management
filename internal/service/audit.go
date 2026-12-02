package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
)

type AuditRepository interface {
	Insert(ctx context.Context, sessionName, actionType, payload string) error
	List(ctx context.Context, limit int) ([]model.AuditEntry, error)
}

// AuditRecorder — узкий интерфейс «записать событие». Его используют
// SessionService и FileService, и в тестах его легко подменить.
type AuditRecorder interface {
	Record(ctx context.Context, sessionName, actionType, payload string)
}

const (
	AuditLimitDefault = 50
	AuditLimitMax     = 500
)

type AuditService struct {
	repo AuditRepository
	log  *slog.Logger
}

func NewAuditService(repo AuditRepository, log *slog.Logger) *AuditService {
	return &AuditService{repo: repo, log: log}
}

// Record пишет событие в command_audit_log.
//
// Аудит пишется ПОСЛЕ успешного действия, и его ошибка не отменяет действие:
// промпт уже ушёл в tmux, поэтому ответ 500 заставил бы пользователя
// отправить его повторно. Сбой записи уходит в лог уровня error. Кроме того,
// каждое действие дублируется в stdout-лог (см. вызывающий код).
func (a *AuditService) Record(ctx context.Context, sessionName, actionType, payload string) {
	// WithoutCancel: даже если клиент оборвал соединение, запись должна дойти до БД.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := a.repo.Insert(ctx, sessionName, actionType, payload); err != nil {
		a.log.Error("audit write failed", "action", actionType, "session", sessionName, "err", err)
	}
}

func (a *AuditService) List(ctx context.Context, limit int) ([]model.AuditEntry, error) {
	if limit < 1 || limit > AuditLimitMax {
		return nil, apperr.Validation(fmt.Sprintf("Параметр limit должен быть от 1 до %d", AuditLimitMax))
	}
	items, err := a.repo.List(ctx, limit)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []model.AuditEntry{} // в JSON будет [], а не null
	}
	return items, nil
}
