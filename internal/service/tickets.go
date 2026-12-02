package service

import (
	"crypto/rand"
	"sync"
	"time"

	"claude-mgmt/internal/apperr"
)

// DownloadTickets выдаёт одноразовые ссылки на скачивание.
//
// Зачем это нужно: браузер не умеет добавлять заголовок Authorization к
// обычной ссылке <a href>, а скачивать файл хочется нативно (потоком, без
// загрузки целиком в память JS). Поэтому:
//  1. фронтенд с Bearer-токеном вызывает POST /api/files/download-link;
//  2. сервер запоминает случайный тикет -> путь к файлу на DOWNLOAD_TICKET_TTL;
//  3. браузер открывает /api/files/download?path=...&ticket=...;
//  4. тикет удаляется при первом же использовании.
//
// Тикет хранится только в памяти: после рестарта сервиса все тикеты
// пропадают, но живут они всего минуту, так что это не страшно.
type DownloadTickets struct {
	mu    sync.Mutex
	ttl   time.Duration
	now   func() time.Time
	items map[string]ticket
}

type ticket struct {
	path    string
	expires time.Time
}

// Ограничение на число невыданных тикетов: защита от раздувания памяти.
const maxOutstandingTickets = 1000

var errInvalidTicket = apperr.Unauthorized("invalid_ticket",
	"Ссылка на скачивание недействительна, истекла или уже использована")

func NewDownloadTickets(ttl time.Duration) *DownloadTickets {
	return &DownloadTickets{ttl: ttl, now: time.Now, items: make(map[string]ticket)}
}

// Issue создаёт тикет для уже проверенного (нормализованного) пути.
func (t *DownloadTickets) Issue(path string) (string, time.Time, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	t.dropExpiredLocked(now)
	if len(t.items) >= maxOutstandingTickets {
		return "", time.Time{}, apperr.New(apperr.KindTooManyRequests, "too_many_requests",
			"Слишком много активных ссылок на скачивание, попробуйте через минуту")
	}

	id := rand.Text() // 128 бит криптографически стойкой случайности
	exp := now.Add(t.ttl)
	t.items[id] = ticket{path: path, expires: exp}
	return id, exp.UTC(), nil
}

// Consume проверяет тикет и сразу его «сжигает», даже если путь не совпал.
func (t *DownloadTickets) Consume(id, path string) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	tk, ok := t.items[id]
	delete(t.items, id)
	if !ok || t.now().After(tk.expires) || tk.path != path {
		return errInvalidTicket
	}
	return nil
}

func (t *DownloadTickets) dropExpiredLocked(now time.Time) {
	for id, tk := range t.items {
		if now.After(tk.expires) {
			delete(t.items, id)
		}
	}
}
