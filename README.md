# Потоковая аналитика на Go в Kubernetes

StreamLab принимает телеметрию, прогнозирует CPU и RPS по среднему последних 50 событий и отмечает статистические выбросы. Реплики Go используют общий Redis. Prometheus собирает метрики с каждого Pod, Grafana показывает нагрузку, а Metrics Server даёт HPA данные CPU.

## Как работает сервис

| Маршрут | Назначение |
|---|---|
| `POST /ingest?stream=demo` | Добавляет событие с `timestamp` (RFC 3339), `cpu` (0–100), `rps` (0–1 млрд) и возвращает анализ |
| `GET /analyze?stream=demo` | Возвращает последний анализ из кэша Redis или восстанавливает его из окна |
| `GET /analyze?stream=demo&cache=off` | Выполняет чтение окна и те же вычисления в Go для сравнения задержек |
| `GET /analyze?stream=demo&cache=local` | Разрешает использовать снимок из памяти любой реплики с задержкой обновления до двух секунд |
| `GET /metrics` | Prometheus exposition format |
| `GET /healthz`, `GET /readyz` | Проверяют работу HTTP и доступность Redis соответственно |

Параметр `stream` по умолчанию равен `default`. События упорядочены по принятию записи Redis. Базовые μ и σ вычисляются по 50 предыдущим событиям, затем для CPU и RPS отдельно применяется условие `abs(z) > 2`. Любое срабатывание помечает событие. При σ≈0 существенное отклонение помечается без конечного z-score. Обновлённое окно, уже с текущим событием, даёт следующий прогноз. Первые 50 событий прогревают детектор.

Lua в Redis выполняет атомарное обновление кольца, сброс кэша и условную запись кэша по версии. Статистика выполняется на Go в 16 worker goroutines с ограниченным каналом. Кэш становится действительным после первого чтения конкретной версии потока. История лаборатории живёт в Redis 30 минут после последней записи. При лимите 64 МиБ Redis вытесняет наименее недавно использованные ключи. Для одиночного учебного Redis отключены пароль и диск, доступ предоставляется только внутри кластера. В промышленной среде понадобятся аутентификация, устойчивое хранилище и политика повторов по идентификатору события.

Режим `cache=local` добавляет к общему кэшу Redis до 256 снимков в памяти каждой реплики Go. Время жизни снимка — две секунды с начала чтения Redis. При попадании заголовок `X-Stream-Cache` равен `local`. Вызывающая сторона выбирает режим явно, если ей допустима такая задержка обновления.

## Запуск в Kind на Windows

Требуются PowerShell 7, работающий Docker Desktop в режиме Linux containers, kubectl, Kind 0.29.0, Helm 3.18.6 и сетевой доступ к реестрам. Для тестов исходников требуется Go 1.23 или новее. Тестовый образ собран на Go 1.26.3. Можно установить Kind и Helm в PATH или положить `kind.exe` в `.local`, а `helm.exe` в `.local/helm/windows-amd64`.

```powershell
go test -v -count=1 ./...
go vet ./...
./scripts/deploy.ps1
$env:KUBECONFIG = (Join-Path $PWD .local/kubeconfig)
kubectl get nodes
kubectl -n streamlab get pods,ingress,hpa
kubectl -n streamlab top pod
kubectl -n streamlab exec deployment/locust-runner -- python /scenarios/verify.py http://nginx-nginx-ingress-controller.ingress.svc
```

Скрипт фиксирует версии Kind node v1.33.1, Metrics Server v0.7.2, Bitnami Redis chart 20.13.4, F5 NGINX Ingress Controller v4.0.1, Prometheus chart 27.20.0 и Grafana chart 9.2.10. Он использует отдельный kubeconfig. Флаг Metrics Server `--kubelet-insecure-tls` задан для лабораторного Kind. HPA использует среднюю загрузку CPU в процентах от запроса CPU Pod, с целевым значением 70% и диапазоном 2–5 реплик. В одном пятиминутном окне контроллер добавляет до двух Pod, чтобы нагрузка на общий Redis росла постепенно. После начала следующего окна при повышенном CPU доступна пятая реплика.

Для ручных запросов сначала запустите в отдельном терминале:

```powershell
$env:KUBECONFIG = (Join-Path $PWD .local/kubeconfig)
kubectl -n ingress port-forward svc/nginx-nginx-ingress-controller 18080:80
```

```powershell
$sample = @{timestamp=(Get-Date).ToUniversalTime().ToString('o'); cpu=40; rps=500} | ConvertTo-Json -Compress
Invoke-RestMethod 'http://127.0.0.1:18080/ingest?stream=demo' -Headers @{Host='streamlab.test'} -ContentType 'application/json' -Method Post -Body $sample
Invoke-RestMethod 'http://127.0.0.1:18080/analyze?stream=demo' -Headers @{Host='streamlab.test'}
```

## Измерения

В отдельных терминалах выполните наблюдение HPA и нагрузку:

```powershell
./scripts/watch-hpa.ps1
./scripts/benchmark.ps1 -Name load-500-final -Rate 500 -Users 100 -Duration 5m -Stream stable
./scripts/benchmark.ps1 -Name load-1200 -Rate 1200 -Users 150 -Duration 60s -Stream capacity
./scripts/benchmark.ps1 -Name load-500-service -Rate 500 -Users 100 -Duration 5m -Stream direct -Target http://streamlab.streamlab.svc:8080
```

Сценарий Locust задаёт число запросов на пользователя через `constant_throughput`. Реальную производительность берите из строки `Aggregated` CSV. Успешные RPS равны общим RPS за вычетом ошибок/с. Доля завершённых ответов без ошибок служит показателем доступности API на интервале прогона. Она не характеризует непрерывный SLA.

Для сравнения кэша используйте уже заполненный поток `stable` и прогрейте его одним GET. Выполните несколько чередующихся прогонов без параллельной записи в этот поток.

```powershell
$env:KUBECONFIG = (Join-Path $PWD .local/kubeconfig)
kubectl -n streamlab exec deployment/locust-runner -- python -c "import urllib.request as u; r=u.Request('http://nginx-nginx-ingress-controller.ingress.svc/analyze?stream=stable', headers={'Host':'streamlab.test'}); print(u.urlopen(r).headers['X-Stream-Cache']); print(u.urlopen(r).headers['X-Stream-Cache'])"
./scripts/benchmark.ps1 -Name ab-off-1 -Mode bypass -Rate 500 -Users 100 -Duration 25s -Stream stable
./scripts/benchmark.ps1 -Name ab-on-1 -Mode cache -Rate 500 -Users 100 -Duration 25s -Stream stable
./scripts/benchmark.ps1 -Name ab-on-2 -Mode cache -Rate 500 -Users 100 -Duration 25s -Stream stable
./scripts/benchmark.ps1 -Name ab-off-2 -Mode bypass -Rate 500 -Users 100 -Duration 25s -Stream stable
```

Для попарного сравнения по постоянному соединению используйте этот же поток без записи и завершите остальные тесты перед запуском. Скрипт проверяет идентичность ответов и чередует порядок обхода и попадания в кэш.

```powershell
Get-Content -Raw -Encoding UTF8 load/cache_pair.py | kubectl -n streamlab exec -i deployment/locust-runner -- python - http://streamlab.streamlab.svc:8080 stable 1800
Get-Content -Raw -Encoding UTF8 load/cache_pair.py | kubectl -n streamlab exec -i deployment/locust-runner -- python - http://nginx-nginx-ingress-controller.ingress.svc stable 1800
Get-Content -Raw -Encoding UTF8 load/cache_pair.py | kubectl -n streamlab exec -i deployment/locust-runner -- python - http://streamlab.streamlab.svc:8080 stable 1800 local
Get-Content -Raw -Encoding UTF8 load/cache_pair.py | kubectl -n streamlab exec -i deployment/locust-runner -- python - http://nginx-nginx-ingress-controller.ingress.svc stable 1800 local
```

Grafana: `kubectl -n monitoring port-forward svc/grafana 13000:80`. Откройте локальные дашборды `/d/streamlab-api` и `/d/streamlab-anomalies`. Prometheus: `kubectl -n monitoring port-forward svc/prometheus-server 19090:80`. Alertmanager: `kubectl -n monitoring port-forward svc/prometheus-alertmanager 19093:9093`. При превышении пяти аномалий в минуту в течение 20 секунд срабатывает оповещение. Получатель `lab-ui` оставляет событие в интерфейсе Alertmanager. Определения графиков и правила хранятся в `k8s/`.

Для CPU-профиля Go запустите `kubectl -n streamlab port-forward deployment/streamlab 16060:6060` в отдельном терминале. Во время прогона скачайте `curl.exe -fsS http://127.0.0.1:16060/debug/pprof/profile?seconds=25 -o evidence/cpu.pprof` и выполните `go tool pprof -top evidence/cpu.pprof`. К профилированию есть доступ через localhost Pod.

## Структура репозитория

`main.go`, `service.go`, `redis.go`, `stats.go` и `cache.go` содержат приложение. Манифесты и значения Helm находятся в `k8s/`. `load/` содержит проверку HTTP, замер кэша и сценарий Locust. `evidence/` хранит измерения и снимки учебного кластера.

## Проверка требований задания

| Критерий | Результат | Где проверить |
|---|---|---|
| Go и статистическая аналитика | Скользящее окно из 50 наблюдений, порог 2σ. Точность прогноза по синтетическим данным составляет 96,56% для CPU и 97,84% для RPS. Найдены все 44 выброса, ложных срабатываний нет. | [Модульные тесты](evidence/02-go-tests.txt), [проверка API](evidence/27-http-cache-build.json), [исходники расчёта](stats.go) |
| Развёртывание | Локальный Kind. Работают Redis, NGINX Ingress и HPA. На тесте число готовых реплик выросло с двух до четырёх. | [Манифесты](k8s/), [состояние Pod](evidence/audit-pods-before-1200.txt), [замеры HPA](evidence/audit-hpa-timeline.txt) |
| Мониторинг и нагрузка | Два дашборда Grafana, метрики Prometheus и правило Alertmanager. В минутном тесте версия 1.2.0 обработала 1 099,29 успешного запроса/с при 7 ответах HTTP 503. | [Дашборды](k8s/dashboards/), [оповещение](evidence/09-alertmanager.json), [CSV повторного теста](evidence/audit-v120-1200_stats.csv), [скриншоты](evidence/screenshots/) |

В пяти файлах приложения 631 строка Go с учётом пустых строк и 578 непустых строк. Тестовые файлы посчитаны отдельно.
#   s t e a m l a b  
 