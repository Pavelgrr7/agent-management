# agent-bridge

Лёгкий веб-сервис на Go (gin) для управления `tmux`-сессиями с AI-агентами (Claude Code, `agy`) с телефона:
список сессий, цветной вывод экрана, отправка промптов и спецклавиш, просмотр изменённых файлов (`git status`)
и скачивание любого файла из рабочей папки. Закрыт паролем (bcrypt + JWT), снаружи доступен только через HTTPS.

## Стек

Go 1.26+ · gin · pgx/v5 (без ORM) · PostgreSQL 16 · golang-jwt · swaggo (Swagger UI) · ванильный JS + [ansi_up](https://github.com/drudru/ansi_up)

## Структура

```
cmd/server/main.go        точка входа: сборка зависимостей, запуск и graceful shutdown
internal/config           чтение и валидация переменных окружения
internal/model            структуры запросов/ответов и правила валидации полей
internal/apperr           типизированные ошибки -> HTTP-коды (400/401/403/404/...)
internal/repository       SQL-запросы (pgxpool), схема БД, создание таблиц при старте
internal/service          бизнес-логика: auth/JWT, tmux, файлы и git, шаблоны, аудит
internal/handler          gin: маршруты, middleware, единый формат ошибок
web/                      фронтенд (index.html, app.js, app.css), вшит в бинарник через go:embed
docs/                     сгенерированный Swagger (swag init)
api-tests/                запросы для HTTP-клиента GoLand, включая негативные кейсы
deploy/                   пример конфига Caddy
```

## Быстрый старт (локально, Windows/macOS + Docker Desktop)

```bash
cp .env.example .env        # заполнить POSTGRES_PASSWORD, JWT_SECRET, ADMIN_PASSWORD, WORKSPACE_DIR
docker compose -f docker-compose.yml -f docker-compose.dev.yml up -d --build

# в dev-режиме tmux-сервер живёт внутри контейнера, создадим тестовую сессию:
docker compose exec app tmux new-session -d -s demo
```

* Веб-интерфейс: http://localhost:8080
* Swagger UI: http://localhost:8080/swagger/index.html (Authorize -> `Bearer <token>`)

Без Docker: `docker compose -f docker-compose.yml -f docker-compose.dev.yml up -d db`, затем
`go run ./cmd/server` с переменными `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `JWT_SECRET`, `ADMIN_PASSWORD`, `WORKSPACE_DIR`.

## Деплой на VPS

1. Пользователь с **UID 1000** запускает tmux (`tmux new -s claude`), чтобы существовал `/tmp/tmux-1000`.
   Контейнер работает от `1000:1000` и подключается к этому сокету.
2. `cp .env.example .env`, заполнить, указать `TRUSTED_PROXIES=172.16.0.0/12`.
3. `docker compose up -d --build`: порт публикуется только на `127.0.0.1:8080`.
4. Caddy (`deploy/Caddyfile.example`) даёт HTTPS с автоматическим сертификатом Let's Encrypt.

> `ADMIN_PASSWORD` используется один раз: когда таблица `users` пустая. Сменить пароль через env нельзя, это сделано намеренно.

## Переменные окружения

| Переменная | По умолчанию | Описание |
|---|---|---|
| `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `DB_SSLMODE` | `localhost`, `5432`, -, -, -, `disable` | Подключение к PostgreSQL (в compose заполняются из `POSTGRES_*`) |
| `JWT_SECRET` | - | Ключ подписи HS256, **≥ 32 байт** |
| `JWT_TTL` | `12h` | Время жизни токена |
| `DOWNLOAD_TICKET_TTL` | `60s` | Время жизни одноразовой ссылки на скачивание |
| `ADMIN_USERNAME` / `ADMIN_PASSWORD` | `admin` / - | Первый пользователь (пароль 12–72 символа) |
| `WORKSPACE_DIR` | `/workspace` | Корень, за пределы которого API не выходит |
| `TMUX_SOCKET` | - | Явный путь к сокету (`tmux -S`), если он нестандартный |
| `TRUSTED_PROXIES` | пусто | IP/CIDR прокси, которым верим в `X-Forwarded-For` |
| `SWAGGER_ENABLED` | `true` | Отдавать ли `/swagger/*` |
| `LOG_LEVEL` / `LOG_FORMAT` | `info` / `json` | Логирование (slog) |

## API

Все ответы в JSON, кроме скачивания файла. Ошибки в едином формате: `{"error": "validation_error", "message": "..."}`.

| Метод | Путь | Описание |
|---|---|---|
| GET | `/api/health` | Состояние сервиса и БД (публичный) |
| POST | `/api/auth/login` | Логин -> JWT (5 попыток/мин с IP) |
| GET | `/api/sessions` | Список tmux-сессий |
| GET | `/api/sessions/:name/screen?lines=150` | Экран с ANSI-цветами |
| POST | `/api/sessions/:name/send` | Промпт: `send-keys -l` + `Enter`, аудит |
| POST | `/api/sessions/:name/keys` | Спецклавиша из белого списка, аудит |
| GET | `/api/files?dir=` | Содержимое папки |
| GET | `/api/files/changes?dir=` | `git status` папки |
| POST | `/api/files/download-link` | Одноразовая ссылка на скачивание |
| GET | `/api/files/download?path=` | Скачивание (Bearer **или** `ticket`), аудит |
| GET/POST | `/api/templates` | Список / создание шаблонов промптов |
| PUT/DELETE | `/api/templates/:id` | Изменение / удаление шаблона |
| GET | `/api/audit?limit=50` | Журнал действий |

Коды: `400` невалидные данные · `401` нет/истёк токен, неверный пароль · `403` Path Traversal ·
`404` нет сессии/файла/шаблона · `413` слишком большое тело · `429` перебор пароля · `503` tmux/git недоступны.

## Безопасность

* **Без shell**: только `exec.Command("tmux", ...)` с аргументами-массивом; имя сессии проверяется по `^[a-zA-Z0-9_-]{1,64}$`;
  в tmux передаётся точное имя (`-t =name:`), чтобы `app` не совпало по префиксу с `app-old`.
* **Файлы**: `filepath.Clean` + проверка префикса (403), а открытие идёт через `os.Root` (Go 1.24+): выйти из рабочей папки
  нельзя даже через симлинк. Файлы отдаются как `application/octet-stream` + `attachment`, поэтому HTML из рабочей папки
  не исполнится на домене сервиса.
* **Пароли**: bcrypt (cost 12); время ответа одинаковое для существующего и несуществующего логина; rate limit на вход.
* **JWT**: только HS256 (`alg=none` и подмена алгоритма отклоняются), проверяются `iss`, `aud`, `exp`.
* **Скачивание с телефона**: случайный 128-битный тикет на 60 секунд, привязан к одному файлу и сгорает после использования.
* **Фронтенд**: строгий CSP (скрипты только свои и один файл ansi_up с CDN, у которого проверяется SRI-хеш), данные выводятся через `textContent`.
* **Контейнер**: UID 1000, `read_only`, `cap_drop: ALL`, `no-new-privileges`, рабочая папка `:ro`, БД во внутренней сети без портов наружу.
* **Секреты** только в `.env` (в `.gitignore` и `.dockerignore`); compose не запустится без них.

> ⚠️ Доступ к tmux-сокету означает полный контроль над shell пользователя на хосте. Пароль и `JWT_SECRET` должны быть длинными
> и случайными, а сервис должен быть доступен только по HTTPS.

## Тесты

```bash
go test ./...
```

Тесты не требуют БД и tmux: репозитории заменены in-memory-реализациями, запуск tmux подменён фейком.
Покрыты Path Traversal (включая симлинки наружу), белый список клавиш, экранирование аргументов tmux, JWT (подделка, `alg=none`, истечение),
одноразовые тикеты и все негативные HTTP-кейсы (400/401/403/404/405/413/429).

Перегенерировать Swagger после изменения аннотаций:

```bash
go install github.com/swaggo/swag/cmd/swag@v1.16.6
swag init -g cmd/server/main.go -o docs --parseInternal --outputTypes go,json,yaml
```
