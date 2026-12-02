package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	HTTPAddr string

	DB DBConfig

	JWTSecret         []byte        // ключ подписи JWT (HS256), минимум 32 байта
	JWTTTL            time.Duration // время жизни access-токена
	DownloadTicketTTL time.Duration // время жизни одноразовой ссылки на скачивание

	AdminUsername string // логин, который создаётся при первом запуске
	AdminPassword string // пароль для первого запуска (если таблица users пустая)

	WorkspaceDir string // корневая папка, внутри которой разрешено читать файлы
	TmuxBin      string // путь к бинарнику tmux
	TmuxSocket   string // необязательный путь к сокету tmux (tmux -S ...)
	GitBin       string // путь к git

	TrustedProxies []string // IP/CIDR прокси (Caddy/Nginx)
	SwaggerEnabled bool

	LogLevel  string // debug | info | warn | error
	LogFormat string // json | text
}

type DBConfig struct {
	Host     string
	Port     string
	User     string
	Password string
	Name     string
	SSLMode  string
}

// URL собирает строку подключения к PostgreSQL. net/url сам экранирует
// спецсимволы в пароле (@, /, : и т.п.), поэтому пароль может быть любым.
func (d DBConfig) URL() string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(d.User, d.Password),
		Host:     net.JoinHostPort(d.Host, d.Port),
		Path:     "/" + d.Name,
		RawQuery: url.Values{"sslmode": {d.SSLMode}}.Encode(),
	}
	return u.String()
}

const (
	minJWTSecretLen     = 32
	MinAdminPasswordLen = 12
	maxAdminPasswordLen = 72
)

// Load читает конфиг и сразу валидирует его
func Load() (*Config, error) {
	var errs []error

	cfg := &Config{
		HTTPAddr: env("HTTP_ADDR", ":8080"),
		DB: DBConfig{
			Host:     env("DB_HOST", "localhost"),
			Port:     env("DB_PORT", "5432"),
			User:     os.Getenv("DB_USER"),
			Password: os.Getenv("DB_PASSWORD"),
			Name:     os.Getenv("DB_NAME"),
			SSLMode:  env("DB_SSLMODE", "disable"),
		},
		JWTSecret:     []byte(os.Getenv("JWT_SECRET")),
		AdminUsername: env("ADMIN_USERNAME", "admin"),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
		WorkspaceDir:  env("WORKSPACE_DIR", "/workspace"),
		TmuxBin:       env("TMUX_BIN", "tmux"),
		TmuxSocket:    os.Getenv("TMUX_SOCKET"),
		GitBin:        env("GIT_BIN", "git"),
		LogLevel:      strings.ToLower(env("LOG_LEVEL", "info")),
		LogFormat:     strings.ToLower(env("LOG_FORMAT", "json")),
	}

	for _, req := range []struct{ name, val string }{
		{"DB_USER", cfg.DB.User}, {"DB_PASSWORD", cfg.DB.Password}, {"DB_NAME", cfg.DB.Name},
	} {
		if req.val == "" {
			errs = append(errs, fmt.Errorf("%s is required", req.name))
		}
	}

	if len(cfg.JWTSecret) < minJWTSecretLen {
		errs = append(errs, fmt.Errorf("JWT_SECRET must be at least %d bytes (generate: openssl rand -base64 48)", minJWTSecretLen))
	}

	if p := cfg.AdminPassword; p != "" && (len(p) < MinAdminPasswordLen || len(p) > maxAdminPasswordLen) {
		errs = append(errs, fmt.Errorf("ADMIN_PASSWORD must be %d..%d bytes long", MinAdminPasswordLen, maxAdminPasswordLen))
	}

	var err error
	if cfg.JWTTTL, err = durationEnv("JWT_TTL", 12*time.Hour); err != nil {
		errs = append(errs, err)
	}
	if cfg.DownloadTicketTTL, err = durationEnv("DOWNLOAD_TICKET_TTL", 60*time.Second); err != nil {
		errs = append(errs, err)
	}
	if cfg.SwaggerEnabled, err = boolEnv("SWAGGER_ENABLED", true); err != nil {
		errs = append(errs, err)
	}

	if raw := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if p = strings.TrimSpace(p); p != "" {
				cfg.TrustedProxies = append(cfg.TrustedProxies, p)
			}
		}
	}

	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("invalid configuration:\n%w", err)
	}
	return cfg, nil
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func durationEnv(key string, def time.Duration) (time.Duration, error) {
	raw := env(key, "")
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration like 12h or 90s, got %q", key, raw)
	}
	return d, nil
}

func boolEnv(key string, def bool) (bool, error) {
	raw := env(key, "")
	if raw == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false, got %q", key, raw)
	}
	return b, nil
}
