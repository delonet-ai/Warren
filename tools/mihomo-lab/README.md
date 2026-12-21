# Изолированная лаборатория mihomo для W0

Запуск из корня Warren:

```sh
python3 tools/mihomo-lab/run.py
```

Нужны Go **1.27.4**, Python 3 и работающий Docker с Linux ARM64. Драйвер скачивает только
архивы из [engine.lock.json](../../docs/warren-next/lab/engine.lock.json), проверяет размер,
SHA256 архивов/бинарников и build info. После этого собирает Go-probe со stdlib и scratch-image.
Последующие запуски используют локальный кэш, но снова проверяют digest.

В runtime: `--network=none`, без host mounts/опубликованных портов, read-only root,
`--cap-drop=ALL`, no-new-privileges, tmpfs /lab 64 MiB, память 384 MiB, 2 CPU.
Ни одного SSH-вызова, изменения сети Mac или живого OpenWrt. Порты внутри контейнера:
18080 mixed proxy; 18081/18082/18084/18085 независимые HTTP-выходы; 18083 direct-origin;
18053 DNS engine; 18054 DNS upstream; 18443 TLS target; 18444 Xray Reality.
18089/18090 намеренно закрыты. Ключи Reality и TLS создаются на один запуск и удаляются с tmpfs.

Проверяются реальный HTTP-путь через отдельные выходы, first-match приоритеты и исключения,
FakeIP, выбор URLTest из быстрого/медленного узла, fallback с недоступным первым узлом,
пустая/all-dead группы, запрет выбора чужого endpoint, reload safe paths, живой invalid staging,
VLESS Reality handshake с текущим Xray-пином Warren и отказ без direct. Параметры Reality
фикстуры намеренно синтетические; для обычного пользовательского подключения они не подходят.

Артефакты: `.warren-dev/mihomo-w0/last-report.json`, build info, stderr и проверенные
архивы. Они не коммитятся. Сводка доказательств —
[W0_DECISIONS.md](../../docs/warren-next/docs/W0_DECISIONS.md), статусы — только
[Milestone 23](../../TECHNICAL_README.md#milestone-23--единый-warren-и-маршрутизация-на-mihomo).

В stderr возможны ожидаемые ошибки TLS-проб Xray на одноразовый self-signed target;
успешный handshake проверяется отдельным запросом через Reality-выход, а не отсутствием этих строк.
URLTest/HTTP 200 не доказывает доступ к LLM, страну или работоспособность TProxy.
Тесты fw4/guard, UDP, IPv6, reboot и реального LAN/VPS/R5S выполняются отдельно.
Это dev-инструмент; он не входит в runtime-манифест Warren и не запускается через tools/check.sh.

Проверка результата Go-компилятора W1:

```sh
python3 tools/mihomo-lab/check-core.py
```

Отдельный драйвер использует те же закреплённые бинарники, собирает Linux ARM64 Go test binary
и запускает только TestEngineGenerated в scratch-контейнере. Фикстуры — документальные адреса
из examples; одноразовые ключи Reality создаются внутри tmpfs. Сначала проверяется точный
сгенерированный mihomo.yaml, затем добавляется только mixed-port на loopback для запросов.
TProxy listener в этом непривилегированном контейнере не является доказательством TProxy-пути.
Изолированный sysctl разрешает порт 53 внутри контейнера без сетевых capabilities;
маршрутов, host mounts и опубликованных портов нет. Проверки не входят в tools/check.sh.
Результаты: .warren-dev/w1/engine/last-report.json и last-run.log.


## Проверка и сборка исправления FakeIP

Исходник v1.19.34 и проверенная Alpha на 08.12.2026 имеют одну реализацию allocator.
После SIGKILL с новым cache теряется reverse mapping; со старым shutdown checkpoint
новая выдача может переиспользовать закэшированный адрес. Отдельный патч фиксирует mapping
и checkpoint одной bbolt-транзакцией; ошибка persistence не выдаёт непроверенный DNS-ответ.
Первое исправление вышло как `v1.19.34-warren.1`; текущая стендовая сборка —
`v1.19.34-warren.2`. Она дополнительно сохраняет повреждённый cache.db вместо удаления
и автоматического создания нового. Версия и SHA закреплены отдельно от upstream.

[engine-patches.lock.json](../../docs/warren-next/lab/engine-patches.lock.json) закрепляет
commit, SHA архива, патча, тестовых файлов и Dockerfile. Нужен локальный Linux ARM64
Docker-образ с Go **1.26.11**; драйвер проверяет его фактический ID и версию. Скачивание
Go-модулей происходит только при Docker build, по go.mod/go.sum. Tests/vet/build работают
с network=none/GOPROXY=off. Каталоги результата создаются заново, под `.warren-dev`.

```sh
python3 tools/mihomo-lab/build-patched.py \
  --builder golang:1.26.11-bookworm \
  --output-dir .warren-dev/mihomo-patched-new
python3 tools/mihomo-lab/check-fakeip.py \
  --patched-dir .warren-dev/mihomo-patched-new \
  --output-dir .warren-dev/mihomo-crash-check-new
```

Образ builder должен уже присутствовать локально; можно указать content ID. Драйвер
сначала воспроизводит пять падающих regression-функций на исходнике, затем запускает
все tests/vet пакетов fakeip/cachefile/dns с патчем и собирает отдельный статический ARM64
бинарник с `with_gvisor`. Версия, фиксированное BuildTime, source/patch/toolchain и digest
результата записываются в report.json. Это не официальный релиз upstream и не независимая
аттестация toolchain. Исходный CA bundle не заменяется release-workflow bundle.

Process regression использует два отдельных scratch-контейнера без сети, mounts, портов
или capabilities. Через explicit HTTP inbound проверяются старые FakeIP после SIGKILL,
выдача новых и выбор прежнего назначения. Исходный бинарник обязан пройти положительные
контроли и воспроизвести известные ошибки; патч обязан пройти все 13 проверок. Сам по себе
этот тест не подтверждает маршрутизацию LAN, AWG, reboot, fw4 или отсутствие WAN-утечки.

Патч `0002-cache-validation.patch` добавляет два режима внешнего движка:
`-warren-cache-check PATH` открывает существующий приватный файл read-only и выполняет
bbolt consistency check; `-warren-cache-init PATH` исключительно создаёт новый файл 0600
и синхронизирует каталог. Эти режимы не читают YAML и не поднимают listeners.
При ошибке check не ремонтирует файл; panic/timeout checker также означают отказ admission.
Fixture проверяет missing/empty/garbage, повреждение meta/data pages, mode/symlink,
эксклюзивную инициализацию и сохранность повреждённого файла при обычном initCache.
Проверка не доказывает восстановимость каждого возможного повреждения данных.
Dev-скрипты остаются только в Docker-лаборатории; на роутере используются собранный
движок и отдельный Warren core.
