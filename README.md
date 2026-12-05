# chrono

Веб-таймер и секундомер со звуковым сигналом. Таймер, секундомер и будильник
работают целиком в браузере (Web Audio API, без файлов-семплов). Go-сервер только
отдаёт вшитую через `go:embed` страницу — внешних бинарей нет, рантайм `scratch`.

Устроен по образцу sub-formatter / video-extractor из этой же лабы, но **без PVC**:
сервис без состояния, диск не нужен.

## Возможности

- **Таймер** — ввод Ч:М:С или пресеты (1/3/5/10/15/25 мин), пауза/продолжение,
  круговой индикатор обратного отсчёта. По истечении — повторяющийся звуковой сигнал,
  вибрация на мобильных, вспышка и заголовок вкладки «Время вышло».
- **Секундомер** — сотые доли, круги (lap) с подсветкой лучшего/худшего сплита.
- Точность на метках времени (`Date.now()`), а не на счётчике `setInterval` — без дрейфа.
- Горячие клавиши: `Пробел` — старт/пауза, `L` — круг, `R` — сброс.
- Работает офлайн: ни шрифтов, ни скриптов с CDN.

## HTTP

    GET /          браузерный UI
    GET /healthz   проба -> ok
    GET /metrics   метрики Prometheus (stdlib, text exposition 0.0.4)

## Конфигурация

    PORT         8080   порт HTTP внутри контейнера (снаружи LB :8083)
    VERSION      dev    версия в метрике chrono_build_info (в CI = github.sha)
    LOG_FORMAT   json   формат логов: json (Loki/ELK) | text (logfmt для kubectl logs)
    LOG_LEVEL    info   debug | info | warn | error

## Наблюдаемость

Метрики на чистом stdlib (без `client_golang` — сохраняем инвариант «только stdlib,
без go.sum»). Префикс `chrono_`. Сервис без задач, поэтому метрики — только HTTP + runtime:

    chrono_http_requests_total{method,route,status}      counter
    chrono_http_request_duration_seconds{method,route}   histogram
    chrono_http_response_bytes_total{method,route}        counter
    chrono_http_requests_in_flight                        gauge
    chrono_build_info{version}                            gauge=1
    chrono_uptime_seconds                                 gauge
    go_goroutines / go_memstats_alloc_bytes /
    go_memstats_sys_bytes / go_gc_cycles_total            runtime

`route` нормализован (`/` либо `other`) — низкая кардинальность. `/metrics` и `/healthz`
не попадают ни в `http_requests_total`, ни в access-лог (поллятся, шумят). Формат
провалидирован `prometheus_client`-парсером.

Логи — структурный `slog` в stdout (json по умолчанию, `LOG_FORMAT=text` -> logfmt).
Смотреть: `kubectl -n chrono logs -f deploy/chrono`.

Сбор в кластер — `ServiceMonitor` (в `deploy/k3s.yaml`, ns chrono, порт `http` -> `/metrics`,
30s). Prometheus из `monitoring` подхватывает без label-фильтра
(`serviceMonitorSelectorNilUsesHelmValues: false`). Селектор SM совпадает с метками
Service (`app.kubernetes.io/name`+`instance`), метка релиза `release: kps`.

Полезные PromQL:

    histogram_quantile(0.95, sum(rate(chrono_http_request_duration_seconds_bucket[5m])) by (le))
    sum(rate(chrono_http_requests_total{status=~"5.."}[5m]))
    chrono_uptime_seconds

## Локально

    go build -o chrono . && ./chrono
    # http://localhost:8080

## Сборка образа

    docker build -t ghcr.io/hotoroy/chrono:latest .

CI (`.github/workflows/build.yml`): push в `main` -> сборка и пуш в GHCR
(теги `sha-<hash>` + `latest`).

## Деплой (k3s)

Порт LB **8083** (8080/8081/8082 заняты video-extractor/ytb-loader/sub-formatter,
3000 — Grafana; klipper вешает LB на IP всех нод).

    kubectl apply -f deploy/k3s.yaml
    kubectl -n chrono rollout status deploy/chrono
    # http://192.168.1.201:8083/  (или :202)

Приватный образ GHCR тянется через уже существующий
`/etc/rancher/k3s/registries.yaml` на обеих нодах (тот же реестр, что у соседей).

`ServiceMonitor` лежит в том же файле -> apply требует CRD `monitoring.coreos.com`.
Стек kube-prometheus-stack уже стоит (см. `monitoring.md`), поэтому apply проходит.
Если стека нет — «no matches for kind ServiceMonitor»: ставить после стека либо временно
убрать блок SM. После деплоя стоит обновить `monitoring.md` (chrono теперь инструментирован)
и проверить, что таргет в Prometheus в состоянии `up`.

## Обновление

    git push origin main            # дождаться сборки в Actions
    kubectl -n chrono rollout restart deploy/chrono

Без PVC деплой можно катить `RollingUpdate` без даунтайма (в манифесте `maxUnavailable: 0`).

## Версии

Версия сервиса — файл [`VERSION`](VERSION) (semver, например `1.4.2`). CI берёт её как есть,
без даты и номера коммита, и публикует образы `ghcr.io/hotoroy/chrono:1.4.2`, `:latest`
и `:sha-<sha7>`; та же строка уходит в `-ldflags`/`/version`.

Меняешь код — поднимай `VERSION` тем же коммитом. Если версия не изменилась, тег
перезапишется, а кластер останется на прежнем образе: CI напишет `::warning::`.
Flux (ImagePolicy) ставит в манифест только чистый номер версии.
