# Warren routing core

Go 1.27.4, только стандартная библиотека. Отдельный mihomo не встраивается в Go-модуль.
Команды `route` проверяют вход, объясняют решение и создают новый staging bundle.
Отдельный `lab` управляет маршрутом только на явно выбранном изолированном OpenWrt.
Статусы — только в
[Milestone 23](../TECHNICAL_README.md#milestone-23--единый-warren-и-маршрутизация-на-mihomo).

Из корня репозитория:

```sh
mkdir -p .warren-dev/w1
GOTOOLCHAIN=local GOPROXY=off go -C core build -o ../.warren-dev/w1/warren-core ./cmd/warren-core
./.warren-dev/w1/warren-core capabilities
./.warren-dev/w1/warren-core route validate \
  --config docs/warren-next/examples/routing-policy.json \
  --lists-dir docs/warren-next/examples/lists
./.warren-dev/w1/warren-core route explain \
  --config docs/warren-next/examples/routing-policy.json \
  --lists-dir docs/warren-next/examples/lists \
  --source 192.0.2.42 --domain llm.example.test
```

Последний запрос выбирает `priority-exit`, несмотря на полное устройство. Для
`bank.example.test` результат direct, для `blocked.example.test` — block.
Без имени домена более ранние доменные правила могут дать `unknown`; CLI не делает DNS-
запрос, не угадывает имя по IP и не доказывает фактический путь соединения.
При нескольких входных интерфейсах нужен `--interface` для определённого результата.

`validate` без credentials проверяет **модель и списки** и явно сообщает, что секреты не
проверены. Добавление `--credentials-dir` проверяет и credential-наборы. Их формат —
[schema/credential-v1.schema.json](schema/credential-v1.schema.json): файлы ID.json,
каталог 0700, файлы 0600, без symlink. Ни UUID, ни ключи не передаются аргументами команд.
В репозитории нет пользовательских credentials; значения в тестах — публичные фикстуры.

Для получения YAML нужен собственный защищённый каталог credentials:

```sh
./.warren-dev/w1/warren-core route plan \
  --config docs/warren-next/examples/routing-policy.json \
  --lists-dir docs/warren-next/examples/lists \
  --credentials-dir /path/to/private-credentials \
  --output-dir .warren-dev/w1/candidate-new
```

Пример модели содержит документальные DNS/endpoint/probe адреса: перед живым запуском
их нужно заменить. Создание bundle не запускает движок и не проверяет доступность адресов.
Вывод JSON не содержит раскрытых credentials. Внутри нового каталога:

| Файл | Назначение |
|---|---|
| model.json | Нормализованная публичная модель |
| plan.json | Offline-кандидат, области изменений, snapshots и diff |
| mihomo.yaml | Приватный конфиг с раскрытыми credentials, 0600 |
| lists/lst-ID.txt | Неизменные локальные provider snapshots |
| manifest.json | Приватные digest всех артефактов; в stdout не выдаются |
| run/ | Закрытый каталог локального engine socket |

`--output-dir` создаёт только новый каталог. Существующий bundle не перезаписывается.
`--previous-plan <старый-bundle>/plan.json` добавляет детерминированный diff по объектам
и содержимому snapshots. Это сравнение двух файлов, а не проверка активного состояния.
Смена секрета меняет приватный manifest, но не публичный hash/diff: offline-режим не знает
revision credential store. Поэтому `expected_revision=null`, `ready_to_apply=false`,
а nft/routing представлены декларативными требованиями без выдуманных числовых меток/таблиц.
Применение такого плана не поддержано.

`--profile FILE` на validate/plan/explain применяет в памяти полный snapshot одного
владельца profiles/import. Формат: schema_version=1, owner, expected_model_hash (из validate),
endpoints/groups/lists/rules. Все четыре массива обязательны. Объекты других владельцев
сохраняются; коллизия ID или устаревший hash — exit 3; удаление нужной зависимости — ошибка.
Повторный merge с hash исходной уже обновлённой модели идемпотентен. Owner — метаданные
merge, не механизм авторизации будущего API.

[JSON Schema модели](schema/routing-v1.schema.json) предназначена для редакторов.
Каноничность адресов/DNS/URL, ссылки, бюджеты байтов, пути и ограничения DNS scope проверяет
Go-валидатор. Query/fragment/userinfo в probe URL запрещены; health options доступны только
urltest. Unknown fields, case aliases JSON-ключей, дубликаты и null отвергаются.

Коды CLI: 0 — запрос обработан (включая explain=unknown); 2 — вход/команда; 3 — конфликт;
4 — I/O/внешний компонент; 5 — неподтверждённая долговечность записи или degraded recovery.
Общие поля ответа: api_version/request_id/scope/result/data/errors/warnings и пустые
operation_id/desired_revision/active_generation для offline-режима. Ошибка выводится в stderr.

Проверки из корня:

```sh
sh tools/check-core.sh
GOTOOLCHAIN=local GOPROXY=off go -C core test -race ./...
python3 tools/mihomo-lab/check-core.py
```

Первая команда — тесты, vet, форматирование и Linux ARM64 build без Docker/сети. Она также
входит в tools/check.sh. GitHub workflow [.github/workflows/core.yml](../.github/workflows/core.yml)
подготовлен; удалённый CI этим локальным прогоном не запускался.
Третья команда — отдельная Linux ARM64-лаборатория с pinned mihomo/Xray, network=none,
read-only root, без host mounts/портов и сетевых capabilities. Проверяется точный YAML через
`-t`, затем добавляется только локальный mixed-port для HTTP-запросов. Это проверка компилятора
и engine semantics, не LAN/TProxy/UDP/IPv6, fw4/guard или hardware E2E.

## Комплект для чистого R5S

[Сборщик](../tools/w3-lab/build_clean.py) готовит локальный комплект для
изолированной платы. Вход — отдельная проверенная ARM64-сборка mihomo
`v1.19.34-warren.2`. Образец команды из корня проекта при наличии этой сборки
в каталоге `.warren-dev/mihomo-patched-new` приведён ниже.

```sh
python3 tools/w3-lab/build_clean.py \
  --engine .warren-dev/mihomo-patched-new/mihomo \
  --output-dir .warren-dev/clean-r5s \
  --check-docker --xray-fixture .warren-dev/mihomo-w0/artifacts/xray
python3 -B tools/w3-lab/check_installer.py
```

Для создания комплекта нужны локальный Go и новый каталог внутри `.warren-dev`.
Сборщик берёт версию и SHA-256 постоянного движка из
`capabilities.data.persistent_lab_engine`. Поле `engine_version` описывает исходную
версию движка для компилятора. Сборщик выбирает из манифеста Warren скрипт расширения,
общие функции установки, три службы procd/загрузки и обработчик остановки firewall,
сверяет их с SUMS, добавляет [install.sh](../tools/w3-lab/install.sh) и два бинарника.
Файлы `manifest.json` и `SHA256SUMS` фиксируют состав
и контрольные суммы. Подпись для публичного распространения в этот этап не входит.

С `--check-docker` [интеграционный тест](lab/clean_bundle_test.go) использует
оба собранных бинарника в Linux ARM64 с отключённой сетью, без каталогов хоста
и сетевых привилегий. На публичном примере с тестовыми реквизитами выполняются
планирование, создание хранилища и проверка поколения. Затем mihomo проверяет YAML
и запускается. Для готовности локального контроллера нужен прямой HTTP 200 на
`/version`, `meta=true` и точная версия. Проверка [неоднозначных ответов и 204](lab/readiness_test.go)
входит в обычные Go-тесты. Доступность выхода подтверждается отдельно.

С `--xray-fixture` сборщик сверяет локальный Xray с engine.lock.json и запускает
дополнительный контейнер без внешней сети. В нём правила [сплита](../docs/warren-next/examples/split/)
проверяются на HTTP-запросах через loopback, локальные DNS и VLESS/Reality.
Xray не входит в комплект. Без этого флага проверка трафика пропускается.
Для [теста оболочки](../tools/w3-lab/check_installer.py) нужен локальный Docker-образ
`alpine:latest`. Загрузка образа отключена. Устройства, системные команды и ответ
ядра в этом тесте имитируются. Обычный `tools/check.sh` Docker не запускает.

### Поставка для OpenWrt

[Сборщик](../tools/w3-lab/bundle_home.py) создаёт `warren.run` и
`warren.run.sha256`. Внутри только компоненты для Linux ARM64 и LuCI.
Пользователь запускает [мастер на OpenWrt](../docs/warren-next/docs/ROUTER_UI.md#установка-с-нуля).
Для сборки из исходников разработчику нужны Go, Python 3.9+, Docker и два
проверенных бинарника для изолированной проверки. Укажите новый каталог результата.

```sh
python3 -B tools/w3-lab/bundle_home.py \
  --engine .warren-dev/cache-integrity/build-v2/mihomo \
  --xray-fixture .warren-dev/mihomo-w0/artifacts/xray \
  --output-dir .warren-dev/w4-home/next
```

Сборщик проверяет разрешённый состав файлов, архитектуру бинарников, контрольные
суммы и содержимое готового установщика. Испытания движка проходят в Docker без
внешней сети. Доступ к оборудованию не требуется.

С версии 0.2.1 [конечный узел можно подключить через транзит](../docs/warren-next/examples/home/README.md#транзит-к-конечному-выходу).
План перечисляет только конечные выходы в `exits` и отдельно показывает связи `via`.
После подтверждённого отката надзор сопоставляет последний результат с PID движка
и идентификатором проверенной операции в каталоге поколения в tmpfs. Если подтверждение
отсутствует или устарело, при смене PID применяется обычное восстановление. LuCI опрашивает состояние фоновой операции на роутере.
Само применение повторно не запускается.

Сборка ядра 0.2.0 добавляет `split check --input-dir DIR --cases FILE` для
[пакетной проверки маршрутов](../docs/warren-next/docs/R5S_HOME_ACCEPTANCE.md).
Матрица привязана к хешу правил и списков. Проверка адресов и реквизитов на реальном
канале выполняется отдельно. Для проверки используйте ту же версию ядра, что и на плате.

Редактор `split edit --input-dir DIR --changes FILE --output-dir NEW` собирает новый
профиль. Пример изменений находится в [changes.json](../docs/warren-next/examples/home/changes.json).
Изменение состава и порядка выходов разрешено внутри привязки. В работающей
установке редактор LuCI проверяет версию состояния перед записью.
Проверка домашнего профиля использует независимые локальные HTTP-порты 1537 и 1538.
Пока проверка приоритетной группы не прошла, её правила направляют запросы в REJECT.
Подробности, границы проверки и порядок активации описаны в инструкции к шаблону.

### Первая установка и сплит

Комплект не содержит Podkop, sing-box, ViVPN, личных списков, реквизитов и привязки.
После проверки SHA-256 запустите на R5S `sh /tmp/warren.run "$LAN_MAC"`.
Откройте «Службы → Warren 2.0» в LuCI. Создайте профиль в мастере.

В таблице ниже приведены внутренние команды стендового комплекта
для [испытаний файлового профиля](../docs/warren-next/examples/split/README.md).
Обычная установка через LuCI выполняет необходимые операции сама.

| Команда в каталоге комплекта | Действие |
|---|---|
| `sh install.sh check` | Проверяет суммы, плату, версию, отсутствие старой установки, штатный fw4, свободное место и зависимости. Ничего не устанавливает |
| `sh install.sh expand` | Только для исходной разметки ext4 на eMMC. Ставит утилиты и запускает штатное расширение через перезагрузки. После завершения проверить размер раздела. Файлы из /tmp нужно будет передать снова |
| `sh install.sh packages` | Запрашивает ip-full и kmod-nft-tproxy у настроенного apk. Совместимость с ядром контролирует пакетный менеджер |
| `sh install.sh install /tmp/private-profile` | Проверяет профиль, размещает службы без автозапуска, проверяет nft и синтаксис движка, готовит кэш, привязку и ревизию 1. Не включает перехват |

Для трёх изменяющих команд задать в окружении `WARREN_TEST_LAN_MAC` по заранее
проверенному адресу br-lan выделенной платы. Перед установкой требуем запас
128 МиБ свободного места на корневом разделе. Это порог установщика для стенда.
Расширение, установка пакетов и применение правил — самостоятельные операции.
Отмена установки не уменьшает раздел и не удаляет пакеты apk.

Первое хранилище создаётся в закрытом временном каталоге на том же разделе.
Только проверенное поколение с рабочей базой FakeIP публикуется переименованием.
При обычном отказе до публикации удаляются собственные ссылки установщика. Если
процесс прерван после записи маркера, повтор `install` с тем же комплектом сверяет
владение по жёстким ссылкам и сохраняет прерванную установку в закрытом каталоге
`/etc/.warren-interrupted.*/partial`. Там могут быть секреты. При отсутствии маркера,
конфликте файлов или уже опубликованном хранилище автоматическая замена запрещена.

После сохранения первого профиля статус должен показать `enabled=false`, пустой active и ревизию 1.
Первое включение требует подтверждения в LuCI. Для лабораторной проверки изменения списков
`split stage --input-dir DIR --expected-revision N` готовит новое поколение
с теми же источником, выходным IP и аппаратной привязкой. Номер для apply брать
из ответа stage. Автозагрузка включается отдельно через `runtime boot-enable`.
Предыдущий успешный вариант можно вернуть через `store stage-previous --root ROOT
--generation ID --expected-revision N`, затем `runtime apply` новой ревизии.
ID берётся из `previous`. Если есть неприменённый кандидат, эта команда отказывается
его затереть. Явное отключение через `runtime recover` возвращает штатную сеть.

## Постоянное хранилище и журнал

`store` работает только с файлами. Оно сохраняет bundle компилятора и отдельный движок,
но не запускает процессы и не меняет сеть. `store apply` отсутствует;
`ready_to_apply=false` и `runtime_verified=false` остаются явными в ответах.
`status` показывает записанное состояние, а не результат проверки работающего маршрута.

```sh
warren-core store init --root /etc/warren/routing-generations
warren-core store stage --root /etc/warren/routing-generations \
  --bundle /path/to/private-compiler-bundle --engine /path/to/mihomo \
  --engine-sha256 SHA256 --engine-build v1.19.34-warren.2 --expected-revision 0
warren-core store status --root /etc/warren/routing-generations
warren-core store verify --root /etc/warren/routing-generations --generation ID
```

`init` создаёт новый приватный каталог и не перезаписывает существующий. `stage` проверяет
manifest, пути, права, размеры и digest bundle; проверяет SHA256 движка и запас места.
Build label задаёт вызывающая сторона: это не проверка версии исполняемого файла или
происхождения сборки. Такие проверки остаются обязанностью платформенного адаптера.
На каждой публикации выдаются новый ID и непрозрачный `credential_revision`; секреты и
digest приватных конфигов в ответ не попадают. CAS по `--expected-revision` и `flock`
исключают публикацию поверх устаревшей revision и одновременную запись.

| Путь внутри root | Назначение |
|---|---|
| state.json | Desired/active/previous, revision, фаза незавершённой операции и последний результат |
| generations/ID/ | Приватный manifest, immutable bundle в engine/, ссылка bin/mihomo |
| objects/SHA256/mihomo | Одна копия движка на digest, права 0500; поколения используют hardlink |
| staging/ | Временные артефакты до публикации |
| cache/ | Отдельное место для изменяемого состояния будущего runtime |

Каталоги имеют права 0700, приватные файлы — 0600. Запись состояния использует fsync
файла, rename и fsync каталога; публикация артефактов предшествует ссылке на них из
state.json. При неподтверждённом fsync возвращается код 5: нужно открыть и сверить
состояние, а не повторять изменение вслепую. Осиротевшее поколение не становится active
автоматически. `store prune` сохраняет desired/active/previous и ссылки журнала; чужие
поколения и неизвестные объекты не удаляет. Ручной prune может удалить старое поколение,
которое только сохранялось через stage и не входит в эти ссылки.

`core/state.Coordinator` описывает apply → hold → switch → probe → commit и откат.
Backend обязан выполнять изолированную проверку конфига, независимо удерживать защиту,
запускать движок без записи в immutable bundle и проверять фактический маршрут.
Без такого backend координатор отказывается работать. Перед переключением сохраняется
intent; незавершённый apply после открытия журнала консервативно откатывается к прежнему
active. Двойной отказ сохраняет hold/unknown и не вызывает Disable автоматически.
Только явный Recover записывает намерение снять защиту. Записанный `protection` — результат
прошлого вызова backend, а не непрерывное наблюдение за nft/process.

Изолированный native backend журнала и экспериментальный boot guard описаны ниже.
Офлайн-тесты переходов используют fake backend и прерывания в контрольных точках.

2026-12-10 добавлены настоящие дочерние процессы с SIGKILL на шести границах
записи: создание temp, write, file fsync, close, rename и directory fsync.
Тестовый backend хранит имитацию kernel state вне убиваемого процесса; проверяются
исход reconcile, освобождение flock и отказ принимать оставшийся temp как journal.
Неподтверждённая публикация intent теперь вызывает Hold перед возвратом ошибки.
Fault hooks приватны для пакета и не доступны через runtime CLI/config/environment.
Это проверка смерти процесса, не физического отключения питания между fsync.
Код — [state/process_test.go](state/process_test.go).

## Автоматические проверки W3

На тестовом R5S внешний наблюдатель сохраняет ожидаемое состояние на другой машине,
проверяет SSH-ключ, прямой LAN, плату и установку, затем сам инициирует перезагрузку.
Для штатного старта используется обычный reboot. Для внезапного прерывания записи
используется SysRq-b без предварительного sync. Это сбрасывает всю плату, поэтому такие
тесты запускаются только на выделенном стенде. Наблюдатель ждёт новый boot ID, сверяет
журнал, защиту, автозапуск и исходные файлы. Пакетные проверки требуют отдельного
непрерывного наблюдения на выходе. Для подтверждения потери питания нужен физический тест.

- [Матрица журнала](state/reset_matrix_test.go) запускается в отдельном тестовом бинарнике
  пакета state с `-test.run='^TestJournalResetMatrix$' -test.v`. Каталог `TMPDIR` должен быть
  приватным, постоянным, с абсолютным путём и именем `w3-reset-matrix`. В режиме
  `WARREN_W3_RESET_MATRIX=arm` дождаться `W3_RESET_READY` и сохранить JSON после пробела
  за пределами роутера. После сброса в режиме `verify` подать этот массив через stdin
  с тем же TMPDIR. Проверяются 9 фаз × 6 границ, настоящий Store и модель состояния сети.
  Записи делят один ext4, поэтому fsync других процессов может закрепить rename.
- [Восстановление без WAN](state/native_power_test.go) использует реальный OpenWrt.
  Флаг `WARREN_W3_RECOVER_FROM_HOLD=1` разрешён только для явного recover из hold
  с активным guard, закрытой пересылкой, включённой защитой загрузки и проверенным
  исходным выходом. Перед сбросом сверить ID из `CUT_READY` с журналом и наличие S99.
  После загрузки проверить тот же ID в recovered, отсутствие pending и core_disable_pending,
  штатные правила, файлы и отсутствие ссылок автозапуска Warren.
- [Проверка выхода](lab/native_exit_test.go) в тестовом бинарнике lab запускается с
  `-test.run='^TestW3NativeExit$' -test.v`. Требуется работающий перехват без автозагрузки
  и отдельная точная копия текущего bundle с ID в `WARREN_W3_EXIT_CANDIDATE`.
  `WARREN_W3_NATIVE_EXIT=reject-first` меняет ожидаемый адрес первой проверки кандидата
  в памяти. `reject-both` делает то же при откате. `timeout-first` возвращает таймаут
  первой попытки. Успешный ответ всегда проходит настоящую HTTPS-проверку.
  Эти тесты меняют состояние стенда. Между запусками наблюдатель заново проверяет
  рабочий выход, в конце выполняет явный recover и сверяет исходные настройки.

Все три теста пропускаются по умолчанию. Тестовые бинарники сами не перезагружают
роутер.

### Повтор матрицы с Mac

[Наблюдатель](../tools/w3-lab/reset_matrix.py) рассчитан на подготовленный R5S
с отключённым runtime, прямым Ethernet, известным ключом SSH и корнем ext4.
В `/etc/warren-w3-fault-lab` на стенде нужны `core/state/`, копия публичных примеров
`docs/warren-next/examples/` с сохранением пути и тестовый бинарник пакета state
`reset-matrix.test` для Linux ARM64. Профиль в приватной `.warren-dev/` содержит
JSON-поля `lan` (IPv4 платы), `interface` (интерфейс Mac), `test_sha256` (хеш локальной
сборки) и `identity_sha256` (SHA-256 от MAC br-lan и installation из state.json через один
пробел без перевода строки). Привязку сверяют заранее на выделенной плате.

```sh
python3 tools/w3-lab/reset_matrix.py --profile .warren-dev/r5s.json --sysrq-once
```

Команда инициирует один аварийный сброс только после проверки 54 точек ожидания,
PID теста, boot ID, неизменности журнала и записи данных наблюдателя на Mac.
При неизвестном результате повторная команда сброса не отправляется. Результаты
остаются в `.warren-dev/reset-matrix/`, каталоги стенда — в `/etc/warren-w3-fault-lab/run-*/`.

## Физические проверки журнала

`state/native_power_test.go` использует настоящий `lab.PersistentBackend` и Coordinator.
Пауза writer подключается через `export_test.go` только в тестовом executable, production
бинарник её не содержит. Обычный offline `go test ./...` пропускает ручной сценарий.
Сборка: из `core/` выполнить `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c
-o ../.warren-dev/state-power.test ./state`; executable хранится только в dev-артефактах.

Перед запуском оператор стенда должен подготовить внешний пакетный observer и positive
controls, закреплённую плату, подтверждённый active/boot-enabled runtime и отдельный staged
кандидат. Для первого случая используется точная копия работающего bundle, без новых
секретов/endpoint. Команда тестового executable требует явных переменных:

```sh
WARREN_W3_PHYSICAL_OPERATION=apply \
WARREN_W3_PHYSICAL_PHASE=guarded \
WARREN_W3_PHYSICAL_BOUNDARY=file-synced \
/etc/warren-w3-fault-lab/state-power.test \
  -test.run='^TestW3NativePowerBoundary$' -test.timeout=0 -test.v
```

`CUT_READY` означает паузу **после** выбранной границы. Вывод передаётся наблюдателю
по SSH; marker на проверяемом ext4 не записывается и лишний sync не меняет измерение.
Writer остаётся на паузе без срока автоотмены до отключения питания либо явной отмены
оператора. Не запускать unattended и не выключать питание до подтверждения готовности
наблюдения. Состояние теста и старый FakeIP нужно сохранить на отдельной машине.

После включения проверяют смену boot ID, native guard/capture/ready, journal/generations,
допустимый rollback/commit, прежний FakeIP и отсутствие прямых canary-пакетов, затем делают
явный recover и положительный контроль. Само возвращение SSH не является pass.
Границы: `created`, `written`, `file-synced`, `closed`, `renamed`, `directory-synced`.
Фазы apply: prepared/guarded/switching/verifying/committed; rollback:
rolling_back/rolled_back; recover: recovering/recovered. Для rollback нужен отдельно
подготовленный кандидат с проверенным отказом post-check. Один cycle не принимает всю
матрицу и не заменяет физический обрыв записи mutable cache. Статусы — только в Milestone 23.

## Переключение постоянных поколений на стенде

`runtime` подключает `core/state.Coordinator` к procd/nft/policy routing на явно привязанном
тестовом OpenWrt. Единственный native root — `/etc/warren/routing-generations`.
Привязка `platform.json` создаётся отдельно через `runtime bind --root ROOT --config FILE`;
вход — приватный JSON 0600 без `installation`, с полями:
`version=1`, `wan_interface`, `expected_wan_mac`, `lan_ip`, `lan_prefix`, `interfaces`,
`sources`, `probe_group` и одно из `expected_egress_ipv4` / `expected_egress_ipv4s`.
Первое поле — прежний одиночный адрес, второе — явный набор из 1–16 разных публичных IPv4
для выхода через существующий балансирующий hop. Неизвестный адрес отвергается;
одновременные непустые поля запрещены. Installation добавляется из хранилища.
Binding не перезаписывается; WAN/ingress/MAC, scope и конфликты ресурсов проверяются.
Смена scope требует отдельной будущей миграции; stage сам по себе привязку не меняет.

До тестов загрузки без WAN нужна стабильная аппаратная привязка:
`runtime pin-device --root ROOT --expected-revision N`. Команда работает только при
disabled/no-pending и совпавшем исходном live WAN MAC, под общим writer lock/CAS.
Она атомарно добавляет SHA256 идентификатора платы из device tree в приватный binding;
замена ранее закреплённой платы запрещена. Serial и fingerprint не выводятся в status.
`device_identity_mode` показывает `hardware-pinned` либо прежний `wan-mac-legacy`.
Закреплённая плата допускает status/supervise/recover до настройки WAN: на R5S raw MAC
eth0 без netifd отличается от настроенного. Apply и boot-enable сохраняют проверку
исходного WAN MAC и ingress. Старые bindings без fingerprint сохраняют прежнюю проверку;
pin не меняет journal, scope или allowlist и не является аттестацией firmware.

Admission проверяет не только UCI flow_offloading, но и kernel nft inventory.
Любая существующая flowtable или ошибка чтения inventory блокирует apply до Hold;
Warren не удаляет чужие flowtables. Поле `kernel_flow_offload` в status принимает
`absent`, `present` или `unknown`. Отсутствие UCI-флага само по себе не доказывает,
что ранее настроенный offload исчез из ядра.

Перед использованием нужно установить [payload/warren-routing-engine.init](../payload/warren-routing-engine.init)
через `warren_install_payload`, chmod 755, **без enable**. Затем:

```sh
warren-core runtime apply --root /etc/warren/routing-generations --expected-revision N
warren-core runtime status --root /etc/warren/routing-generations
warren-core runtime check-exit --root /etc/warren/routing-generations
warren-core runtime reconcile --root /etc/warren/routing-generations
warren-core runtime recover --root /etc/warren/routing-generations --expected-revision N
```

Этот backend принимает числовые IPv4 endpoints, закреплённый `v1.19.34-warren.2`/SHA256
и результат `split install`, `split stage` либо `lab prepare` с LAN DNS и persistent FakeIP,
без bootstrap listener. Из YAML компилятора в рабочую копию добавляется HTTP listener
127.0.0.1:1537, закреплённый за `probe_group`. Это адаптер доверенного приватного bundle
на стенде, не универсальный импорт произвольного YAML. Стандартный offline bundle
с loopback DNS не становится применимым только от вызова store stage.

Проверка `-t` идёт в отдельной временной копии. Apply сохраняет intent, включает hold,
останавливает прежний процесс и дожидается его выхода. Только затем запускает новый
через procd. Все рабочие файлы находятся под `/var/run/warren-w3/INSTALLATION/ID/`,
а cache.db — в постоянном cache/ с правами 0600. Движок не меняет generation bundle;
общий FakeIP cache не открывается проверкой синтаксиса кандидата.
Путь Unix socket укладывается в лимит Linux даже с обоими полными ID.

Post-check проверяет procd command/PID, версию через приватный Unix socket, HTTPS
через фиксированную группу и допустимый набор IPv4 выхода, guard и точные kernel tuples.
Пока listener запускается, отсутствие ответа допускает ограниченный повтор.
Полученный IP вне разрешённого набора или несколько строк `ip=` сразу прерывают
проверку этого поколения. Успех следующего запроса не может скрыть чужой выход.
Для возврата на предыдущее поколение проводится независимая проверка с тем же
ограничением. Прямого fallback в HTTP transport нет. Только после проверок
устанавливается capture, forward guard остаётся.
Проверка выхода не доказывает путь клиента: LAN проверяется отдельным аппаратным тестом.
`check-exit` не меняет nft; `status` показывает записанный journal и текущую готовность API,
а не непрерывно подтверждённую работоспособность всех приложений.

Ресурсы перехвата переиспользуют W2 (`warren_w2`, mark 0x40000000, table 602,
priority 11000, proto 186), но с отдельным W3 installation tag. W2 и W3 одновременно
не активируются. Чужие table/service и drift mark/mask/route/protocol отвергаются.
Для inventory маршрутов используется `ip -N`: символическое имя `bgp` означает тот же
proto 186. Нельзя принимать любой local route только по совпадению номера table.

Прерывание apply оставляет journal и guard; явный reconcile консервативно восстанавливает
старый active. Отказ кандидата с успешным rollback возвращает 4; двойной отказ — 5 и hold.
Только recover снимает ресурсы и launch marker. Временный endpoint fault не входит в
управляемую таблицу: иначе её атомарная замена сама сняла бы инъекцию отказа.

Без отдельного `boot-enable` эта команда по-прежнему не устанавливает boot-защиту:
перед reboot такого runtime нужен recover. Для постоянной защиты используется следующий
адаптер. Обычный fw4 reload/restart и ручной reconcile проверены отдельно.

## Ранняя защита и supervisor

На изолированном R5S дополнительно устанавливаются через `warren_install_payload`:
`warren-routing-guard.init` → `/etc/init.d/warren-routing-guard`,
`warren-routing-core.init` → `/etc/init.d/warren-routing-core`,
`warren-routing-firewall-stop` → `/usr/libexec/warren-routing-firewall-stop` (все 0755).
После успешного apply:

```sh
warren-core runtime boot-enable --root /etc/warren/routing-generations --expected-revision N
```

Это отдельное изменение платформы, только для тестового роутера. Записываются private
`boot/manifest.json` и `boot/guard.nft`, owned fw4 include в ruleset-post, блок в конце
`/etc/sysctl.conf`, одна замена вызова `fw4 flush` в vendor firewall init. Оригиналы
сохраняются в приватном boot manifest до первой правки; later edits не перетираются.
При прерывании phase `preparing` можно повторить операцию. Чужой include/marker,
изменённые pins или неоднородные per-interface forwarding-настройки отвергаются.
Файлы и их режим доступа публикуются вместе через fsync/rename/fsync родителя.

Порядок на проверяемом образе: S11 применяет forwarding=0 для IPv4 и IPv6,
S18 загружает статический guard без Go/Mihomo, S19 fw4 загружает такой же hold,
S20 поднимает сеть, S99 запускает core под procd. При отказе S18/S19 ядро продолжает
блокировать L3-транзит, а локальный LAN-доступ сохраняется. Forwarding открывается только
под общей блокировкой операций после нового успешного Hold с проверенным владельцем.
Затем journal reconcile запускает известное поколение, проверяет выход и включает capture.
Ни readiness marker, ни записанное `protection=active` не заменяют эту процедуру.

Forwarding fallback временно затрагивает **весь L3-транзит роутера**, включая источники вне
scope. Это аварийный режим платформы; обычный nft guard остаётся scoped. Первоначальные
forwarding/accept_redirects сохраняются и восстанавливаются после guard или explicit recover.
Нельзя считать этот адаптер проверенным на произвольном образе/порядке init: vendor файлы
sysctl/netifd/fw4 и payloads закрепляются локальными pins, drift блокирует открытие трафика.
Происхождение установленной прошивки по release string не аттестовано; production-поставка
и обновление платформы остаются отдельной задачей.

fw4 include сбрасывает capture в hold в **одной nft-транзакции**, без промежутка между
удалением и созданием таблицы. Штатный `firewall stop` на этом образе делает глобальный
flush: обёртка сначала закрывает kernel forwarding и записывает stop intent под отдельным
flock. Supervisor уважает этот intent. Если fw4 не создал таблицы при загрузке и stop не
запрашивался, supervisor выполняет `fw4 restart`, чтобы убрать stale fw4.state.
Прямой root `nft flush ruleset` / `fw4 flush`, сторонний writer и изменение ядра вне
контролируемого обновления не входят в гарантию.

Supervisor один на installation (`supervisor.lock`), проверяет API/PID, capture, точные
kernel tuples, WAN и fw4. Здоровые пробы не обновляют journal; сбои дают ограниченный
backoff. Запуск/потеря PID/capture, WAN reconnect и pending journal вызывают reconcile.
Stop/crash core не вызывают Disable. Ошибки native Activate/Probe оставляют диагностический
`last-failure.json` в приватном tmpfs, без YAML/credentials и сырого вывода engine.

### Завершение явного recover

Для установки с boot-enable сохранённое намерение `recovering` имеет приоритет
над проверками WAN и готовности mihomo. Supervisor подаёт ID операции координатору.
Координатор заново читает журнал под блокировкой записи. Устаревший запрос не
может снять защиту или применить маршрут вместо новой операции.

1. Пока отключение не выполнено, сохраняется возможность запуска S99. Платформа
   подтверждает наличие таблицы fw4 под блокировкой остановки firewall перед
   возвратом forwarding. При явной остановке fw4 и отсутствии таблицы остаются
   защита и намерение. Пропажа WAN сама по себе не препятствует восстановлению.
2. Платформа проверяет владельца ресурсов, возвращает исходные файлы,
   отключает ранний guard и записывает `disarmed` с `core_disable_pending=true`.
   После удаления оставшихся ресурсов координатор записывает `recovered` с тем
   же ID и синхронизирует каталог журнала. Разрыв до публикации оставляет
   `recovering`, при повторе допустимы уже восстановленные файлы.
3. Только после фиксации результата платформа отключает автозапуск S99,
   синхронизирует каталог rc.d и снимает признак незавершённой очистки.
   Если результат уже опубликован, повторная сверка синхронизирует каталог
   состояния и завершает только очистку. Она не перезапускает движок и не
   меняет сеть. После сбоя этого шага `runtime status` показывает
   `core_disable_pending`. Для явного повтора используется `runtime reconcile`.

Поведение после отключения питания требует отдельной проверки на R5S. Если
прежняя сборка уже удалила S99 и процесс остановлен, обновление бинарника само
по себе не запустит сверку. Нужен явный reconcile после проверки журнала.

`runtime status` отделяет recorded_state от `capture_present`, `engine_ready`,
`boot_protection_armed/valid`, `forwarding_fallback_closed`. `cold_boot_guarantee=false`
остаётся границей экспериментальной приёмки, а не признаком отсутствия механизма защиты.
Эти поля не доказывают доступность всех приложений, IPv6-аплинка или максимальную скорость.

`boot_conflicts` перечисляет фиксированные имена конфликтующих ресурсов и причины
(`content-drift`, `metadata-drift`, `unavailable`, `pin-drift`, `invalid`), без содержимого
системных файлов и OS-ошибок. Для собственных sysctl/firewall/include проверяются также
тип, владелец и точные права. При конфликте recover сохраняет защиту и pending intent;
никакой из восстанавливаемых файлов не меняется до полной предварительной проверки.
Повтор preparing также сначала проверяет весь набор, включая существующий private guard.
Уже завершённые шаги recover (исходные bytes и удалённый include) допускаются при повторе;
повреждение самого сохранённого guard не блокирует явный recover через независимый live Hold.

`dns_scope` явно показывает `managed-ingress-dnat`, listener/источники/интерфейсы и
`capture_active`. Поле `system_dnsmasq_owned=false` означает, что этот native backend
не пишет UCI/config dnsmasq. Forwarding dnsmasq сохраняется отдельно; DNS управляемого
ingress при активном capture следует поколению mihomo. Его изменение не считается
правкой owned boot-файла. Это описание границы владения, а не обещание совместимости
со всеми DNS-пакетами и портами.

Явный recover останавливает engine, снимает собственные правила, disarm-ит boot,
возвращает исходные sysctl/firewall init и выключает boot links. Живой supervisor после
этого остаётся бездействующим; его можно остановить через init. Fallback повторно читает
свежий journal под writer lock, поэтому старая ошибка не закроет stock после recover.
Следующий manual apply
не включает boot автоматически.


## Повреждение и потеря FakeIP-кэша

Текущий native pin — `v1.19.34-warren.2`. Предыдущая сборка с исправленным allocator
могла удалить некорректный cache и начать новый. Новый cache init сохраняет исходный файл;
Warren до запуска проверяет его отдельным `-warren-cache-check` процессом движка
(read-only bbolt check, без listeners/конфига, timeout 12 секунд со стороны core).
Проверка выполняется после остановки прежнего writer под общим operation.lock.
Неподтверждённый check, panic или timeout сохраняют hold. Core остаётся на stdlib.

Перед первым `-warren-cache-init` долговечно создаётся `cache/identity.json` с installation.
После этого missing/zero/corrupt cache не становится новой установкой. Если оборвалась
сама первая инициализация, повтор также требует ремонта. Для перехода с предыдущего
стендового образа можно принять существующую проверенную базу записанного active;
утраченная база действующей установки автоматически не создаётся.

До capture требуется свежая DNS/FakeIP-выдача через конкретный LAN listener 1053,
а до/после post-check — прежняя symlink-связь с постоянным файлом. Supervisor дополнительно
проверяет эту связь и DNS-ответ постоянного служебного имени. Здоровые пробы используют
закэшированное имя и не требуют новых аллокаций каждую секунду; отсутствие записи cache
и journal подтверждено на стенде. `runtime status.cache_identity_valid` сообщает только
о marker/метаданных/связи файла, не о полной структурной проверке открытой базы.

На R5S проверены empty, invalid meta pages и missing после SIGKILL/остановки writer,
при уже установленном guard. Ремонт — точный возврат приватной резервной копии под lock;
после него supervisor восстановил active и клиентский старый FakeIP. Если копии нет,
не обещаем восстановить старую адресацию: hold сохраняется, явный recover возвращает stock.
Встроенной команды безопасного сброса/перенумерации ещё нет. Изменённый файл не хранит
историю сам по себе; поколения YAML не восстанавливают mutable cache.

Это частичная проверка T17, без физического снятия питания во время записи cache.db,
произвольного bit rot или бесшовного сохранения существующих TCP-сессий.
Предыдущие аппаратные отчёты относятся к указанным в них версиям; автоматический upgrade
и межверсионный rollback остаются объёмом W6. Новый pin не означает принятие старого
движка для запуска через текущий native backend.

## Изолированный аппаратный стенд

`lab` не принимает offline `plan.json` как разрешение на применение. Он готовит отдельный
приватный bundle и проверяет идентичность устройства по WAN MAC, наличие LAN IP/ingress,
неизменность артефактов, версию и синтаксис движка, отсутствие PodkopTable, flow offload
и конфликтов policy routing. Для DNS endpoint дополнительно передаётся
`--endpoint-address ID=IPv4`: до применения root проверяет A-ответ по явным bootstrap DNS
модели. Он должен совпадать с единственным замороженным адресом. Drift/multi-A отвергаются
до создания guard; инъекция отказа блокирует этот точный IP. Это preflight snapshot,
а не непрерывное наблюдение DNS или поддержка динамического пула адресов.

Подготовка на компьютере не меняет сеть. Нужны фактическая модель стенда, защищённые
credentials и проверенный Linux ARM64 mihomo; upstream pin — engine.lock.json,
стендовый патч и сборка — engine-patches.lock.json; документальные
адреса примера нельзя использовать для выхода в интернет.

```sh
.warren-dev/w2/warren-core-host lab prepare \
  --home "$PWD/.warren-dev/w2/lab-home-new" \
  --config /path/to/private/model.json \
  --lists-dir /path/to/private/lists \
  --credentials-dir /path/to/private/credentials \
  --engine /path/to/verified/mihomo \
  --engine-sha256 6c35c07d46be9b1fc49ba12789488a5a211089cd31dc13443b3c5663d0c327f4 \
  --engine-version v1.19.34-warren.2 \
  --wan-interface eth0 --expected-wan-mac "$LAB_WAN_MAC" \
  --lan-ip "$LAB_LAN_IP" --lan-prefix "$LAB_LAN_PREFIX"
```

Новый bundle включает `bin/mihomo`, `engine/` и закрытый `lab-spec.json` с manifest.
Отдельно положить собранный Linux ARM64 core в `bin/warren-core`; проверить digest после
передачи по SSH. Каталог с правами 0700 размещается на тестовом роутере как
`/tmp/warren-routing-lab`. Payload `warren-routing-lab.init` устанавливается через
`warren_install_payload` и запускается вручную; основной installer его не активирует.
Для ядра устройства нужны `kmod-nft-tproxy` и `ip-full` с совпадающим kernel ABI.

```sh
# Только на выбранном тестовом OpenWrt; перед apply проверить stock uplink с LAN.
/etc/init.d/warren-routing-lab start
/tmp/warren-routing-lab/bin/warren-core lab status --home /tmp/warren-routing-lab
/tmp/warren-routing-lab/bin/warren-core lab recover --home /tmp/warren-routing-lab
/tmp/warren-routing-lab/bin/warren-core lab apply --home /tmp/warren-routing-lab
# Отдельная инъекция отказа внешнего канала:
/tmp/warren-routing-lab/bin/warren-core lab fault-on --home /tmp/warren-routing-lab
/tmp/warren-routing-lab/bin/warren-core lab fault-off --home /tmp/warren-routing-lab
# Явное восстановление stock-пути снимает защиту этого стенда:
/tmp/warren-routing-lab/bin/warren-core lab recover --home /tmp/warren-routing-lab
/etc/init.d/warren-routing-lab stop
```

Procd ведёт отдельные процессы core/mihomo. Управление идёт по `core.sock` (0600 внутри
0700): GET `/status`, POST `/apply`, `/recover`, `/fault/on`, `/fault/off`. CLI требует root.
Если core недоступен, `recover` выполняет тот же узкий откат самостоятельно; файловая
блокировка сериализует операции между процессами. Recover проверяет идентичность
устройства и владение ресурсами, но не требует существования/готовности ingress или DNS.
Это позволяет восстановление после исчезновения AWG. Ошибки команд не раскрывают их вывод;
ошибка проверки YAML сохраняется только в приватный `syntax-error.log`.

Ресурсы стенда: `inet warren_w2`, mark/mask `0x40000000`, table 602, rule priority 11000,
route protocol 186. Перед policy routing включается независимый forward guard; затем
TCP/UDP захватываются в TProxy 1536. DNS только выбранных ingress/source DNAT-ится на
LAN IP:1053. Router-origin bootstrap не перехватывается, dnsmasq forwarding не меняется.
Guard блокирует прочий внешний IPv4 managed-источников и весь forwarded IPv6 выбранных
ingress; локальное управление остаётся доступным. Ошибка применения оставляет guard.
Recover удаляет только принадлежащую этому bundle таблицу и точные rule/route tuples.

В lab включён `profile.store-fake-ip`. У исходного v1.19.34 этого недостаточно после
SIGKILL: позиция allocator сохраняется при штатном shutdown, и старые адреса могут потерять
имя либо получить другое назначение. Стендовый v1.19.34-warren.2 пишет обе стороны mapping
и checkpoint одной транзакцией до DNS-ответа; при ошибке записи возвращает SERVFAIL.
Патч остаётся в отдельном движке: Go-зависимостей mihomo в Warren нет. Точная сборка
проверяется по SHA и версии из lab-spec, отображается в `engine_build`. Без явной
`--engine-version` поддерживается исходная версия для сравнительных проверок.

Runtime `cache.db` не входит в неизменяемый manifest и находится в `/tmp`: это не гарантия
после reboot и не восстановление уже повреждённого cache старой версии. Обычный offline
компилятор сохраняет прежний `store-fake-ip=false`.

Для bootstrap `--bootstrap-group ID` добавляет HTTP listener **127.0.0.1:1537**, жёстко
направленный в проверенную группу. Он позволяет получить список до LAN capture и без
rule providers. По умолчанию listener отсутствует. Стендовый порядок: отдельная модель
без списков → явный proxy fetch → проверка/компиляция локальных snapshots → новый bundle
с полными правилами → apply. Это проверенный dev-процесс, не фоновый менеджер подписок.
Если группа недоступна, bootstrap не переходит на DIRECT. Для повторения аппаратного
AWG-сценария требуется сначала подготовить отдельный ingress: его временная конфигурация
после проверки удаляется.

`engine_ready` означает ответ pinned версии по engine socket; `interception` — наличие
собственной таблицы и phase active. Это не end-to-end health check. Холодный старт,
переход поколений, восстановление после fw4/WAN reload и обновление реализуются отдельно.
Не включать этот `/tmp`-сервис в автозагрузку.
