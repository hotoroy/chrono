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

## Конфигурация

    PORT   8080   порт HTTP внутри контейнера (снаружи LB :8083)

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

## Обновление

    git push origin main            # дождаться сборки в Actions
    kubectl -n chrono rollout restart deploy/chrono

Без PVC деплой можно катить `RollingUpdate` без даунтайма (в манифесте `maxUnavailable: 0`).
