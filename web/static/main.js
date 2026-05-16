// ===== Конфигурация =====
const CONFIG = {
    apiServices: '/api/v1/services',
    apiHistory: '/api/v1/history',
    reconnectDelays: [1000, 2000, 4000, 8000, 16000, 30000],
    maxChartPoints: 100,
    chartUpdateInterval: 5000,
};

const STORAGE_KEY_CHARTS = 'network_monitor_charts_data';
const STORAGE_MAX_SIZE = 4 * 1024 * 1024;

// ===== Глобальное состояние =====
let ws = null;
let reconnectAttempt = 0;
let chartsByTarget = new Map();
let updateQueue = [];
let lastUpdate = 0;
let rafId = null;
let chartsDataChanged = false; // ✅ Флаг изменения данных
let chartUpdateTimer = null;

// Цвета по статусам
const STATUS_COLORS = {
    up: { border: '#22c55e', bg: 'rgba(34, 197, 94, 0.12)' },
    degraded: { border: '#f59e0b', bg: 'rgba(245, 158, 11, 0.12)' },
    down: { border: '#ef4444', bg: 'rgba(239, 68, 68, 0.12)' },
    timeout: { border: '#ef4444', bg: 'rgba(239, 68, 68, 0.12)' },
    error: { border: '#ef4444', bg: 'rgba(239, 68, 68, 0.12)' },
};

// ===== Инициализация =====
document.addEventListener('DOMContentLoaded', async () => {
    console.log('📊 Network Monitor loaded');
    await loadServices();
    setupEventListeners();
    connectWebSocket();
    setTimeout(restoreAllChartsData, 500);
});

// ===== Безопасная запись в localStorage =====
function safeSetItem(key, value) {
    try {
        localStorage.setItem(key, value);
    } catch (e) {
        if (e.name === 'QuotaExceededError') {
            console.warn('🗑️ localStorage full, clearing old data');
            localStorage.removeItem(key);
            try {
                localStorage.setItem(key, value);
            } catch (e2) {
                console.error('❌ Still cannot save to localStorage:', e2.message);
            }
        } else {
            console.warn('⚠️ localStorage error:', e.message);
        }
    }
}

// ===== Сохранение/восстановление данных =====
function saveAllChartsData() {
    const dataToSave = {};
    chartsByTarget.forEach((chart, target) => {
        if (chart.data.labels.length > 0) {
            dataToSave[target] = {
                labels: chart.data.labels.slice(-CONFIG.maxChartPoints),
                data: chart.data.datasets[0].data.slice(-CONFIG.maxChartPoints),
                timestamp: Date.now()
            };
        }
    });

    if (Object.keys(dataToSave).length > 0) {
        const json = JSON.stringify(dataToSave);
        if (json.length < STORAGE_MAX_SIZE) {
            safeSetItem(STORAGE_KEY_CHARTS, json);
        } else {
            console.warn('⚠️ Chart data too large, skipping save');
        }
    }
}

function restoreAllChartsData() {
    try {
        const saved = localStorage.getItem(STORAGE_KEY_CHARTS);
        if (!saved) return;

        const allData = JSON.parse(saved);
        const now = Date.now();

        Object.entries(allData).forEach(([target, chartData]) => {
            if (now - chartData.timestamp > 5 * 60 * 1000) return;

            const chart = chartsByTarget.get(target);
            if (chart) {
                chart.data.labels = chartData.labels || [];
                chart.data.datasets[0].data = chartData.data || [];
                chart.update('none');
            }
        });
        // ✅ Сбрасываем флаг после восстановления
        chartsDataChanged = false;
    } catch (e) {
        console.warn('⚠️ Failed to restore charts:', e.message);
    }
}

// ===== Загрузка карточек =====
async function loadServices() {
    try {
        const response = await fetch(CONFIG.apiServices);
        if (!response.ok) throw new Error(`HTTP ${response.status}`);

        const services = await response.json();
        const grid = document.getElementById('services-grid');
        const chartsContainer = document.getElementById('charts-container');

        if (!grid || !chartsContainer) return;

        if (!services || services.length === 0) {
            grid.innerHTML = '<div class="loading">Нет активных сервисов.</div>';
            chartsContainer.innerHTML = '<div class="loading">Нет данных для отображения</div>';
            return;
        }

        grid.innerHTML = '';
        chartsContainer.innerHTML = '';

        for (const service of services) {
            const card = createServiceCard(service);
            grid.appendChild(card);

            const chartWrapper = createChartWrapper(service.target);
            chartsContainer.appendChild(chartWrapper);

            initChartForTarget(service.target, service.status);
            setTimeout(() => loadHistoryForTarget(service.target), 200);
        }

        console.log('✅ Loaded', services.length, 'services');

    } catch (error) {
        console.error('❌ Failed to load services:', error);
        const grid = document.getElementById('services-grid');
        if (grid) grid.innerHTML = '<div class="error">❌ Не удалось загрузить сервисы.</div>';
    }
}

function createServiceCard(service) {
    const card = document.createElement('div');
    // ✅ Нормализуем статус для классов
    const status = (service.status || 'up').toLowerCase();
    card.className = `service-card ${status}`;
    card.dataset.target = service.target;

    const time = new Date(service.timestamp || service.time);

    card.innerHTML = `
    <div class="card-header">
      <h3 class="service-name" title="${service.target}">${escapeHtml(service.target)}</h3>
      <span class="status-badge ${status}">${status}</span>
    </div>
    <div class="card-body">
      <div class="metric">
        <span class="metric-label">Latency:</span>
        <span class="metric-value latency">${(service.latency_ms || 0).toFixed(0)} ms</span>
      </div>
      <div class="metric">
        <span class="metric-label">Status:</span>
        <span class="metric-value status-code">${service.status_code || 'N/A'}</span>
      </div>
      <div class="metric">
        <span class="metric-label">Last update:</span>
        <span class="metric-value timestamp">${time.toLocaleTimeString()}</span>
      </div>
    </div>
  `;
    return card;
}

function createChartWrapper(target) {
    const wrapper = document.createElement('div');
    wrapper.className = 'chart-wrapper';
    wrapper.dataset.target = target;

    const shortTarget = target.length > 60 ? target.substring(0, 57) + '...' : target;

    wrapper.innerHTML = `
        <h3 title="${escapeHtml(target)}"> ${escapeHtml(shortTarget)}</h3>
        <div class="chart-box">
            <canvas id="chart-${btoa(target).replace(/[^a-z0-9]/gi, '')}"></canvas>
        </div>
    `;
    return wrapper;
}

function escapeHtml(str) {
    const div = document.createElement('div');
    div.textContent = str;
    return div.innerHTML;
}

// ===== Инициализация графика =====
function initChartForTarget(target, status = 'up') {
    const canvas = document.querySelector(`.chart-wrapper[data-target="${target}"] canvas`);
    if (!canvas) return;

    const ctx = canvas.getContext('2d');
    const colors = STATUS_COLORS[status] || STATUS_COLORS.up;

    const chart = new Chart(ctx, {
        type: 'line',
        data: {
            labels: [],
            datasets: [{
                label: 'Latency (ms)',
                data: [],
                borderColor: colors.border,
                backgroundColor: colors.bg,
                borderWidth: 2,
                pointRadius: 0,
                pointHoverRadius: 4,
                tension: 0.2,
                fill: true,
            }]
        },
        options: {
            responsive: true,
            maintainAspectRatio: false,
            animation: false,
            onResize: (chart) => chart.update('none'),
            interaction: { intersect: false, mode: 'index' },
            scales: {
                x: {
                    type: 'category',
                    grid: { display: false },
                    ticks: { maxTicksLimit: 6, maxRotation: 0, font: { size: 10 } }
                },
                y: {
                    beginAtZero: true,
                    title: { display: true, text: 'Latency (ms)', font: { size: 11 } },
                    grid: { color: 'rgba(0,0,0,0.05)' },
                    ticks: { font: { size: 10 } }
                }
            },
            plugins: {
                legend: { display: false },
                tooltip: {
                    enabled: true,
                    backgroundColor: 'rgba(30,41,59,0.9)',
                    titleFont: { size: 12 },
                    bodyFont: { size: 11 },
                    padding: 10,
                    callbacks: { label: (ctx) => `Latency: ${ctx.parsed.y.toFixed(1)} ms` }
                }
            }
        }
    });

    chartsByTarget.set(target, chart);
    setTimeout(() => chart.resize(), 100);
}

// ===== WebSocket =====
function connectWebSocket() {
    updateConnectionStatus('connecting');
    const wsProtocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const wsUrl = `${wsProtocol}//${location.host}/ws`;

    try {
        ws = new WebSocket(wsUrl);

        ws.onopen = () => {
            console.log('✅ WebSocket connected');
            updateConnectionStatus('connected');
            reconnectAttempt = 0;
            startChartUpdater();
        };

        ws.onmessage = (event) => {
            try {
                const data = JSON.parse(event.data);
                console.log('📩 WS message:', data);
                queueUpdate(data);
            } catch (e) {
                console.error('❌ Failed to parse WS message:', e);
            }
        };

        ws.onclose = () => {
            updateConnectionStatus('disconnected');
            scheduleReconnect();
        };

        ws.onerror = () => {
            updateConnectionStatus('error');
        };
    } catch (e) {
        console.error('❌ WebSocket init error:', e);
        updateConnectionStatus('error');
        scheduleReconnect();
    }
}

function scheduleReconnect() {
    if (reconnectAttempt >= CONFIG.reconnectDelays.length) return;
    const delay = CONFIG.reconnectDelays[reconnectAttempt++];
    updateConnectionStatus('reconnecting');
    setTimeout(connectWebSocket, delay);
}

function updateConnectionStatus(status) {
    const el = document.getElementById('connection-status');
    const text = document.getElementById('status-text');
    if (!el || !text) return;

    const labels = {
        connected: 'Подключено',
        disconnected: 'Отключено',
        connecting: 'Подключение...',
        reconnecting: 'Переподключение...',
        error: 'Ошибка'
    };
    el.className = `status-indicator ${status}`;
    text.textContent = labels[status] || status;
}

// ===== Queue + RAF =====
function queueUpdate(data) {
    updateQueue.push(data);
}

function startChartUpdater() {
    if (chartUpdateTimer) clearInterval(chartUpdateTimer);

    chartUpdateTimer = setInterval(() => {
        if (updateQueue.length === 0) return;

        // Оптимизация: оставляем только последнее сообщение для каждого таргета
        const latestByTarget = new Map();
        for (const msg of updateQueue) {
            latestByTarget.set(msg.target, msg);
        }

        // Применяем обновления UI (карточки + графики)
        for (const msg of latestByTarget.values()) {
            updateServiceCard(msg);
            updateChart(msg);
        }

        updateQueue = []; // Очищаем очередь
        chartsDataChanged = true;
        saveAllChartsData(); // Сохраняем сразу после отрисовки
    }, CONFIG.chartUpdateInterval);
}

// обновление карточки 
function updateServiceCard(msg) {
    let card = document.querySelector(`.service-card[data-target="${msg.target}"]`);

    if (!card) {
        const grid = document.getElementById('services-grid');
        const chartsContainer = document.getElementById('charts-container');

        if (grid && chartsContainer) {
            const loading = grid.querySelector('.loading');
            if (loading) loading.remove();

            const newCard = createServiceCard({
                target: msg.target,
                latency_ms: msg.latency_ms,
                status_code: 200,
                status: msg.status,
                timestamp: new Date(msg.ts).toISOString()
            });
            grid.appendChild(newCard);

            const chartWrapper = createChartWrapper(msg.target);
            chartsContainer.appendChild(chartWrapper);

            initChartForTarget(msg.target, msg.status);
            setTimeout(() => loadHistoryForTarget(msg.target), 200);
        }
        return;
    }

    // ✅ Нормализуем статус
    const status = (msg.status || 'up').toLowerCase();

    // Обновляем класс карточки (для цвета левой границы)
    card.className = `service-card ${status}`;

    // 🔧 🔧 🔧 FIX: Обновление бейджа статуса через classList
    const badge = card.querySelector('.status-badge');
    if (badge) {
        // Обновляем текст
        badge.textContent = status;
        // ✅ Надежно меняем классы: удаляем старые статусы, добавляем новый
        badge.classList.remove('up', 'degraded', 'down', 'timeout', 'error');
        badge.classList.add(status);
    }

    // Обновляем метрики
    const latency = card.querySelector('.latency');
    if (latency && msg.latency_ms !== undefined) {
        latency.textContent = `${msg.latency_ms.toFixed(0)} ms`;
    }

    const statusCodeEl = card.querySelector('.status-code');
    if (statusCodeEl) {
        if (msg.status_code !== undefined) {
            statusCodeEl.textContent = msg.status_code;
            console.debug('🔢 Status code updated:', msg.status_code);
        } else if (msg.statusCode !== undefined) {
            // На случай разного именования полей
            statusCodeEl.textContent = msg.statusCode;
            console.debug('🔢 Status code updated (statusCode):', msg.statusCode);
        }
    } else {
        console.warn('⚠️ .status-code element not found');
    }

    const timestamp = card.querySelector('.timestamp');
    if (timestamp && msg.ts) {
        timestamp.textContent = new Date(msg.ts).toLocaleTimeString();
    }

    // Обновляем цвет графика при смене статуса
    const chart = chartsByTarget.get(msg.target);
    if (chart) {
        const colors = STATUS_COLORS[status] || STATUS_COLORS.up;
        chart.data.datasets[0].borderColor = colors.border;
        chart.data.datasets[0].backgroundColor = colors.bg;
        chart.update('none');
    }

    // ✅ Помечаем, что данные изменились
    chartsDataChanged = true;
}

// ===== Обновление графика =====
function updateChart(msg) {
    const chart = chartsByTarget.get(msg.target);
    if (!chart) return;

    chart.data.labels.push(new Date(msg.ts).toLocaleTimeString());
    chart.data.datasets[0].data.push(msg.latency_ms);

    if (chart.data.labels.length > CONFIG.maxChartPoints) {
        chart.data.labels.shift();
        chart.data.datasets[0].data.shift();
    }

    chart.update('none');

    // ✅ Помечаем, что данные графика изменились
    chartsDataChanged = true;
}

// ===== Загрузка истории =====
async function loadHistoryForTarget(target) {
    const chart = chartsByTarget.get(target);
    if (!chart) return;

    try {
        const url = `${CONFIG.apiHistory}?target=${encodeURIComponent(target)}&window=5m`;
        const response = await fetch(url);
        if (!response.ok) return;

        const data = await response.json();
        if (!data || data.length === 0) return;

        const recent = {
            labels: chart.data.labels.slice(-10),
            values: chart.data.datasets[0].data.slice(-10)
        };

        chart.data.labels = [];
        chart.data.datasets[0].data = [];

        data.forEach(point => {
            chart.data.labels.push(new Date(point.timestamp || point.time).toLocaleTimeString());
            chart.data.datasets[0].data.push(point.latency_ms);
        });

        for (let i = 0; i < recent.labels.length; i++) {
            chart.data.labels.push(recent.labels[i]);
            chart.data.datasets[0].data.push(recent.values[i]);
        }

        while (chart.data.labels.length > CONFIG.maxChartPoints) {
            chart.data.labels.shift();
            chart.data.datasets[0].data.shift();
        }

        chart.update('none');
    } catch (e) {
        console.error(`❌ History load failed for ${target}:`, e.message);
    }
}

// ===== События =====
function setupEventListeners() {
    // Гарантированное сохранение при уходе со страницы
    window.addEventListener('beforeunload', () => {
        if (chartUpdateTimer) clearInterval(chartUpdateTimer);
        if (chartsDataChanged) {
            saveAllChartsData();
            chartsDataChanged = false;
        }
        chartsByTarget.forEach(chart => chart.destroy());
    });

    // Периодическое автосохранение (каждые 30 секунд)
    setInterval(() => {
        if (chartsDataChanged) {
            saveAllChartsData();
            chartsDataChanged = false;
        }
    }, 30000);
}