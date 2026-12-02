-- Схема выполняется при каждом старте приложения (идемпотентно, IF NOT EXISTS).
-- Отдельного фреймворка миграций нет — это осознанное упрощение MVP.

-- 1. Пользователи (авторизация)
CREATE TABLE IF NOT EXISTS users (
    id            SERIAL PRIMARY KEY,
    username      VARCHAR(64) UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    created_at    TIMESTAMPTZ DEFAULT NOW()
);

-- 2. Быстрые шаблоны промптов для телефона (полноценный CRUD)
CREATE TABLE IF NOT EXISTS prompt_templates (
    id         SERIAL PRIMARY KEY,
    title      VARCHAR(100) NOT NULL,
    body       TEXT NOT NULL,
    created_at TIMESTAMPTZ DEFAULT NOW()
);

-- 3. Журнал аудита действий и отправленных промптов
CREATE TABLE IF NOT EXISTS command_audit_log (
    id           SERIAL PRIMARY KEY,
    session_name VARCHAR(100) NOT NULL,
    action_type  VARCHAR(32) NOT NULL, -- 'SEND_PROMPT', 'SEND_KEY', 'DOWNLOAD_FILE'
    payload      TEXT NOT NULL,
    created_at   TIMESTAMPTZ DEFAULT NOW()
);
