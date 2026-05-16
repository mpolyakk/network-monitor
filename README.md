# Network Monitor
## Распределённая система мониторинга доступности и задержек

Система реального времени для отслеживания доступности (Uptime) и сетевых задержек (Latency/RTT) различных сервисов. Построена на архитектуре "Агент-Коллектор" с использованием Go, TimescaleDB и современных веб-технологий для визуализации в реальном времени.

## Архитектура

Система состоит из независимых агентов, которые пробируют сервисы и отправляют метрики в центральный коллектор.

[Agent API] ──POST /ingest──
[Agent Int] ──POST /ingest──┼──► [Collector] ──► [Async Batch Writer] ──► TimescaleDB
[Agent Vend]──POST /ingest──┘         │
                                                                │ (publish)
                                                                ▼
                                                        [WebSocket Hub] ──► [Browser: HTMX + WS + Chart.js]

## Ключевые особенности

- **Распределённое зондирование:** Несколько агентов могут мониторить разные группы сервисов (публичные API, внутренние сервисы, сторонние вендоры) параллельно.
- **Высокая производительность:** Неблокирующая приёма метрик с механизмом `Backpressure` (503 Retry-After), асинхронная запись батчами (`pgx.CopyFrom`) в БД.
- **Real-Time Дашборд:** Живые карточки статусов и графики задержек через WebSockets. Обновление интерфейса без перезагрузки страницы.
- **Интеграция с Prometheus:** Автоматическое обнаружение агентов (Docker Service Discovery), кастомные метрики и готовые примеры PromQL запросов.
- **Production-Ready:** Graceful Shutdown (корректное завершение), защита от "медленных" WebSocket клиентов, механизм ретраев при ошибках.
- **Docker Native:** Полная контейнеризация, готовый `docker-compose`, совместимость с Windows 11.

## 🛠 Технологический стек

| Слой               | Технологии                                                                     |
|--------------------|--------------------------------------------------------------------------------|  
| **Backend**        | Go 1.25, `chi` (router), `pgx/v5`, `coder/websocket`                           |
| **Database**       | TimescaleDB (PostgreSQL 15) с гипертаблицами, компрессией и ретеншн-политиками |
| **Frontend**       | Vanilla JS, Chart.js, CSS Grid, `requestAnimationFrame` для оптимизации        |
| **Monitoring**     | Prometheus, `client_golang`, Grafana                                           |
| **Infrastructure** | Docker, Docker Compose, Alpine Linux (multistage build)                        |


##  Быстрый старт

### Требования
- Docker Desktop (рекомендуется для Windows 11).
- Убедитесь, что включена опция: *Settings → General → Expose daemon on tcp://localhost:2375*.

### 1. Запуск системы

```powershell
# Клонирование и запуск
git clone <repository-url>
cd network-monitor
docker-compose up -d --build
```

### 2. Доступ к сервисам

После запуска доступны следующие интерфейсы:

| Сервис                 | URL                           | Описание                                          |
|------------------------|-------------------------------|---------------------------------------------------|
| **Дашборд приложения** | http://localhost:8080         | Карточки сервисов и графики задержек              |
| **Prometheus UI**      | http://localhost:9092         | Сбор метрик и PromQL запросы                      |
| **Grafana**            | http://localhost:3000         | Визуализация (Логин: `admin`, Пароль: `admin123`) |
| **Health Check**       | http://localhost:8080/healthz | Проверка доступности коллектора                   |

### 3. Проверка статуса

```powershell
# Проверка состояния контейнеров
docker ps

# Проверка, что Prometheus видит агентов (должно быть 3/3 UP)
curl http://localhost:9092/api/v1/targets | jq '.data.activeTargets[] | {job: .labels.job, health: .health}'
```

## Конфигурация

Все компоненты настраиваются через переменные окружения. Основные параметры можно изменить в `docker-compose.yml`.

### Переменные Агента
| Переменная | Значение по умолчанию | Описание |
|------------|-----------------------|----------|
| `AGENT_ID` | `agent-1` | Уникальный идентификатор агента для тегирования метрик |
| `COLLECTOR_URL` | *(обязательно)* | Адрес коллектора (в Docker: `http://collector:8080/...`) |
| `TARGETS` | `https://httpbin.org/get` | Список URL для мониторинга (через запятую) |
| `PROBE_INTERVAL` | `5s` | Интервал между проверками |
| `WORKER_POOL_SIZE` | `5` | Количество воркеров для параллельных проверок |

### Переменные Коллектора
| Переменная | Значение по умолчанию | Описание |
|------------|-----------------------|----------|
| `PORT` | `:8080` | Порт основного HTTP/WS сервера |
| `METRICS_PORT` | `:9090` | Порт для сбора метрик Prometheus |
| `BATCH_SIZE` | `100` | Размер пакета записи в БД |
| `BATCH_INTERVAL` | `500ms` | Максимальное время накопления пакета |

---

## Метрики и Мониторинг

Система экспортирует кастомные метрики, которые собираются Prometheus.

### Основные PromQL запросы

```promql
# Процент доступности (Uptime)
sum(agent_metrics_sent_total{status="up"}) / sum(agent_metrics_sent_total) * 100

# Количество проверок в минуту
sum(rate(agent_metrics_sent_total[5m])) * 60

# Топ-5 проблемных сервисов
topk(5, sum by (target) (agent_metrics_sent_total{status="down"}))

# Подключенные клиенты WebSocket
ws_clients_connected
```

### Просмотр сырых метрик
Так как метрики агентов доступны только внутри Docker-сети, для их просмотра используйте:

```powershell
# Просмотр метрик конкретного агента через контейнер Prometheus
docker exec network-monitor-prometheus wget -qO- http://agent-api:9090/metrics

# Метрики коллектора (доступны с хоста)
curl http://localhost:9090/metrics | grep "^ws_"
```

> Подробное руководство по метрикам, шпаргалка по PromQL и примеры алертов находятся в файле **`METRICS_GUIDE.md`**.

---

## Локальная разработка (без Docker для Go)

Если вы хотите запускать код напрямую из IDE:

```powershell
# 1. Запустите БД
docker-compose up -d timescale

# 2. Запустите Коллектор (в корне проекта)
$env:DB_DSN="postgres://monitor:dev@127.0.0.1:5432/metrics?sslmode=disable"
go run ./cmd/collector

# 3. Запустите Агент (в новом терминале)
$env:COLLECTOR_URL="http://127.0.0.1:8080/api/v1/ingest"
go run ./cmd/agent
```

---

##  Структура проекта

network-monitor/
├── cmd/
│   ├── agent/main.go          # Агент зондирования
│   └── collector/main.go      # Коллектор метрик, WS-хаб, API
├── internal/
│   ├── config/config.go       # Конфигурация через ENV
│   ├── prober/prober.go       # Логика HTTP-пробов с ретраями
│   ├── worker/pool.go         # Пул горутин для зондирования
│   ├── storage/storage.go     # Асинхронная запись в TimescaleDB
│   ├── ws/hub.go              # WebSocket Fan-out и защита от перегрузок
│   └── api/handlers.go        # REST обработчики и CORS
├── web/
│   ├── static/main.js         # Клиентская логика (WS, Charts)
│   ├── static/styles.css      # Стили адаптивной сетки
│   └── templates/index.html   # HTML шаблон дашборда
├── migrations/001_create_schema.sql
├── prometheus.yml             # Конфигурация сбора метрик
├── docker-compose.yml
├── Dockerfile & Dockerfile.agent
└── README.md
