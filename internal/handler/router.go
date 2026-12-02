package handler

import (
	"fmt"
	"time"

	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/web"
)

type Options struct {
	// IP/подсети обратного прокси (Caddy/Nginx). Только им gin поверит
	// в X-Forwarded-For. Пусто — IP берётся из TCP-соединения.
	TrustedProxies []string
	SwaggerEnabled bool
}

// Лимит логина: 5 попыток сразу, дальше 1 попытка в 12 с (5 в минуту) с одного IP.
const (
	loginBurst = 5
	loginEvery = 12 * time.Second
)

// NewRouter собирает все маршруты приложения.
func NewRouter(d Deps, opt Options) (*gin.Engine, error) {
	// gin.New() — «голый» движок без встроенных Logger/Recovery:
	// свои версии ниже пишут логи в slog и отвечают JSON-ом.
	r := gin.New()
	r.HandleMethodNotAllowed = true // 405 вместо 404, если метод не тот

	if err := r.SetTrustedProxies(opt.TrustedProxies); err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}

	h := &Handler{Deps: d}
	r.Use(h.requestLogger(), h.recovery(), securityHeaders())

	r.NoRoute(func(c *gin.Context) { h.fail(c, apperr.NotFound("Маршрут не найден")) })
	r.NoMethod(func(c *gin.Context) {
		h.fail(c, apperr.New(apperr.KindMethodNotAllowed, "method_not_allowed", "Метод не поддерживается для этого маршрута"))
	})

	api := r.Group("/api", apiDefaults())

	// Публичные маршруты.
	api.GET("/health", h.health)
	api.POST("/auth/login", h.loginRateLimit(newIPRateLimiter(loginEvery, loginBurst)), h.login)
	// Скачивание проверяет авторизацию само: Bearer-токен или одноразовый тикет.
	api.GET("/files/download", h.download)

	// Всё остальное только с Bearer-токеном: requireAuth стоит первым в группе.
	p := api.Group("", h.requireAuth)
	{
		p.GET("/sessions", h.listSessions)
		p.GET("/sessions/:name/screen", h.sessionScreen)
		p.POST("/sessions/:name/send", h.sendPrompt)
		p.POST("/sessions/:name/keys", h.sendKey)

		p.GET("/files", h.listFiles)
		p.GET("/files/changes", h.fileChanges)
		p.POST("/files/download-link", h.downloadLink)

		p.GET("/templates", h.listTemplates)
		p.POST("/templates", h.createTemplate)
		p.PUT("/templates/:id", h.updateTemplate)
		p.DELETE("/templates/:id", h.deleteTemplate)

		p.GET("/audit", h.listAudit)
	}

	if opt.SwaggerEnabled {
		r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	}

	web.Register(r)
	return r, nil
}
