# Network Monitor - Руководство по работе с метриками

Распределённая система мониторинга доступности и задержек сетевых сервисов.


## Архитектура системы

┌─────────────────────────────────────────────────────────┐
│ Хост                                                    │
│  ┌──────────┐  ┌──────────┐  ┌──────────┐   ┌─────────┐ │
│  │ Дашборд  │  │Prometheus│  │ Grafana  │   │ curl    │ │
│  │ :8080    │  │ :9092    │  │ :3000    │   │ API     │ │
│  └────┬─────┘  └────┬─────┘  └────┬─────┘   └───┬─────┘ │
└───────┼─────────────┼─────────────┼─────────────┼───────┘
        │             │             │             │
        ▼             ▼             ▼             ▼
┌─────────────────────────────────────────────────────────┐
│ Docker Network: monitor-net                             │
│                                                         │
│ ┌─────────────┐     ┌─────────────┐ ┌───────────┐       │
│ │ collector   │◄────│ timescale   │ │ prometheus│       │
│ │ :8080       │     │ :5432       │ │ :9090     │       │
│ │ :9090       │     └─────────────┘ └───────────┘       │
│ └──────┬──────┘                                         │
│        │ метрики                                        │
│ ┌──────┴──────┐ ┌──────────────┐ ┌───────────────┐      │
│ │ agent-api   │ │agent-internal│ │ agent-vendors │      │
│ │ :9090       │ │ :9090        │ │ :9090         │      │
│ └─────────────┘ └──────────────┘ └───────────────┘      │
└─────────────────────────────────────────────────────────┘

## 🚀 Быстрый старт

### 1. Запуск системы

```powershell
# Запустить всё
docker-compose up -d

# Проверить статус
docker ps

# Посмотреть логи
docker-compose logs -f agent-api
```

### 2. Основные URL

| Сервис                 | URL                           | Описание                                          |
|------------------------|-------------------------------|---------------------------------------------------|
| **Дашборд приложения** | http://localhost:8080         | Карточки сервисов и графики задержек              |
| **Prometheus UI**      | http://localhost:9092         | Сбор метрик и PromQL запросы                      |
| **Grafana**            | http://localhost:3000         | Визуализация (Логин: `admin`, Пароль: `admin123`) |
| **Метрики коллектора** | http://localhost:9090/metrics | Технические метрики collector                     |


## Как смотреть метрики

### Способ 1: Prometheus UI (рекомендуется)

**URL**: http://localhost:9092

#### 🔹 Вкладка "Targets" — проверка здоровья
- **agent-docker-sd**: 3/3 UP (агенты)
- **collector**: 1/1 UP (коллектор)
- **prometheus**: 1/1 UP (сам Prometheus)

#### 🔹 Вкладка "Graph" — PromQL запросы

**Примеры запросов** (скопируйте и вставьте):

```promql
# ===== БАЗОВЫЕ МЕТРИКИ =====

# Все метрики отправки (сырые значения)
agent_metrics_sent_total

# Только успешные проверки
agent_metrics_sent_total{status="up"}

# Только ошибки
agent_metrics_sent_total{status="down"}

# По конкретному агенту
agent_metrics_sent_total{container="network-monitor-agent-api"}

# По конкретному сервису
agent_metrics_sent_total{target="https://api.github.com"}


# ===== АГРЕГАЦИИ =====

# Всего проверок по всем агентам
sum(agent_metrics_sent_total)

# Успешные проверки (всего)
sum(agent_metrics_sent_total{status="up"})

# Uptime % (общий)
sum(agent_metrics_sent_total{status="up"}) / sum(agent_metrics_sent_total) * 100

# По каждому сервису отдельно
sum by (target) (agent_metrics_sent_total)

# Uptime по каждому сервису
sum by (target) (agent_metrics_sent_total{status="up"}) 
  / sum by (target) (agent_metrics_sent_total) * 100


# ===== СКОРОСТЬ ИЗМЕНЕНИЯ (RATE) =====

# Сколько проверок в секунду (за последние 5 минут)
rate(agent_metrics_sent_total[5m])

# Успешные проверки в секунду
rate(agent_metrics_sent_total{status="up"}[5m])

# Ошибки в секунду
rate(agent_metrics_sent_total{status="down"}[5m])

# Сколько проверок в минуту (умножаем на 60)
rate(agent_metrics_sent_total[5m]) * 60


# ===== ТОПЫ И АНТИ-ТОПЫ =====

# Топ-3 сервиса по количеству ошибок
topk(3, sum by (target) (agent_metrics_sent_total{status="down"}))

# Худшие 3 сервиса по uptime
topk(3, 
  sum by (target) (agent_metrics_sent_total{status="down"}) 
  / sum by (target) (agent_metrics_sent_total) * 100
)


# ===== ТЕХНИЧЕСКИЕ МЕТРИКИ =====

# Сколько клиентов подключено к WebSocket
ws_clients_connected

# Сколько сообщений потеряно (должно быть 0)
ws_messages_dropped_total

# Глубина очереди отправки (должна быть 0)
agent_send_queue_depth

# Сколько горутин в agent-api
go_goroutines{container="network-monitor-agent-api"}

# Использование памяти (в байтах)
process_resident_memory_bytes{container="network-monitor-agent-api"}
```

### Способ 2: Docker Exec (для отладки)

#### 🔹 Сырые метрики агентов

```powershell
# Метрики agent-api
docker exec network-monitor-prometheus wget -qO- http://agent-api:9090/metrics

# Метрики agent-internal
docker exec network-monitor-prometheus wget -qO- http://agent-internal:9090/metrics

# Метрики agent-vendors
docker exec network-monitor-prometheus wget -qO- http://agent-vendors:9090/metrics

# Фильтрация по конкретным метрикам на windows
docker exec network-monitor-prometheus wget -qO- http://agent-api:9090/metrics | findstr "agent_metrics_sent"

# Фильтрация по конкретным метрикам на Linux
docker exec network-monitor-prometheus wget -qO- http://agent-api:9090/metrics | grep "agent_metrics_sent"
```

#### 🔹 Метрики коллектора

```powershell
# С хоста
curl http://localhost:9090/metrics

# Из контейнера
docker exec network-monitor-collector wget -qO- http://localhost:9090/metrics

# Только WebSocket метрики На Windows
curl http://localhost:9090/metrics | findstr "^ws_"

# Только WebSocket метрики На Linux
curl http://localhost:9090/metrics | grep "^ws_"
```

#### 🔹 Проверка логов

```powershell
# Последние 20 строк логов
docker logs network-monitor-agent-api --tail 20

# Следить в реальном времени
docker logs -f network-monitor-collector

# Логи всех агентов
docker-compose logs -f agent-api agent-internal agent-vendors
```

### Способ 3: Prometheus HTTP API

#### 🔹 Текущие значения метрик

```powershell
# Все метрики agent_metrics_sent_total
curl -s "http://localhost:9092/api/v1/query?query=agent_metrics_sent_total" | jq

# Красивый вывод с фильтрацией
curl -s "http://localhost:9092/api/v1/query?query=agent_metrics_sent_total" | jq '
  .data.result[] | 
  {
    target: .metric.target,
    status: .metric.status,
    container: .metric.container,
    value: .value[1]
  }
'

# Конкретная метрика
curl -s "http://localhost:9092/api/v1/query?query=ws_clients_connected" | jq
```

#### 🔹 Диапазон запросов (для графиков)

```powershell
# Данные за последний час с шагом 15 секунд
curl -s "http://localhost:9092/api/v1/query_range?query=rate(agent_metrics_sent_total[5m])&start=$(($(date +%s)-3600))&end=$(date +%s)&step=15s" | jq
```

#### 🔹 Список всех метрик

```powershell
curl -s http://localhost:9092/api/v1/label/__name__/values | jq
```

---

### Способ 4: Grafana (визуализация)

**URL**: http://localhost:3000  
**Логин**: `admin`  
**Пароль**: `admin123`

#### 🔹 Первый запуск

1. Откройте http://localhost:3000
2. Войдите с учётными данными выше
3. Prometheus уже должен быть подключён (авто-проvisioning)
4. Создайте дашборд:
   - **Create** → **Dashboard** → **Add new panel**
   - Вставьте PromQL запрос (см. примеры выше)
   - Нажмите **Apply** → **Save**

#### 🔹 Готовые дашборды

Рекомендуемые панели:

| Панель                 | PromQL запрос | Тип визуализации |
|------------------------|---------------|------------------|
| **Общий Uptime %**     | `sum(agent_metrics_sent_total{status="up"}) / sum(agent_metrics_sent_total) * 100`                           | Stat |
| **Проверок в минуту**  | `sum(rate(agent_metrics_sent_total[5m])) * 60`                                                               | Time  series |
| **Uptime по сервисам** | `sum by (target) (agent_metrics_sent_total{status="up"}) / sum by (target) (agent_metrics_sent_total) * 100` | Time series |
| **Ошибки по агентам**  | `sum by (container) (rate(agent_metrics_sent_total{status="down"}[5m]))`                                     | Bar chart |
| **WebSocket клиенты**  | `ws_clients_connected`                                                                                       | Stat |
| **Latency P95**        | `histogram_quantile(0.95, sum by (le, target) (rate(agent_latency_bucket[5m])))`                             | Time series |

## Типы метрик

### Бизнес-метрики (от агентов)

| Метрика                    | Тип       | Описание                  | Пример                                           |
|----------------------------|-----------|---------------------------|--------------------------------------------------|
| `agent_metrics_sent_total` | Counter   | Всего отправлено проверок | `{target="https://google.com", status="up"} 142` |
| `agent_send_queue_depth`   | Gauge     | Глубина очереди отправки  | `0` (хорошо)                                     |
| `agent_latency_ms`         | Histogram | Задержка ответов          | `bucket{le="100"} 42`                            |

### Технические метрики (от агентов)

| Метрика         | Описание                   |
|-----------------|----------------------------|
| `go_goroutines` | Количество горутин         |
| `go_memstats_*` | Использование памяти Go    |
| `process_*`     | Системные метрики процесса |

### Технические метрики (от коллектора)

| Метрика                     | Описание                             |
|-----------------------------|--------------------------------------|
| `ws_clients_connected`      | Подключённые WebSocket клиенты       |
| `ws_messages_dropped_total` | Потерянные сообщения (должно быть 0) |
| `ws_broadcasts_total`       | Всего broadcast сообщений            |
| `batch_write_errors`        | Ошибки записи в БД                   |


## Полезные команды

### Управление контейнерами

```powershell
# Перезапустить всё
docker-compose down && docker-compose up -d

# Перезапустить конкретного агента
docker-compose restart agent-api

# Остановить одного агента
docker-compose stop agent-internal

# Посмотреть ресурсы
docker stats network-monitor-agent-api
```

### Запуск дополнительных агентов

```powershell
# Временный агент для теста
docker-compose run -d --name agent-test `
  -e AGENT_ID="agent-test" `
  -e COLLECTOR_URL="http://collector:8080/api/v1/ingest" `
  -e TARGETS="https://google.com,https://yandex.ru" `
  agent-api

# 2. Перезагрузите Prometheus
curl -X POST http://localhost:9092/-/reload
```

### Проверка здоровья

```powershell
# Health check коллектора
curl http://localhost:8080/healthz
# → ok

# Проверка БД
docker exec network-monitor-timescale pg_isready -U monitor -d metrics

# Проверка сети
docker network inspect monitor-net --format='{{range .Containers}}{{.Name}} {{end}}'
```

## Масштабирование

### Добавление агентов

```powershell
# 1. Через docker-compose run
docker-compose run -d --name agent-new `
  -e AGENT_ID="agent-new" `
  -e COLLECTOR_URL="http://collector:8080/api/v1/ingest" `
  -e TARGETS="https://new-service.com/health" `
  agent-api

# 2. Перезагрузите Prometheus
curl -X POST http://localhost:9092/-/reload

# 3. Проверьте
curl http://localhost:9092/api/v1/targets | jq '.data.activeTargets | length'
```

### Увеличение нагрузки

```yaml
# docker-compose.yml
agent-api:
  environment:
    WORKER_POOL_SIZE: "20"  # было 5
    PROBE_INTERVAL: "2s"    # было 1s (реже проверки)
```

---

## Быстрые ссылки

| Что нужно | Команда / URL |
|------------------------|----------------------------------------------------------------------------------|
| **Проверить здоровье** | `curl http://localhost:8080/healthz`                                             |
| **Посмотреть дашборд** | http://localhost:8080                                                            |
| **PromQL запросы**     | http://localhost:9092                                                            |
| **Grafana дашборды**   | http://localhost:3000                                                            |
| **Метрики агента**     | `docker exec network-monitor-prometheus wget -qO- http://agent-api:9090/metrics` |
| **API Prometheus**     | `curl http://localhost:9092/api/v1/query?query=up`                               |
| **Логи агента**        | `docker logs -f network-monitor-agent-api`                                       |
| **Статус targets**     | `curl http://localhost:9092/api/v1/targets \| jq`                                |


## Поддержка

При возникновении проблем:

1. Проверьте логи: `docker-compose logs -f`
2. Проверьте health checks: `curl http://localhost:8080/healthz`
3. Проверьте Prometheus targets: http://localhost:9092/targets
4. Убедитесь, что все контейнеры в одной сети: `docker network inspect monitor-net`