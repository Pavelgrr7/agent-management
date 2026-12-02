package handler

import (
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"claude-mgmt/internal/apperr"
)

// Middleware в gin — обычная функция func(c *gin.Context).
// c.Abort...() останавливает цепочку: следующие обработчики не вызовутся.

// requestLogger пишет одну строку лога на запрос.
// Логируется только путь без query-строки.
func (h *Handler) requestLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		status := c.Writer.Status()
		path := c.Request.URL.Path
		level := slog.LevelInfo
		switch {
		case status >= 500:
			level = slog.LevelError
		case status >= 400:
			level = slog.LevelWarn
		case strings.HasSuffix(path, "/screen") || path == "/api/health":
			level = slog.LevelDebug
		}
		h.Log.LogAttrs(c.Request.Context(), level, "http request",
			slog.String("method", c.Request.Method),
			slog.String("path", path),
			slog.Int("status", status),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			slog.String("ip", c.ClientIP()),
			slog.String("user", c.GetString(ctxUserKey)),
		)
	}
}

// recovery ловит panic в хендлерах: в лог пишется стек, клиенту уходит обычный 500.
func (h *Handler) recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler { // особый сигнал net/http «оборвать ответ», его пробрасываем дальше
				panic(rec)
			}
			h.Log.Error("panic recovered", "panic", rec, "path", c.Request.URL.Path, "stack", string(debug.Stack()))
			if c.Writer.Written() {
				c.Abort()
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"error":   "internal_error",
				"message": "Внутренняя ошибка сервера",
			})
		}()
		c.Next()
	}
}

// securityHeaders — базовые защитные заголовки для всех ответов.
func securityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		hd := c.Writer.Header()
		hd.Set("X-Content-Type-Options", "nosniff") // не угадывать тип контента
		hd.Set("X-Frame-Options", "DENY")           // запрет встраивания в iframe
		hd.Set("Referrer-Policy", "no-referrer")    // ссылки с тикетом не утекут в Referer
		c.Next()
	}
}

// apiDefaults: ответы API не кешируются, тело запроса ограничено по размеру.
func apiDefaults() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)
		c.Next()
	}
}

// requireAuth пропускает запрос дальше, только если в нём валидный JWT.
func (h *Handler) requireAuth(c *gin.Context) {
	token, ok := bearerToken(c.GetHeader("Authorization"))
	if !ok {
		h.fail(c, apperr.Unauthorized("unauthorized", "Требуется заголовок Authorization: Bearer <token>"))
		return
	}
	user, err := h.Auth.ParseAccessToken(token)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Set(ctxUserKey, user)
	c.Next()
}

// ===== Ограничение частоты попыток входа (защита от перебора пароля) =====

// ipRateLimiter — отдельный «бакет токенов» на каждый IP.
// Важно: без TRUSTED_PROXIES все запросы через Caddy приходят с одного
// IP (адреса прокси), и тогда лимит фактически общий на всех. Для сервиса
// с одним пользователем это даже строже, но лучше настроить TRUSTED_PROXIES.
type ipRateLimiter struct {
	mu        sync.Mutex
	every     rate.Limit
	burst     int
	items     map[string]*limiterItem
	lastSweep time.Time
}

type limiterItem struct {
	lim  *rate.Limiter
	seen time.Time
}

func newIPRateLimiter(every time.Duration, burst int) *ipRateLimiter {
	return &ipRateLimiter{every: rate.Every(every), burst: burst, items: make(map[string]*limiterItem)}
}

func (l *ipRateLimiter) allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	if now.Sub(l.lastSweep) > time.Minute { // чистим давно не появлявшиеся IP
		for k, it := range l.items {
			if now.Sub(it.seen) > 15*time.Minute {
				delete(l.items, k)
			}
		}
		l.lastSweep = now
	}

	it, ok := l.items[ip]
	if !ok {
		it = &limiterItem{lim: rate.NewLimiter(l.every, l.burst)}
		l.items[ip] = it
	}
	it.seen = now
	return it.lim.Allow()
}

func (h *Handler) loginRateLimit(l *ipRateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !l.allow(c.ClientIP()) {
			h.Log.Warn("login rate limit exceeded", "ip", c.ClientIP())
			c.Header("Retry-After", "60")
			h.fail(c, apperr.New(apperr.KindTooManyRequests, "too_many_requests",
				"Слишком много попыток входа. Повторите через минуту"))
			return
		}
		c.Next()
	}
}
