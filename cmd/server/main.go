// Общие аннотации Swagger для swag
//
//	@title						agent-bridge API
//	@version					1.0
//	@description				Управление tmux-сессиями с AI-агентами (Claude Code, agy) с телефона.
//	@description				Все эндпоинты, кроме /api/health и /api/auth/login, требуют заголовок Authorization: Bearer <JWT>.
//	@BasePath					/
//	@securityDefinitions.apikey	BearerAuth
//	@in							header
//	@name						Authorization
//	@description				Введите: Bearer <токен из /api/auth/login>
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	_ "claude-mgmt/docs"
	"claude-mgmt/internal/config"
	"claude-mgmt/internal/handler"
	"claude-mgmt/internal/repository"
	"claude-mgmt/internal/service"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "agent-bridge:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg)

	// Для stop: Ctrl+C или SIGTERM
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// бд
	pool, err := repository.Connect(ctx, cfg.DB.URL(), log)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := repository.Migrate(ctx, pool); err != nil {
		return err
	}

	users := repository.NewUserRepo(pool)
	templatesRepo := repository.NewTemplateRepo(pool)
	auditRepo := repository.NewAuditRepo(pool)

	auth, err := service.NewAuthService(users, cfg.JWTSecret, cfg.JWTTTL, log)
	if err != nil {
		return err
	}
	if err := auth.EnsureAdmin(ctx, cfg.AdminUsername, cfg.AdminPassword); err != nil {
		return err
	}

	audit := service.NewAuditService(auditRepo, log)
	sessions := service.NewSessionService(cfg.TmuxBin, cfg.TmuxSocket, service.ExecRunner, audit, log)
	files, err := service.NewFileService(cfg.WorkspaceDir, cfg.GitBin, service.ExecRunner, audit, log)
	if err != nil {
		return err
	}
	defer files.Close()

	gin.SetMode(gin.ReleaseMode)
	if cfg.LogLevel == "debug" {
		gin.SetMode(gin.DebugMode)
	}
	router, err := handler.NewRouter(handler.Deps{
		Auth:      auth,
		Tickets:   service.NewDownloadTickets(cfg.DownloadTicketTTL),
		Sessions:  sessions,
		Files:     files,
		Templates: service.NewTemplateService(templatesRepo),
		Audit:     audit,
		DB:        pool,
		Log:       log,
	}, handler.Options{
		TrustedProxies: cfg.TrustedProxies,
		SwaggerEnabled: cfg.SwaggerEnabled,
	})
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      10 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Info("server started", "addr", cfg.HTTPAddr, "workspace", cfg.WorkspaceDir, "swagger", cfg.SwaggerEnabled)
		serverErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("http server: %w", err)
		}
	case <-ctx.Done():
		log.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func newLogger(cfg *config.Config) *slog.Logger {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		level = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler = slog.NewJSONHandler(os.Stdout, opts)
	if cfg.LogFormat == "text" {
		h = slog.NewTextHandler(os.Stdout, opts)
	}
	return slog.New(h)
}
