-- 1. Расширение TimescaleDB
CREATE EXTENSION IF NOT EXISTS timescaledb;

-- 2. Основная таблица метрик
CREATE TABLE IF NOT EXISTS measurements (
    time TIMESTAMPTZ NOT NULL,
    agent_id TEXT NOT NULL,
    target TEXT NOT NULL,
    latency_ms REAL NOT NULL,
    status_code INT,
    status TEXT NOT NULL CHECK (status IN ('up','degraded','down','timeout','error')),
    error TEXT
);

-- Преобразуем в гипертаблицу
SELECT create_hypertable('measurements', 'time', chunk_time_interval => INTERVAL '1 day', if_not_exists => true);

-- Индексы для ускорения запросов по сервисам и агентам
CREATE INDEX IF NOT EXISTS idx_measurements_target_time ON measurements (target, time DESC);
CREATE INDEX IF NOT EXISTS idx_measurements_agent_time ON measurements (agent_id, time DESC);

-- Политика ретеншна: автоматическое удаление данных старше 30 дней
SELECT add_retention_policy('measurements', INTERVAL '30 days', if_not_exists => true);

-- 3. Таблица сервисов (метаданные для авто-регистрации от агентов)
CREATE TABLE IF NOT EXISTS services (
    id SERIAL PRIMARY KEY,
    target TEXT UNIQUE NOT NULL,
    display_name TEXT,
    expected_status INT DEFAULT 200,
    timeout_ms INT DEFAULT 3000,
    created_at TIMESTAMPTZ DEFAULT NOW()
);

-- Индекс для быстрого поиска по target
CREATE INDEX IF NOT EXISTS idx_services_target ON services(target);