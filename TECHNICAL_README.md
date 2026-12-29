# Warren: технический README

Этот документ хранит технические детали проекта, milestones разработки, политику версий и внутренние сценарии проверки. Основной пользовательский обзор находится в [README.md](README.md).

## Направление проекта

Центр оркестрации — роутер на OpenWrt. Пользователь должен иметь возможность зайти на роутер по SSH, запустить один entrypoint и дальше выполнить настройку роутера, Podkop, VPS, AmneziaWG, QoS, Telegram-бота, диагностики и Remote Admin из меню Warren.

Проект остаётся на `sh` и развивается в сторону модульной структуры вместо одного большого скрипта.

Поддерживаемые семейства OpenWrt:

- OpenWrt `25.x` — ожидается `apk`; основная и единственная тестируемая платформа (сейчас `25.12.5`);
- OpenWrt `24.x` — ожидается `opkg`; код поддержки сохранён, но с 2026-09-25 E2E и live regression на `24.x` не проводятся (`tools/test-e2e.sh` принимает только `--fw 25`).

Обновление прошивки: `kmod-amneziawg` собирается под точное ядро релиза. Новый point-release (например, `25.12.6` с ядром `6.12.108` вместо `6.12.94`) можно брать только после появления соответствующего релиза в `Slava-Shchipunov/awg-openwrt` и прогона E2E; затем поднять `WARREN_OPENWRT_PINNED_RELEASE` в `lib/versions.sh` и положить образ в `tools/os/`.

Patch-версия OpenWrt сама по себе не считается глобальным стоп-фактором. Исключение — компоненты, где версия напрямую связана с ABI, API или протоколом.

## Текущая модульная структура

Целевая структура:

```text
warren.sh
bootstrap.sh
lib/common.sh
lib/versions.sh
lib/ui.sh
lib/state.sh
lib/basic.sh
lib/podkop.sh
lib/vps.sh
lib/amnezia.sh
lib/amneziawg.sh
lib/tg_bot.sh
lib/qos.sh
lib/remote_admin.sh
lib/usb_modem.sh
```

Ответственность модулей:

- `warren.sh` — основной entrypoint и orchestrator.
- `bootstrap.sh` — backward-compatible wrapper.
- `lib/common.sh` — logging, retries, helpers, command wrappers.
- `lib/versions.sh` — critical dependency policy, version pins, OpenWrt family checks и AmneziaWG release resolution.
- `lib/ui.sh` — banner, terminal reset/clear, prompts, menus, summaries.
- `lib/state.sh` — state files, temporary JSON payload, cleanup, resume logic.
- `lib/basic.sh` — базовая подготовка OpenWrt и пакетная логика.
- `lib/podkop.sh` — установка и интеграция Podkop.
- `lib/vps.sh` — подключение к VPS, probing, setup и extraction generated config.
- `lib/amnezia.sh` — orchestration приватного доступа.
- `lib/amneziawg.sh` — установка AmneziaWG, server setup и управление клиентами.
- `lib/tg_bot.sh` — Telegram control bot для Podkop и AmneziaWG clients.
- `lib/qos.sh` — traffic shaping и policy profiles.
- `lib/remote_admin.sh` — Remote Admin bootstrap, router agent, VPS helper и tunnel orchestration.
- `lib/usb_modem.sh` — будущие modem-related flows.

## Где Warren хранит данные

Постоянные данные Warren на роутере:

- `/etc/warren` — конфиги, state и VPS-отчёты;
- `/root/warren` — логи и диагностические файлы.

Важные пути:

- VPS-отчёты: `/etc/warren/vps/reports`;
- SSH-ключи для VPS: `/etc/warren/vps/keys`;
- диагностика: `/root/warren/warren-diagnostics`;
- SNI-кандидаты на роутере: `/etc/warren/sni-checker/sni-candidates.txt`;
- SNI-отчёты на роутере: `/etc/warren/sni-checker/reports`.

## Локальные артефакты и быстрые проверки

Firmware (`tools/os`), E2E-прогоны (`tools/test-runs`), diagnostics и generated bundles не являются исходным кодом и игнорируются Git. E2E создаёт каталоги с правами `0700`, файлы с правами `0600` и маскирует proxy links, пароли и API tokens в копии Warren log. Скопированный `vps-report.txt` остаётся приватным локальным файлом и может содержать рабочие доступы.

`.warren-router-upload` больше не является второй tracked-копией исходников. Одноразовый upload bundle строится из актуального tree:

```sh
sh tools/build-router-upload.sh
```

Все проверки, не требующие роутера или сети:

```sh
sh tools/check.sh
```

В них входят syntax checks (sh/bash/python), проверка runtime-манифеста, 51 POSIX shell regression check для version policy, config parser, state, URL generation, Podkop runtime health, Remote Admin lifecycle, retry/integrity, security hardening, Watchdog state machine и graceful OpenWrt policy, а также проверка сборки upload bundle.

## Управление версиями и зависимостями

Warren не пинит все OpenWrt-пакеты. Большинство пакетов (`curl`, `wget`, `ca-certificates`, `qrencode`, `tcpdump`, LuCI runtime и другие) должны ставиться штатным пакетным менеджером текущего OpenWrt.

Критичные компоненты:

- `OpenWrt` — аппаратный E2E пинит проверенный образ NanoPi R5S `25.12.5` и его SHA256; rolling `SNAPSHOT` не считается совместимым, пока для его точного ядра нет AWG-пакетов.
- `Podkop installer` — Warren пинит installer на release `0.7.21` и проверяет SHA256, но не управляет зависимостями Podkop.
- `3x-ui` — Warren пинит release `v3.9.0` и SHA256 installer, потому что setup зависит от API, путей панели, SQLite/API token и Reality inbound behavior.
- `AmneziaWG` — Warren использует внешний источник `Slava-Shchipunov/awg-openwrt`, потому что готовых official OpenWrt packages в текущем flow нет.
- `Warren bundle` — `warren.sh`, `lib/*.sh`, LuCI controller/view/menu/ACL и runner должны быть одной совместимой версии.
- `Remote Admin bundle` — router agent, VPS helper и Mac control script должны говорить одним protocol version.

`sing-box` и `xray` не пинятся как отдельные пакеты Warren. Их ставят Podkop или `3x-ui`. Warren проверяет поведение:

- запущен ли `sing-box`/`xray`;
- проходит ли `sing-box check` для конфига;
- доступна ли генерация Reality keys через `sing-box generate reality-keypair`, bundled `xray x25519` или system `xray x25519`.

### AmneziaWG exact/fallback policy

AmneziaWG — самый чувствительный к версиям компонент, потому что `kmod-amneziawg` зависит от OpenWrt release, kernel build, architecture и target/subtarget.

Основной путь:

1. Warren определяет `DISTRIB_RELEASE`, arch и target/subtarget роутера.
2. Warren выбирает release `Slava-Shchipunov/awg-openwrt` строго как `v${DISTRIB_RELEASE}`.
3. Warren проверяет наличие всех нужных пакетов до установки:
   - `kmod-amneziawg`;
   - `amneziawg-tools`;
   - `luci-proto-amneziawg` для AWG 2.0;
   - `luci-app-amneziawg` только для старого AWG 1.0 path.
4. Только если весь комплект найден, Warren начинает установку.

Проверка наличия идёт через `wget --spider` (пакеты не скачиваются) с тремя попытками `0s/5s/15s`: сразу после перезапуска Podkop DNS/маршрутизация могут быть недоступны несколько секунд, и временный сбой не должен уводить resolver на fallback.

Fallback path:

- fallback разрешён только внутри той же OpenWrt family **и только если релиз-кандидат собран на том же ядре**, что и роутер (`uname -r` против `linux_kernel.version` из `downloads.openwrt.org/releases/<rel>/targets/<target>/<subtarget>/profiles.json`); в `25.12.x` ядро меняется в каждом point-release, поэтому на практике работает только exact;
- `24.x` никогда не fallback-ится на `25.x`;
- `25.x` никогда не fallback-ится на `24.x`;
- сначала пробуются ближайшие меньшие или равные patch-релизы;
- потом пробуются ближайшие более новые patch-релизы;
- в shell режиме Warren спрашивает подтверждение;
- в LuCI режиме Warren пробует fallback автоматически и пишет решение в log;
- force-install не используется: если `opkg`/`apk` отвергает `kmod-amneziawg`, установка останавливается.

## Когда выполняются проверки

При старте Warren:

- загружается `lib/versions.sh`;
- выставляются default pins для Podkop installer и `3x-ui`, если пользователь не задал env override.

Во время basic setup:

- проверяется, что OpenWrt family поддерживается;
- проверяется соответствие package manager: `24.x/opkg`, `25.x/apk`.

Во время установки Podkop:

- используется pinned Podkop installer URL;
- зависимости Podkop остаются под контролем Podkop installer.

Во время установки AmneziaWG:

- выполняется exact/fallback resolver;
- проверяется комплект AWG package artifacts;
- установка идёт только через штатный `opkg` или `apk`.

Во время diagnostics:

- пишется блок `VERSION POLICY`;
- пишется блок `AMNEZIAWG VERSION POLICY`;
- показывается exact/fallback/missing статус AWG release;
- проверяются `sing-box`/`xray` runtime и Reality generation paths.

## Telegram-бот для Podkop

Скрипт умеет поставить на OpenWrt сервис `warren-tg-bot`. Он спрашивает токен бота от BotFather, опционально `chat_id`, ставит зависимости `curl` и `jq`, создаёт `/usr/bin/warren-tg-bot` и включает `/etc/init.d/warren-tg-bot`.

Основное управление идёт через кнопки:

- `Добавить в black` — бот просит домен и добавляет его в список проксирования.
- `Добавить в white` — бот просит домен и добавляет его в список исключений.
- `IP без VPN` — управление `Routing Excluded IPs`.
- `IP только с VPN` — управление `Fully Routed IPs`.
- `Выбор Endpoint` — `Auto` включает URLTest по всем endpoints, ниже идут кнопки с IP/host текущих endpoints.
- `Редактор Endpoint` — добавление и удаление endpoints.
- `Статус` — показывает IP-списки и краткое состояние.
- `Amnezia клиенты` — список, создание, QR/config и удаление AmneziaWG-клиентов.
- `Vivpn` — управление корпоративным туннелем, см. ниже.

Текстовые команды:

- `/black example.com` — добавить домен в пользовательский список `podkop.main.user_domains`.
- `/white example.com` — добавить домен в секцию `podkop.warren_whitelist` с `connection_type='exclusion'`.
- `/endpoints` — показать сохранённые VLESS/proxy endpoints.
- `/use 1` — переключить `podkop.main` на endpoint по номеру.
- `/add_endpoint vless://...` — добавить endpoint в список бота.
- `/clients` — открыть управление AmneziaWG-клиентами.
- `/amz_create phone` — создать AmneziaWG-клиента.
- `/no_vpn 192.168.1.20` — добавить IP в `Routing Excluded IPs`.
- `/vpn_only 192.168.1.30` — добавить IP в `Fully Routed IPs`.
- `/status` — показать короткое состояние.
- `/corp` — открыть меню Vivpn.
- `/corp_up [код]` — одна попытка подключения к корпсети.
- `/corp_down` — опустить корп-туннель.
- `/corp_dns wiki.example.com` — резолвить имя через корп-туннель.
- `/corp_allow 192.168.1.50` — пустить адрес из LAN в корпсеть.

Если `chat_id` оставить пустым при установке, первый чат, который напишет `/start`, будет автоматически привязан к боту.

### Vivpn через бота

Корпоративный туннель (Cisco ASA через `openconnect`) — отдельный модуль со своим CLI `/usr/bin/vivpn`;
он живёт в репозитории `delonet-ai/delohom-stacks`, Warren его не устанавливает и не чинит. Бот только
дёргает этот CLI, поэтому режим «одна команда — одна попытка» остаётся на стороне `vivpn`. Если
`/usr/bin/vivpn` на роутере нет, раздел отвечает, что модуль не установлен, и возвращает в главное меню.

- `Подключить` — всегда через подтверждение: попытка тратит одноразовый второй фактор, а серия отказов
  блокирует учётную запись AD. Сама попытка — один вызов `vivpn up`, до ~70 секунд.
- Если seed TOTP на роутере не импортирован, бот просит код сообщением, кладёт его в `/var/run/vivpn.otp`
  (а не в argv) и удаляет сообщение с кодом из чата. `vivpn` всегда запускается с закрытым stdin, иначе
  без seed он ушёл бы в `read` и подвесил бота.
- `Отключить` — `vivpn down`.
- `Имена через туннель` — список строится из блока `corp-vpn-dns` в `/etc/dnsmasq.conf`, добавление и
  удаление идут через `vivpn dns add` / `vivpn dns del`, чтобы блок перестраивал он.
- `Кто ходит в корпсеть` — список `firewall.corp_allow.src_ip`; бот правит его через `uci` и перезагружает
  firewall. Если правила нет, бот так и говорит.
- `Сертификат сервера` — `vivpn cert`. Если сервер сменил сертификат и новый прошёл проверку
  подлинности (код `10`), появляется кнопка `Принять новый сертификат` → `vivpn cert accept`. Пин кнопка
  не несёт: `vivpn` проверяет сертификат заново и принимает только подлинный. Обычно делать это руками
  не нужно — `vivpn cert auto` по cron раз в час принимает сам и пишет в этот чат.
- `Проверка` и `Лог` — `vivpn check` и `vivpn log 30`; ANSI-раскраска вырезается, вывод обрезается до 60 строк.

## Диагностика Podkop/VPS

Пункт `Диагностика Podkop/VPS` снимает полный диагностический лог на роутере и показывает короткую сводку пользователю.

Проверяется:

- базовая связность WAN и публичных IP;
- локальный и внешний DNS;
- статус `podkop` и `sing-box`/`xray`;
- доступность VLESS endpoint по ping и TCP-порту;
- SSH-порт VPS, если известен `VPS_HOST`, иначе SSH-порт на host из VLESS;
- маршруты, policy rules, слушающие порты, релевантные `nft`-правила и логи.

Если проверка нашла проблемы, скрипт предлагает применить диагностический DNS-fallback для Podkop: `udp` DNS через `77.88.8.8`, затем перезапускает только Podkop и повторяет диагностику. После повторной проверки DNS-настройки Podkop возвращаются как были до диагностики, Podkop перезапускается ещё раз. Оба снимка и шаг восстановления сохраняются в один файл `/root/warren/warren-diagnostics/warren-diagnostics-*.log`.

## Проверка SNI-кандидатов Reality

Пункт `Проверка SNI-кандидатов Reality` берёт список доменов из `assets/sni-candidates.txt`, копирует его на роутер в `/etc/warren/sni-checker/sni-candidates.txt`, а затем на выбранный VPS в `/root/sni-checker/`.

Проверка на VPS:

- показывает hostname, OS, public IP, `ss -tulpn` и снимок firewall;
- не перезапускает `3x-ui` или `xray`;
- не меняет конфиги, порты и правила firewall;
- проверяет DNS, TCP `443`, TLS `1.3`, verify code, ALPN `h2`, HTTP/2 и время ответа;
- сохраняет отчёты в `txt` и `csv`;
- в конце предлагает лучший SNI-кандидат для `dest`, `serverNames` и клиентского `sni`.

Пункт `Применить SNI к VPS/Podkop` использует результат проверки или ручной ввод. Он меняет конфиги только после подтверждения: обновляет Warren Reality inbound в `3x-ui`, пересобирает VLESS-ссылку, обновляет VPS report и заменяет активный endpoint в Podkop. Перед изменениями сохраняется backup в `/etc/warren/sni-checker/backups`.

## Автоматический режим

`Автоматический режим` должен стать основным happy path.

Он должен:

1. Сразу спрашивать все нужные данные.
2. Сохранять их во временный JSON state file на время прогона.
3. Выполнять `Basic setup`, `Настрой мне VPS` и `Podkop`.
4. Сохранять результат в лог.
5. Показывать пользователю важные данные от `3x-ui`, подключения и VLESS.
6. Удалять временный JSON file в конце.

Ожидаемые входные данные:

- OpenWrt-side choices: expand root, preset selection, Podkop options, future QoS defaults.
- VPS-side inputs: VPS IP, root password, optional SSH port, optional preferred domain/SNI/public host values for Reality.

## Remote Admin

Целевой вариант 2.0 — [карта связанных роутеров и делегирование через AWG](docs/warren-next/docs/ROUTER_PEERS.md#remote-admin-20).
Описанные ниже команды относятся к действующей версии v1.

Remote Admin v1 реализован как rendezvous flow:

- роутер опрашивает один или несколько VPS endpoints;
- VPS держит live router catalog и короткую request queue;
- Mac control script может запросить роутер и дождаться tunnel;
- после поднятия tunnel SSH и LuCI доступны через localhost forwards.

Fresh `Настрой мне VPS` runs включают VPS-side Remote Admin helper, поэтому новый сервер готов к on-demand access сразу после обычного `3x-ui`/VLESS setup. LuCI view имеет отдельную Remote Admin config card, где endpoint lists и local ports можно сохранить до live test.

Mac-side control script находится в `tools/remote-admin/warren-remote-control.sh` и доступен через `warren remote` при запуске из checkout.

Интерактивный entrypoint:

```sh
sh warren.sh remote
```

CLI backend:

```sh
sh warren.sh remote vps add
sh warren.sh remote vps list
sh warren.sh remote vps check --vps <name>
sh warren.sh remote vps bootstrap --vps <name>
sh warren.sh remote routers --vps <name>
sh warren.sh remote connect --vps <name> --router <router-id>
sh warren.sh remote close --vps <name> --router <router-id>
sh warren.sh remote router install-agent --vps <name> --host <openwrt-host>
```

## Empty Router + Empty VPS regression

Рекомендуемый end-to-end regression path для чистого OpenWrt router и freshly reinstalled VPS.

Preconditions:

- Router flashed with clean OpenWrt image.
- VPS is clean Ubuntu/Debian install with root SSH access.
- Mac has access to Warren checkout and SSH reachability to both hosts.

Canonical flow:

1. On the router, run `sh warren.sh`.
2. Choose `0) Полный авторежим`.
3. Confirm automatic path completes: basic setup, overlay/expand-root, Podkop, Amnezia/QoS, diagnostics tools, SNI checker/apply readiness, LuCI parity, Telegram bot if enabled.
4. Run `Настрой мне VPS` from the same Warren session or immediately after it.
5. Confirm VPS setup completes: `3x-ui`, `VLESS + Reality`, VPS report, Remote Admin helper, `/var/lib/warren-remote`, cron cleanup.
6. On the Mac, open `sh warren.sh remote`.
7. Add a VPS profile for the fresh server.
8. Run `vps bootstrap` or `vps install-helper` if the helper is missing.
9. Install router agent through the Remote Admin console.
10. Create a test request, wait for polling, and verify the VPS-side SSH and LuCI tunnel ports.
11. Open temporary localhost forwards and probe router SSH plus LuCI from the Mac.
12. Run `close`, deliver one `ACTION=CLOSE` to the router agent, and confirm tunnel and request disappear cleanly.
13. Reboot the router and verify base state comes back normally.

Pass criteria:

- Empty router bootstraps without manual file edits.
- Empty VPS receives Warren remote components automatically.
- Remote Admin becomes usable only after router/VPS parts are in place.
- `list`, `status`, `request`, and `close` work on the VPS helper.
- Mac-driven Remote Admin can reach router SSH and LuCI through localhost.

## Архитектурные наблюдения и технический долг

Этот раздел фиксирует выявленные проблемы и зоны риска без привязки к конкретному milestone. Каждый пункт помечен приоритетом: `P1` — критично, `P2` — важно, `P3` — желательно.

### Безопасность

**[RESOLVED] Config parser не исполняет содержимое файла**

`load_conf_if_exists` читает только whitelist ключей и декодирует формат, который генерирует `quote_sh`, без `eval` и без sourcing файла. Строки с командами после значения и неизвестные ключи игнорируются. Поведение закреплено локальным regression test.

**[RESOLVED] Warren payload проверяется по SHA256 manifest**

Runtime payload перечислен в `SUMS.txt`; SHA самого manifest хранится в `VERSION`. Bootstrap, lazy-fetch, LuCI download и самообновление проверяют временный файл до `mv`, а mismatch удаляет download. `WARREN_SKIP_HASH_CHECK=1` оставлен только как явный dev-режим.

**[RESOLVED] `ask()` присваивает значение без `eval`**

`warren_set_var` валидирует имя переменной и использует POSIX `export name=value`. Shell-подобный пользовательский ввод остаётся строкой и не выполняется.

### Надёжность

**[RESOLVED] Сетевые загрузки используют общий retry/backoff**

Bootstrap и runtime используют три попытки с задержками `0s`, `5s`, `15s`. Симуляция двух временных отказов закреплена regression test.

**[RESOLVED] State file записывается атомарно**

`set_state` использует tmp+mv перед `sync`:
```sh
set_state() { printf "%s\n" "$1" > "${STATE}.tmp" && mv "${STATE}.tmp" "$STATE"; sync; }
```

**[RESOLVED] `pkg_is_installed` кэширует список пакетов**

`WARREN_PKG_INSTALLED_CACHE` заполняется одним вызовом `opkg list-installed` и сбрасывается `pkg_invalidate_installed_cache` после установки.

**[RESOLVED] Паузы `done_()`/`warn()` настраиваются**

`WARREN_DONE_SLEEP` / `WARREN_WARN_SLEEP` (default `5`), в LuCI-режиме пауз нет.

**[RESOLVED] Единый runtime-манифест**

`WARREN_LIB_LIST` / `WARREN_ASSET_LIST` / `WARREN_PAYLOAD_LIST` в `warren.sh` — единственный список; `tools/manifest.sh` раздаёт его `update-sums.sh` и `build-router-upload.sh`, `check.sh` ловит невнесённые файлы.

**[RESOLVED] Сервисные скрипты вынесены из heredoc в `payload/`**

TG-бот, Watchdog, Remote Admin agent/helper, SNI checker и QoS init — обычные файлы под SHA256-манифестом с отдельной проверкой синтаксиса. Mac-side `warren-remote-control.sh` больше не держит собственную урезанную копию router-agent.

**[RESOLVED] Единая проверка Podkop runtime**

`payload/podkop-health.sh` — единственная реализация: `lib/podkop.sh` и watchdog подключают её, LuCI вызывает `snapshot`. Движок везде определяется по `/proc/<pid>/comm` (раньше diagnostics и LuCI использовали `pgrep -x`, который на BusyBox давал false negative), LuCI получил полноценную проверку конфига через `sing-box check`.

**[RESOLVED] Remote Admin agent не выполняет свой конфиг**

`payload/warren-remote-agent` разбирает `/etc/warren/warren-remote-admin.conf` построчно: только известные ключи, значения — строки, числовые поля проверяются. Раньше конфиг source-ился без кавычек, и имя роутера с пробелом (например, из LuCI) роняло агент или выполнялось как команда.

### Совместимость

**[RESOLVED] OpenWrt family определяется по major release**

Все релизы семейства `24.*` используют policy `opkg`, все `25.*` — `apk`. Локальные regression tests покрывают альтернативные minor-релизы; live regression остаётся частью Milestone 4. Для семейств `26.x+` действует отдельная политика Milestone 18.

**[RESOLVED] Реестр режимов**

Все режимы описаны одной таблицей `WARREN_MODES` в `lib/modes.sh`; меню, подменю, диспетчер one-shot режимов, resume targets и проверка режима из LuCI строятся из неё. Неизвестный режим из LuCI теперь явно отклоняется, а не проваливается в basic flow.

### Инструменты разработки

**[P1] E2E не ловит нерабочий VLESS-туннель**

Историческая проверка `google.com` могла идти напрямую: 2026-09-25 E2E показал `40 PASS / 0 FAIL` при ошибках VLESS. 2026-11-29 она заменена LAN-проверкой `instagram.com`: DNS тестового роутера должен вернуть FakeIP, маршрут к нему должен идти через тестовый роутер и HTTPS с проверкой сертификата должен пройти. Локальные тесты проверяют отрицательные случаи DNS, шлюза и HTTPS. Для реального E2E нужны `dig`, `curl` и маршрут LAN-клиента к FakeIP через тестовый роутер; тест сам маршрут не меняет. Сам по себе HTTPS через FakeIP ещё не подтверждает выбор именно VLESS-outbound: требуется отдельное доказательство используемого выхода. Live-проверка и проверка отказа самого внешнего выхода на стенде ещё не выполнены, поэтому P1 остаётся открытым.

**[P1] Стенд: `reality verification failed` роутер → VPS**

Роутер: sing-box `1.13.21` (Podkop `0.7.22`), VPS: Xray `26.7.11` (3x-ui). Ключи, shortId, SNI (`login.vk.com`) и время совпадают; ClientHello доходит до VPS; Xray-клиент с теми же параметрами через loopback на VPS работает (HTTP 200). Осталось различить: несовместимость sing-box 1.13 ↔ Xray 26.7 или вмешательство на пути (проверка sing-box-клиентом на VPS через loopback, затем смена SNI через SNI apply flow).

2026-11-06: несовместимость версий исключена. На OpenWrt `25.12.6` тот же sing-box `1.13.21` (Podkop `0.7.24`) проходит Reality через все три боевых VPS (HTTP 200 на `instagram.com`), а тестовый VPS (3x-ui `3.9.0`, Xray `26.9.30`) по-прежнему даёт `reality verification failed`. Проблема — в тестовом VPS или пути до него, не в паре sing-box/Xray.

2026-11-22: **причина найдена и подтверждена экспериментом — ломает версия Xray на VPS.** Свежий VPS (Ubuntu 24.04, залит штатным флоу: 3x-ui `3.9.0`, Xray `26.9.30`) воспроизвёл симптом: Happ (xray-core) по ссылке работает, Podkop — нет. На проде (`192.168.0.1`, уже OpenWrt `25.12.6`, Podkop `0.7.24`, sing-box `1.13.21`) `logread` дал 149 ошибок `reality verification failed`, все на `main-3-out` (новый VPS). Инбаунд при этом корректен (ключи, `shortIds`, SNI, `minClientVer=1.8.1`), серверный гейт REALITY (`XTLS/REALITY tls.go:272`) такие параметры пропускает, снаружи отдаётся `CN=*.vk.com` — отказ происходил на стороне клиента. Проверка: на VPS подменён `bin/xray-linux-amd64` на `v25.12.8` (бэкап `/root/xray-linux-amd64.backup-26.9.30`), ссылка, ключи и инбаунд не менялись; сразу после рестарта `x-ui` clash-API прода даёт `main-3-out` delay 359-416 мс в трёх замерах подряд и ни одной новой ошибки. Xray едет внутри релиза 3x-ui (`bin/xray-linux-<arch>` из ассета, отдельно ядро не качается), поэтому виноват пин `WARREN_3XUI_PINNED_RELEASE_TAG=v3.9.0` от 2026-10-27 (`d88025b`): все VPS, залитые после этой даты, получают Xray `26.x` и не работают с Podkop. Второй падавший сервер (стендовый VPS, Xray `26.7.11`) в ту же картину укладывается. Фикс сделан: ядро Xray пинится отдельно от 3x-ui (`WARREN_XRAY_PINNED_RELEASE_TAG=v25.12.8` + SHA256 на каждую арку, `warren_xray_pin_for_machine`), а `pin_3xui_xray_core` подменяет бинарь после установки панели — шаг идемпотентный, бандл панели сохраняется в `/root/.warren/xray-linux-<arch>.bundled`. Оба пути проверены на живом VPS (подмена и повторный прогон), после подмены кодом `main-3-out` даёт 378-412 мс. Пин 3x-ui при этом остаётся на `v3.9.0`: откат панели не нужен. Побочная находка: `main-2-out` (второй боевой VPS) не проходит delay-тест вообще и истории замеров не имеет — то есть один из «боевых» VPS сейчас нерабочий, это отдельная задача.

**[P2] Пин установщика Podkop не действует**

На OpenWrt `25.12.5` Podkop ставится из официального фида (`feeds/utilities/podkop`, установлен `0.7.22`), а не нашим pinned installer `0.7.21`. Решить: пинить версию пакета из фида (`apk add podkop=<ver>`) или явно принять фид как источник и проверять только поведение.

**[P2] `tools/wg-vless-chain-diagnostics.sh` недоступен из меню Warren**

Мощный Mac-side инструмент диагностики цепочки WireGuard→OpenWrt→Podkop→VLESS находится в `tools/` и требует знания о его существовании. Его можно было бы запускать через `warren remote diag` или как подпункт пункта 11 «Диагностика».

**[RESOLVED] Мониторинг Podkop после setup**

Закрыто Milestone 17 (`lib/watchdog.sh`).

**[P3] Нет структурированного лога ошибок**

`warren.log` — append-only плоский текст. Нет способа быстро увидеть «что падало» по всем прогонам, не читая весь файл. JSON-строка с результатом каждого прогона (timestamp, mode, ok/fail, last_error) позволила бы быстро диагностировать проблемы.

---

## Milestones разработки

Этот раздел является основным источником задач и статусов roadmap.

### Продуктовая дорожная карта Warren

**Срез на 29 декабря 2026 года.** Ниже указаны результаты разработки и испытаний Warren 2.0. В публичной ветке `main` пока доступна часть реализации. Для установки Warren 1 с Podkop используйте [инструкцию в README](README.md#как-запустить). Состояние инженерных этапов приведено в [Milestone 23](#milestone-23--единый-warren-и-маршрутизация-на-mihomo).

#### Решение для действующей сети

Сохраняем Warren 1, прошивку, DNS и правила. Добавляем обычную ссылку VLESS Reality на Hop с фиксированным конечным выходом. Старый независимый выход оставляем для ручного возврата. Два запроса с отдельного клиента подтвердили ожидаемый внешний адрес. Проверка у другого провайдера ещё предстоит.

1. Сохранить настройки и исходный выход. Проверить обычный сайт, проксируемый сервис и новое подключение для удалённой помощи.
2. Выбрать Hop отдельно, проверить конечный IP через него, DNS и приложения. Проверка IP на произвольном сайте в режиме сплита может показать провайдера.
3. Из внешней сети повторно открыть сеанс удалённой помощи и через компьютер в LAN войти в LuCI. Проверить возврат на старый выход. Сохранять его до отдельного решения о переносе. Не открывать LuCI или SSH в WAN.

#### Открытые проблемы и проверки

**Порядок работ.** Сначала воспроизводим отказ одного VPS на R5S. После исправления повторяем проверку при работающем WAN и при его обрыве. Затем проверяем восстановление из копии и обновление приложения. Только после этого переходим к физической плате R5C. Длительные замеры Reverse идут отдельно.

**Граница исправления.** Доступность VPS и готовность локального движка требуют разных проверок. Рабочий DNS и прямые правила должны сохраняться при недоступном VPS. Ошибка самого движка, повреждение правил или неожиданный внешний IP не должны автоматически открывать защищённый трафик. Приёмка требует проверки с клиента и наблюдения на WAN.

| Приоритет | Что может пойти не так | Условие закрытия |
|---|---|---|
| **Первым делом · W3/W4** | При холодной загрузке проверка единственного VPS может оставить всю LAN под ограничением `hold`, хотя WAN исправен | На R5S отключить только путь к VPS до загрузки, затем повторить отказ в рабочей сети. С двух клиентов проверить DHCP, DNS, прямой HTTPS, исключения, локальную LuCI и новое внешнее подключение для помощи. После возврата VPS общий пул восстанавливается без перезапуска роутера |
| **До миграции · W4** | Потеря общего выхода, поломка DNS и отказ провайдера могут выглядеть одинаково | Разделить состояния в LuCI. При исправном WAN сохранить прямой трафик. Запросы, которым назначен обязательный прокси, не выпускать в WAN. Проверить изоляцию AItools отдельно. При потере WAN сохранить локальное управление и проверить восстановление после возврата сети |
| **До миграции · списки** | Общая подсеть CDN может захватить сервис удалённой помощи. При скрытом имени или кэшированном IP доменное исключение может не сработать | Проверить реальные адреса и DNS сервиса, в том числе после очистки кэша, по TCP и UDP. Не исключать всю CDN ради одного домена. Повторить при недоступной подписке |
| **До миграции · R5C** | Установка проверена в окружении R5C на ядре R5S. Физическая плата и местная сеть ещё не проверены | Загрузить запасной носитель на R5C, сверить LAN/WAN, проверить два клиента, повторный запуск без VPS, потерю питания и возврат на старый носитель |
| **До выпуска · W3/W4** | Часть отказов воспроизведена программно. Успешный HTTPS не доказывает работу голоса | Проверить прерывание критичных записей журнала и кэша, перезагрузку firewall при обрыве WAN с AWG, наблюдение снаружи, QUIC и реальный разговор в ChatGPT Voice. Транзит IPv6 пока закрыт |
| **До выпуска · P1.8.0** | После смены адреса VPS возможны устаревший DNS и неполная история отозванных прав | Проверить смену IP в LuCI, истечение DNS-кэша, продолжение прерванного переноса и отказ в доступе при неполной истории. Сверить восстановленную копию с актуальным реестром |

#### P0 · Рабочий сплит на одном роутере

Профиль «Один выход» охватывает LAN и новые адреса DHCP. В режиме «Только по спискам» сначала действуют явные запреты и прямые исключения, затем назначение групп. Всё остальное идёт напрямую. Полный туннель остаётся отдельной опцией. В обычном профиле второго дома отдельная группа AItools не требуется.

На стенде доступны четыре независимые подписки itdoginfo и два локальных поля для прокси и исключений. Обновление раз в неделю сохраняет рабочую копию при ошибке. Общий список исключений из репозитория требует отдельной поддержки подписок DIRECT и проверки изменений перед расширением прямого доступа. Личные списки не публикуются.

**Проверено локально.** 2 950 решений модели для двух адресов LAN с четырьмя подписками и локальными правилами. Включены поддомены исключений на адресе общей CDN. Это проверка выбора правил. Доступность живого сервиса при отказе VPS проверяется отдельно.

#### P1 · Ежедневное использование и выпуск

| Этап | Результат на стенде | Следующий шаг |
|---|---|---|
| P1.1–1.4 · Маршрутизация | На R5S проверены группы, каталог выходов, разрешённые страны, временные исключения, приоритеты, пересечения и подписки | Собрать в мастере профиль с одним выходом и выбором подписок. Проверить отказы из таблицы выше |
| P1.5 · Сравнение путей | Проведены короткие испытания прямого VLESS, Hop и Reverse | В отдельном окне повторить замеры с независимым приёмником, полным обрывом, расходом в простое и длительной нагрузкой. Суточный прогон отложен |
| P1.6 · VPS | Проверены управление по SSH, постоянный Hop и Reverse, переключение путей и обслуживание двух зависимых групп. На R5S два Hop работали с одним конечным выходом | Сначала сохранять конечный IP, затем менять сервер. Ускорение переключения отложено. Отдельно измерить ложные переключения на длинных задержках |
| P1.7 · LuCI и устройства | На R5S пройдены T37 и T38. Управление через LuCI и локальный API, клиенты AWG, QoS, права устройств и ViVPN как выход группы | Повторить подключение после потери интерфейса клиента. Автопоиск корпоративных подсетей и раздельный DNS ViVPN остаются в бэклоге |
| P1.8.0 · Копии | Проверены восстановление роутера и перенос серверной копии на другой IP с тестовым клиентом. Доставка копий во внешнее хранилище выполняется отдельно | Закрыть проверки прав и DNS. Проверить восстановление после потери обоих узлов |
| P1.8a · Перенос | Подготовлен отдельный классический VLESS для существующего клиента | Переносить узлы по одному после проверки копии и возврата. Настроить профиль вручную в LuCI. Сохранить старый маршрут до независимой проверки замены |
| P1.8b · Следующий роутер | В плане одноразовое приглашение, отдельный ключ устройства и каталог разрешённых выходов | Проверить два независимых клиента, отзыв одного без разрыва второго, смену IP и прерванное подключение |
| P1.9 · Обновления | На R5S проверена загрузка подписанного файла через LuCI. Без подтверждения за 300 секунд возвращается старая версия приложения | Добавить получение выпуска из GitHub Releases, проверку подписи, версии и совместимости до установки. Испытать обрыв скачивания, потерю сессии и перезапуск. Обновление Mihomo, служб и прошивки проверять отдельно |

#### P2 · Резервирование и связь между роутерами

1. **Собственный резерв.** Проверить независимый путь AWG до моста, защиту от петель и сохранение ограничений групп.
2. **Карта роутеров.** Связать два Warren одноразовым приглашением. Показывать состояние туннеля, внешнего выхода и прав отдельно.
3. **Rainy Day.** Временно направлять только выбранные группы через согласившийся роутер. Автозапуск включать отдельно. Возвращать каждую группу на свой проверенный путь с сохранением географических ограничений.
4. **Общие ресурсы.** Разрешать конкретный сервис по имени даже при совпадающих подсетях. Проверить отзыв во время активной сессии. Права на ресурсы, выход в интернет и администрирование независимы.

**Отложено.** Пересмотр Remote Admin, обратное подключение от моста к роутеру, Reverse по запросу и клиентская диагностика. Для Telegram сначала нужны состояние и уведомления, затем отдельное решение об управлении. Основной интерфейс Warren 2.0 — LuCI.

#### Дальний горизонт · клиентская диагностика

После основных сценариев рассмотреть проверку подключения с Mac. Сравнить DNS,
доступность сервисов, TCP, UDP и фактический путь с наблюдениями роутера.
Проверки доступны по желанию. Они не меняют настройки и не участвуют в установке,
обновлении, хранении профилей или восстановлении Warren.

### Бэклог — управление выходами VPS-моста

Исходные требования к Warren 1 от 26.11.2026. Для версии 2.0 см. P1.6 выше.

- Спроектировать управление выходными туннелями удалённого VPS-моста с роутера через shell/TUI и LuCI: добавление, просмотр, проверка и удаление.
- Предусмотреть проверку соединений, выбор доступного выхода, диагностику, сохранение и проверку конфигурации перед применением, резервную копию и откат при ошибке.
- Секреты хранить в предназначенных для них защищённых файлах; не выводить их в журналы и интерфейсы. Совместимость с существующими VPS, версиями Xray и правилами маршрутизации проверять отдельно.

### Milestone 23 — Единый Warren и маршрутизация на mihomo

Статус: `in_progress`. W0–W2 завершены. Приёмка W3 и W4 продолжается.

Ядро на Go управляет профилем и применением изменений. Отдельный процесс Mihomo обслуживает соединения и DNS. Для чистой установки Warren 2.0 не требуются Podkop и sing-box. Удалённое администрирование и бот версии 1 рассматриваются отдельно.

Документы: [обзор](docs/warren-next/README.md), [план](docs/warren-next/PLAN.md),
[архитектура](docs/warren-next/docs/ARCHITECTURE.md),
[пересмотр функций](docs/warren-next/docs/FUNCTIONALITY.md),
[требования](docs/warren-next/docs/REQUIREMENTS.md),
[конфигурация](docs/warren-next/docs/CONFIGURATION.md),
[API](docs/warren-next/docs/API.md), [проверки](docs/warren-next/docs/TEST_MATRIX.md).
Только здесь ведутся статусы W0–W8; детальные документы не дублируют их.

| Этап | Объём и критерий завершения | Зависит от | Статус |
|---|---|---|---|
| W0 | Контракты/владельцы, закреплённые source/артефакты, свойства групп/DNS/Reality, full-managed TProxy и проект guard; локальные допущения проверены, аппаратные гарантии отнесены к W2/W3 | — | completed |
| W1 | Строгая модель/credentials/snapshots, owned merge и diff, YAML/DNS и декларативный план платформы, validate/plan/explain; Go и engine-семантика проверены без изменения сети host | W0 | completed |
| W2 | Минимальная dev-поставка на тестовый R5S, LAN-путь и негативный тест прямого обхода, bootstrap без петли, проверяемое восстановление доступа | W1 | completed |
| W3 | Journal/generation, guard, rollback, SIGKILL/reboot/fw4 и двойной отказ; нет ложного commit и прямой утечки по заявленной политике | W2 | in_progress |
| W4 | CLI на чистом OpenWrt без Podkop. Сначала базовый сплит, затем общая группа, AItools, исключения, полное устройство и проверенные списки | W3 | in_progress (стенд R5S) |
| W5 | Группы, каталог, география, подписки и управление VPS | W4 для итоговой приёмки | В работе. Приняты P1.4 и P1.6.6 на R5S. Для P1.5 осталось отдельное окно |
| W7 | LuCI, локальный API, AWG, QoS и ViVPN | W5 | T37 и T38 приняты на R5S 27.12.2026 в границах клиентского NAT. После потери интерфейса в одном случае потребовался повторный запуск клиента |
| W6 | Внешние копии, перенос VPS и ручная настройка домашнего профиля | W7 | В работе. Миграция второго роутера отложена до проверки отказов |
| W8 | Установка, обновление, откат, замеры ресурсов и публикация пакета | W3, W4, W6, W7 | Частично проверено на стенде. Для выпуска нужна полная приёмка |

#### Параллельные задачи Warren 2.0

| Задача | Границы | Приёмка |
|---|---|---|
| [Панель на VPS-мосту](https://github.com/delonet-ai/Warren/issues/3) | Отдельная задача W5. Владелец выдаёт персональные VLESS-профили на хопе, управляет выходами и отзывает доступ | Два клиента используют разные выходы без домашнего роутера. Отзыв одного не прерывает второго. Существующие роли моста сохраняются |
| [Связь роутеров и общие сервисы](https://github.com/delonet-ai/Warren/issues/4) | Карта и общие ресурсы P2. Одноразовая привязка и независимые публикации, включая API моделей по локальному имени | T42–T44, T52–T53. Совпадающие LAN, ограничение клиентов, разрыв активного сеанса при отзыве |

Эти задачи проверяются отдельно от базового сплита.

**Поставка только для OpenWrt.** Для стендовых испытаний Warren 2.0 собираются
`warren.run` и его SHA-256. Ядро и Mihomo собираются для Linux ARM64.
Подготовка диска, пакетов и профиля выполняется на роутере через LuCI.
Клиентские установщики и управление с Mac исключены из плана W4–W8.

### Milestone 22 — Управляемая маршрутизация LLM, списков и VPS hop

Статус: `planned`. Требования к каталогу выходов и разделению ролей на мосту.

**Уточнение направления 2026-12-05, после выбора единого продукта.** Имя остаётся
Warren. Создаётся собственный Go-компонент маршрутизации с готовым mihomo отдельным
процессом; VPS/3x-ui/Xray, AWG, QoS, бот, Remote Admin, диагностика и backup входят в
тот же продукт через отдельные модули и переходные адаптеры. Отдельного продукта-
конфигуратора или репозитория podkop2 не создаём. Существующий Go-форк не является
основой исходного кода; Podkop, форки и PR — технические источники и сценарии.


- Внутри Warren модуль профилей хранит поставляемые списки обхода/исключений и профиль
  **AItools**, отдельную группу/LLM-endpoint и пользовательские дополнения. Модуль VPS/hop
  настраивает серверную сторону, затем отдельная операция применяет роутерную схему.
  Публичные данные версионируются; credentials и частная инфраструктура в Git не попадают.
- Routing core предоставляет универсальные приоритеты, модель правил и согласованный DNS,
  поколения, проверку/применение/откат, статусы и OpenWrt-интеграцию. Соединения, DNS/FakeIP
  и выбор внутри native-групп выполняет mihomo; второй собственный движок/балансировщик не пишем.
  Имя AItools не имеет специального значения в общем компиляторе.
- Приоритет: ограниченные служебные правила → block → direct-exclusion → priority →
  полное устройство → normal → final; внутри класса — явный порядок и стабильный ID.
  Поддержка форматов/DNS-условий подтверждается на закреплённой версии движка; неизвестные
  поля старого Podkop при импорте не теряются молча.
- Первая полезная версия ограничена общей и AItools-группами, исключениями, полным
  устройством, CLI и проверяемым применением/восстановлением. Существующие функции
  сохраняются через адаптеры, полный перенос UI/бота и расширения идут после стенда.

**Сравнение существующих проектов, проверка 2026-12-05.** Первоначальная рекомендация
пилота на `podkop-experimental` заменена решением о едином Warren и собственном Go routing core выше.
Таблица сохраняется как исследование источников опыта; ни один кандидат не выбран базой
репозитория. Rust и встроенный sing-box в текущее направление не входят.

| Кандидат | Проверенные факты | Значение для выбора |
|---|---|---|
| [podkop-experimental](https://github.com/podkop-net/podkop-experimental/tree/09142dea5d1e5cc0cf29e4c40cf835c022c681c2), release v0.8.24 | Go-backend; отдельно выделены model, plan, supervisor, engine, firewall, dnsmasq, migrate, ctl; sing-box/podkop-engine встроен как библиотека; в дереве 138 файлов Go-тестов; [CI Tests](https://github.com/podkop-net/podkop-experimental/actions/runs/46264055640) успешен, включая SLIM/FULL, race и kernel-проверки | Источник модульной архитектуры, применения/отката и тестовых сценариев; готовая реализация не выбрана основой |
| [NetShift](https://github.com/yandexru45/netshift/tree/95cbcc5f259390a2904775ea7c0ea0844e1d3afb), release 0.9.12 | Shell-backend, отдельный sing-box; широкая функциональность подписок, DNS, IPv6 и fail-closed; на проверенном main успешны [OpenWrt smoke tests](https://github.com/yandexru45/netshift/actions/runs/46489504790), frontend CI и ShellCheck | Сильный источник готовых функций и сценариев, но центральный shell-entrypoint уже около 10 тысяч строк; пакет и UCI переименованы в netshift |
| [Okop](https://github.com/trahelman/okop/tree/bacefe7ad576e202144127580a66297f68fced16), release 0.10 | Shell-backend, отдельный sing-box; сохранённые списки, DNS-исключения, настройки отказа; Docker-стенд OpenWrt с отдельным LAN-клиентом и сценариями; успешный Actions-прогон для проверенного head не подтверждён | Источник решений по DNS, сохранению списков и проверке пути с LAN; требует адаптации конфига к okop |
| [Оригинальный Podkop](https://github.com/itdoginfo/podkop/tree/c654bf5da75309754e3fb63b9441981db65fff68), release 0.7.24 | Текущий контракт интеграции Warren; после релиза в main исправлен wget | Самая близкая к текущей установке база для небольшого shell-форка; новые механизмы жизненного цикла и приоритетов придётся сопровождать самостоятельно |

У Go-кандидата по проверенному коду остаются обязательные для нас расхождения:

- `plan/build.go` генерирует fully-routed правила раньше обычных прокси-списков; порядок
  секций сам по себе не даёт AItools приоритет над полным туннелем. Нужен общий механизм
  приоритетных правил и тест пересечения с полным туннелем, исключениями и общими списками.
- `supervisor.apply` сохраняет работающую конфигурацию при ошибке подготовки и пытается
  вернуть предыдущую при ошибке старта новой. Если не стартуют обе, вызывается `release`,
  восстанавливающий DNS и снимающий firewall/маршрутизацию. Это не гарантия fail-closed:
  политику отказа каждой роли нужно определить и проверить отдельно, включая crash-loop.
- Отдельного процесса/бинарника sing-box у встроенного движка нет. Проверки Warren через
  `/proc`, `sing-box check` и `/etc/sing-box/config.json` нельзя переносить без адаптации;
  нужен контракт возможностей и статуса backend, различающий процесс, валидность конфига,
  DNS, перехват и фактическую доступность выходов.
- Переход на Go-вариант — миграция backend и схемы UCI, а не обновление пакета поверх
  прежней схемы. Нужны dry-run, backup, проверка всех пользовательских секций и восстановление
  оригинального Podkop. Обновление Go-backend связано с закреплённой версией podkop-engine;
  возможность отдельного стандартного sing-box оценивается по необходимым функциям/API.

Первая выборка требований из upstream PR: [#450](https://github.com/itdoginfo/podkop/pull/450)
и [#456](https://github.com/itdoginfo/podkop/pull/456) — списки и повторные/конкурентные
запуски; [#351](https://github.com/itdoginfo/podkop/pull/351) — DNS-исключения;
[#411](https://github.com/itdoginfo/podkop/pull/411) — порядок секций;
[#467](https://github.com/itdoginfo/podkop/pull/467) — runtime-статус;
[#462](https://github.com/itdoginfo/podkop/pull/462) — поведение при отказе и обновлении;
[#457](https://github.com/itdoginfo/podkop/pull/457) — импорт больших списков;
[#470](https://github.com/itdoginfo/podkop/pull/470) — доставка APK-пакетов.
Для другой базы проверять требуемое поведение, а не механически применять shell-патчи.
В частности, #351 содержит буквальные `+` в исходном shell-коде и не готов к переносу как есть.

**Границы ответственности.**

- **Warren** владеет описанием желаемой схемы, проверкой совместимости, установкой и
  обновлением своих компонентов, управлением через shell и LuCI, диагностикой, резервным
  копированием, восстановлением и откатом. Пользовательские правила и чужие секции UCI
  сохраняются; управляемые Warren поля и конфликты показываются до применения.
- **Текущий Podkop/sing-box и будущий routing core Warren/mihomo** выполняют маршрутизацию,
  DNS и выбор выходов. Новый core развивается внутри единого Warren согласно уточнению
  2026-12-05 выше. Пока переход не принят на стенде, локальная
  правка приоритета сохраняется как отдельный версионированный патч: проверка версии/хеша,
  тест порядка правил и проверка после обновления пакета. Неизвестная версия не патчится
  молча; существующий архив патча не считается готовым установщиком нового backend.
- **VPS hop** принимает трафик роутера и передаёт его в заданный пул внешних выходов;
  отдельная логическая роль направляет LLM через выбранный выход. Жизненный цикл сервиса,
  клиентских учётных данных и конфигурации на VPS входит в контур управления Warren.
  Удалённая установка и изменение VPS — отдельные явные операции, не часть диагностики.
  Принятое направление (2026-11-28): отдельные логические VLESS-входы/учётные записи
  для общего и LLM-трафика. Hop различает их и применяет соответствующее правило; общий
  порт допустим, отдельный порт на роль не обязателен. Выделенный канал загрузки списков
  настраивается независимо и может использовать общий hop-выход согласно своей политике.
  При использовании AWG меняется транспорт до hop, разделение ролей сохраняется.
- **AWG router-to-VPS** — альтернативный транспорт от роутера к hop, с отдельным интерфейсом,
  ключами, маршрутами и проверками. Это не существующий AWG-сервер `awg0` для устройств,
  подключающихся к домашнему роутеру. Схема должна поддерживать оба независимо.

**Роли и правила.**

1. Основной канал: настроенный пул прямых и/или hop-выходов, проверка каждого выхода и
   выбор доступного в соответствии с политикой. Смена пула не меняет LLM и канал списков.
2. LLM: отдельный управляемый список доменов/сетей и выход с заданной географией или
   выбранным endpoint; сохранить пользовательские дополнения. Порядок: служебные и явно
   заданные исключения → LLM → общие списки и полный туннель. Проверять пересечения,
   DNS и фактический внешний выход. Голосовые IP — отдельный версионированный snapshot
   с источником, датой, политикой обновления и понятным сроком устаревания.
3. Загрузка списков: отдельный управляемый выход и проверка доступности каждого источника.
   Не уничтожать последний корректный набор при неудачной загрузке, проверке или применении;
   атомарно заменять только проверенный набор, показывать возраст и причину сбоя. Определить
   bootstrap DNS/маршрут, чтобы загрузка и проверка не зависели от обновляемого списка.
   Политику переключения между выделенным каналом, другими каналами и прямым доступом
   задавать явно; прямой выход не включать молча.
4. Hop: управлять несколькими выходами и отдельными ролями общего и LLM-трафика;
   проверять реальное прохождение через нужный маршрут, а не только доступность TCP.
   Разрешить диагностику и тестирование без изменения активного маршрута.
5. AWG hop: сначала ручной запуск/остановка и проверка, затем отдельно разрабатываемое
   автоматическое переключение. Учитывать UDP, handshake, маршрут до IP hop вне туннеля,
   внутреннюю достижимость и VLESS до внешнего выхода через туннель; исключить петли и
   изменение маршрутизации LAN/существующего `awg0`. Наличие handshake само по себе не
   доказывает доступность конечного выхода.

**Интерфейс управления hop.** В shell/TUI и LuCI пользователь может:

- видеть hop, его входы и связанные роли, каталог внешних VPS с именем, указанной страной,
  состоянием проверки и участием в пулах. Страна — метаданные настройки; подтверждённую
  географию проверять отдельно и показывать дату проверки;
- добавить VPS через новый поддерживаемый конфиг/ссылку или существующий Warren VPS report:
  проверить формат и совместимость, сохранить секрет в защищённом хранилище, проверить
  подключение и предложить добавить выход в выбранный пул. Создание VPS и импорт готового
  конфига — разные действия; добавление не переключает действующий маршрут автоматически;
- выбрать основной выход или пул для общего трафика и отдельно выбрать выход для LLM,
  в том числе по стране из проверенных доступных VPS. Явно показывать, выбирается конкретный
  сервер или политика автоматического выбора; смена общего выхода не меняет LLM и наоборот;
- проверять выход через hop, редактировать его метаданные/конфиг, включать или исключать из
  пула и удалять с проверкой зависимостей ролей. Перед применением показывать затронутые
  роли и конфигурационный diff без секретов, проверять кандидат, сохранять backup и выполнять
  проверку после применения с откатом при сбое. Оставлять работающим управление hop.

**Отказы и восстановление.** До реализации определить на уровне каждой роли допустимые
fallback-направления, поведение при отсутствии доступных выходов (блокировка или явно
разрешённый прямой доступ), таймауты, число проверок, hysteresis и возврат на основной
маршрут. LLM не должен молча переключаться на географически неподходящий выход. Изоляция
ролей: отказ канала списков не останавливает работающий пользовательский трафик, отказ LLM
не переключает общий маршрут. Watchdog различает отказ процесса и отдельных путей, избегает
циклических рестартов и сообщает причину; диагностика остаётся доступной при отказе hop.

**Перенос и управление.**

- Описать версионированный формат схемы: роли, правила, источники списков, ссылки на
  credential store, идентификаторы hop/выходов, транспорты и политики fallback. Фактический
  генерируемый конфиг — производный; изменения извне обнаруживать и показывать пользователю.
- Добавить управляемый импорт существующей установки: инвентаризация без изменений, dry-run,
  сопоставление существующих секций, явное принятие конфликтов, backup и проверяемый откат.
  Повторное применение идемпотентно и сохраняет неуправляемые пользовательские данные.
- Расширить backup/restore: версии и совместимость компонентов, конфигурация ролей и
  порядок правил, пользовательские списки и локальные файлы, конфигурация hop и AWG,
  ссылки на секреты и сами секреты в отдельном защищённом архиве. Ключи/пароли/ссылки не
  попадают в Git, диагностику и обычный экспорт. Определить шифрование, права, сохранность
  ключа восстановления, проверку целостности, версии схемы и совместимость нового железа.
  Разграничить восстановление роутера с сохранением работающего VPS и восстановление самого
  VPS, включая секреты, адреса и зависимости. План должен явно указывать отсутствующие данные.
- Shell и LuCI: просмотр и изменение каналов, списков и политик; настройка и проверка hop,
  ручное управление AWG-транспортом, диагностика по сегментам, dry-run и откат. Статусы
  показывают актуальность проверок, выбранный маршрут и причину деградации без секретов.
  Любые изменения применять транзакционно: проверка → backup → применение → проверка →
  откат при сбое, с возможностью восстановить локальный доступ.

**Очередь работ и критерии приёмки.** Статус каждого этапа — `planned`; P0 — защита от
потери текущей схемы, P1 — управляемое восстановление и базовая работа, P2 — расширение и
автоматизация. Этап закрывается только после указанных проверок; локальный тест не заменяет
стендовый. Порядок внутри приоритета отражает зависимости.

   конфигурации и владельцев полей роутера, Podkop, hop и AWG; отдельно учесть локальный
   патч, списки, ключи и клиентские конфиги. Проверить доступность всех данных, необходимых
   для переноса на другой роутер и восстановления VPS. Снять защищённую копию с понятным
   способом восстановления и проверить читаемость/целостность без вывода секретов.
   Результат: опись без секретов, защищённая копия и список недостающих компонентов;
   данные боевого контура не переносятся в Git или обезличенные фикстуры.
2. **P0 — достоверные проверки и защита приоритета.** Исправить известный ложноположительный
   E2E VLESS: проверять фактический путь через прокси и отрицательный случай. Сохранить
   версию и проверяемый патч приоритета Podkop, сравнить штатные альтернативы; создать
   обезличенные фикстуры и тесты порядка служебных правил, исключений, LLM, общего списка
   и полного туннеля. Не применять патч к неподдерживаемой версии молча. Результат: тест
   выявляет сломанный путь и потерю приоритета; после обновления Podkop изменение заметно.
3. **P1 — модель схемы и импорт существующей установки.** Описать версии схемы, владение
   настройками, роли и ссылки на секреты; собрать инвентаризацию и dry-run импорта без
   изменения роутера/VPS. Показать конфликты и незнакомые пользовательские настройки.
   Результат: текущая схема представима без ручных правок, повторный импорт идемпотентен;
   конфликты и неподдерживаемые данные не затираются автоматически. Зависит от этапа 1.
4. **P1 — перенос и восстановление.** Реализовать защищённые backup/restore, проверку
   совместимости и целостности, план и откат. Проверить восстановление на чистом тестовом
   роутере к существующему тестовому hop; отдельно — восстановление тестового VPS. Результат:
   восстановлены роли, порядок, списки, ключи и доступы; повторный restore не меняет схему,
   отсутствие секрета или смена адреса показываются до применения. Зависит от этапов 1–3.
5. **P1 — LLM и загрузка списков.** Добавить управление секциями и списками через Warren,
   сохраняя пользовательские дополнения и независимость выходов. Реализовать проверку
   загрузки и сохранение последнего корректного набора, а также наблюдаемость маршрута и
   возраста списков. Результат: на стенде проверены пересечения правил, исключения, полный
   туннель, недоступный LLM и источник списков, reboot и обновление Podkop; отказ источника
   не уничтожает рабочий набор. Зависит от этапов 2–4.
6. **P1 — интерфейс управления hop.** Реализовать shell/TUI и LuCI для импорта нового VPS,
   проверки, просмотра страны и состояния, управления пулом и независимого выбора общего
   и LLM-выходов. На тестовом VPS проверить смену общего выхода и LLM, сохранение ролей,
   недоступный VPS, некорректный конфиг и откат без потери управления. Результат: типовые
   операции выполняются без ручного редактирования VPS и не переключают чужие роли. Зависит
   от этапов 3–4; этап 5 нужен для сквозной проверки всех ролей с роутера.
7. **P2 — ручной AWG hop.** Управлять отдельным транспортом роутер → VPS hop, сохраняя
   разделение общего и LLM-входов. На стенде проверить handshake, доступ до hop и внешнего
   выхода, недоступность UDP, разрыв, восстановление, смену endpoint и отсутствие петель.
   Результат: ручное переключение и откат работают, существующий клиентский `awg0` не меняется.
   Зависит от этапов 4–6.
8. **P2 — автоматическое восстановление и fallback.** Сначала согласовать допустимые
   переходы для каждой роли, регион LLM, поведение при полном отказе и возврат на основной
   путь; затем реализовать проверки и переключение с защитой от колебаний. Результат:
   матрица отказов проходит на стенде, переключения видны пользователю, прямой доступ и
   выход из разрешённой географии не включаются молча. Зависит от этапов 5–7.
9. **P1 — приёмка базового контура.** Чистая установка и
   перенос, reboot тестовых роутера и VPS, проверка отказа каждого канала, восстановления,
   UI и отсутствия секретов в логах. Отчёт отделяет выполненные проверки от непроверенных.
   Зависит от этапов 1–6; этапы 7–8 принимаются отдельно. Весь milestone считается готовым
   после приёмки всех этапов, включая AWG и автоматический fallback.
   Боевой роутер и VPS не используются для разрушающих проверок.

### Milestone 4 — OpenWrt Family Broadening

Статус: `done` для `25.x` — hardware E2E 2026-09-25 на fresh OpenWrt `25.12.5`: `40 PASS / 0 FAIL`. `24.x` не тестируется (решение 2026-09-25).

Цель milestone — поддержать любой minor-релиз внутри семейств `24.x` и `25.x`, а не только `24.10` и `25.12`. Семейства не расширяются: `26.x+` — отдельная политика (Milestone 18).

Реализованное поведение:

- `warren_openwrt_family("24.05.0")` → `"24"`;
- `warren_openwrt_family("25.07.2")` → `"25"`;
- `24.x` ожидает `opkg`, `25.x` ожидает `apk`;
- `26.x+` пока отклоняется до реализации Milestone 18.

Целевое поведение:

- любой `24.x.y` → семейство `24`, package manager `opkg`;
- любой `25.x.y` → семейство `25`, package manager `apk`;
- `openwrt_release_supported()` возвращает true для любого `24.*` и `25.*`;
- AmneziaWG exact/fallback resolver получает `rel` как есть и уже умеет работать с патч-версиями; нужно убедиться, что `warren_openwrt_family` не используется как ограничитель внутри AWG resolver-а.

Что меняется в коде:

- `warren_openwrt_family()` в `lib/versions.sh`: заменить case `24.10.*|24.10` и `25.12.*|25.12` на `24.*` и `25.*`:
  ```sh
  case "$rel" in
    24.*) printf "%s" "24"; return 0 ;;
    25.*) printf "%s" "25"; return 0 ;;
  esac
  ```
- `warren_expected_pkg_manager_for_release()`: case по семейству `24` → `opkg`, `25` → `apk`;
- `openwrt_release_supported()` в `lib/common.sh`: расширить regex с `'^(24\.10|25\.12)(\.|$)'` до `'^(24|25)\.'`;
- `warren_awg_protocol_version_for_release()`: логика уже параметрична по `major.minor.patch`, не использует семейство напрямую — проверить, что всё корректно для новых minor-версий;
- `WARREN_SUPPORTED_OPENWRT_FAMILIES` в `lib/versions.sh`: обновить значение с `"24.10 25.12"` на `"24 25"`;
- все диагностические сообщения, упоминающие конкретные minor-версии, обновить.

Acceptance:

- `warren_openwrt_family "24.05.0"` → `"24"`;
- `warren_openwrt_family "25.07.2"` → `"25"`;
- `check_openwrt` проходит без ошибок на `24.05.x` с `opkg` и на `25.07.x` с `apk`;
- AmneziaWG exact/fallback resolver корректно работает на `24.05.x` (ищет tag `v24.05.x`);
- diagnostics report содержит корректный `openwrt_family` для нового релиза;
- `24.10.x` и `25.12.x` ведут себя как раньше — без регрессий.

### Milestone 5 — Amnezia + QoS Live

Статус: `done`.

Acceptance:

- AmneziaWG ставится на `24.10.x` и `25.12.x`;
- создание, список, config/QR и удаление клиентов работают из shell и LuCI;
- QoS-профили `standard`, `priority`, `bulk`, `limit_1mbit`, `limit_10mbit`, `off` применяются через `nft`;
- QoS восстанавливается после reboot.

Что осталось проверить:

- regression после fresh install;
- `Amnezia` client create/list/config/QR/delete;
- QoS profiles `apply/off`;
- сохранение после reboot.

### Milestone 6 — Diagnostics, SNI Checker, LuCI Parity

Статус: `implemented`, требуется live regression.

Рабочие tools:

- `Diagnostics Podkop/VPS`;
- emergency DNS-fallback;
- VPS-side `SNI checker`;
- SNI apply flow: проверка отдельно, применение отдельно, изменения только после подтверждения;
- LuCI parity для diagnostics, SNI, Podkop status, Amnezia clients и QoS;
- Podkop health после reboot через связку `podkop status`, процесс `sing-box`, nft/routing rules, sing-box config, DNS и реальную связность.

Что осталось:

- прогнать diagnostics на живом Podkop после fresh install;
- проверить emergency DNS fallback;
- проверить SNI checker read-only flow;
- проверить SNI apply flow: backup, update VPS inbound, update report, update Podkop;
- убедиться, что `podkop status`, `sing-box`, nft/routing rules, DNS и реальная связность согласованы;
- проверить, что LuCI и shell показывают одинаковый статус.

Telegram bot не блокирует milestone: сервис ставится и стартует, но live Telegram API зависит от доступности Telegram с маршрута роутера.

Дополнения (добавлены по результатам архитектурного анализа):

- интегрировать `tools/wg-vless-chain-diagnostics.sh` как подпункт диагностики или `warren remote diag`; сейчас инструмент доступен только тем, кто знает о директории `tools/`;
- добавить JSON-строку результата прогона диагностики (`timestamp`, `mode`, `ok_count`, `warn_count`, `bad_count`, `last_error`) в конец лог-файла, чтобы можно было быстро агрегировать историю без чтения всего лога;
- добавить режим быстрой проверки `diagnostics --quick`: только active checks без полного snapshot (время, podkop runtime, proxy TCP), завершается за 10–15 секунд.

### Milestone 7 — Remote Admin

Статус: `implemented`, требуется стабилизация.

Уже реализовано:

- Mac хранит VPS profiles локально и запускает `warren remote`;
- VPS держит helper и каталог роутеров;
- роутер поднимает on-demand reverse tunnel и отвечает на polling;
- LuCI и SSH доступны через localhost forwards.

Что осталось:

- добить VPS Reality provisioning resilience;
- закрепить `3x-ui` version pin и API fallback;
- прогнать hardware E2E на fresh VPS: `3x-ui`, VLESS Reality, Warren report, `warren-remote`;
- прогнать автоматизированный router agent install на чистом OpenWrt;
- проверить polling `300s` и кнопку `Проверить сейчас`;
- стабилизировать автоматизированный Mac flow: list routers, request, tunnel, SSH/LuCI probes, close;
- убедиться, что после `auto`-прогона `warren` снова показывает меню;
- довести unattended daemon heartbeat и статусы `status/list`.

Дополнения (добавлены по результатам архитектурного анализа):

- добавить rotation по нескольким VPS endpoints в Remote Admin polling: если основной VPS недоступен, агент пробует следующий из списка `REMOTE_ADMIN_ENDPOINTS`; это уже поддержано конфигом, нужно убедиться, что fallback в агенте действительно работает и покрыт regression;
- добавить индикатор статуса Remote Admin в LuCI sidebar (подключён / ожидает / недоступен) без отдельного запроса; достаточно читать локальный state file агента.

### Milestone 8 — Self SNI

Статус: `design + implementation needed`.

Что осталось:

- оформить отдельный shell/LuCI сценарий `Self SNI`;
- решить, где выполняется проверка: router, VPS или оба;
- определить, только ли сценарий рекомендует значения или также применяет их;
- связать результат с существующим SNI report;
- добавить безопасный apply в Podkop/`3x-ui`;
- добавить rollback backup.

### Milestone 9 — Shadowsocks Fallback

Статус: `WIP placeholder`.

Что осталось:

- определить формат fallback report;
- добавить установку/настройку Shadowsocks на VPS;
- добавить Podkop backup channel apply;
- добавить LuCI card/status.

Пока milestone не начат, shell и LuCI показывают только placeholder и не меняют состояние роутера.

### Milestone 10 — RF Bundle

Статус: `WIP placeholder`.

Цель milestone — установка Warren без GitHub, OpenWrt downloads и других внешних
remote services во время install, если доступен заранее подготовленный
РФ-доступный mirror. Основной источник для первого варианта — Yandex mirror.

Архитектура:

- минимальный RF launcher:
  - POSIX shell, только код, нужный до `expand-root` и его выполнения;
  - скачивает RF catalog, проверяет SHA256, определяет OpenWrt release,
    package manager, target и arch;
  - скачивает только `base-preexpand` до расширения overlay;
  - сохраняет state и после reboot продолжает post-expand установку;
- RF catalog/manifest:
  - содержит версию Warren, supported targets, список bundles, размеры,
    sha256, зависимости и install order;
  - URL должны быть прямыми HTTP download links, совместимыми с BusyBox `wget`;
  - если Yandex Disk не даёт стабильную прямую ссылку, использовать Yandex
    Object Storage или другой РФ-доступный direct-download mirror;
- модульные архивы вместо одного большого bundle:
  - `base-preexpand` — только пакеты и скрипты, нужные для preflight,
    проверки времени/package manager и `expand-root`;
  - `base-postexpand` — полный базовый набор Warren после расширения overlay;
  - `warren-core` — `warren.sh`, `lib`, `assets`, `VERSION`, LuCI runtime files;
  - `podkop` — pinned Podkop installer и его offline dependencies;
  - `amneziawg` — `kmod-amneziawg`, `amneziawg-tools`, LuCI protocol/app
    packages строго под OpenWrt release, kernel, target и arch;
  - optional bundles: `luci`, `tg-bot`, `remote-admin`, `sni-checker`,
    `diagnostics`;
  - `vps` — VPS-side offline bundle для `3x-ui` installer/assets и Warren VPS
    helper без GitHub raw.

Первый supported scope:

- NanoPi R5S/R5C;
- OpenWrt `24.10.x` через `opkg`/`.ipk`;
- OpenWrt `25.12.x` через `apk`/`.apk`;
- router-side и VPS-side offline bundles.

Правила install flow:

- пункт `99` остаётся безопасным: если RF catalog или подходящий bundle не
  выбран/не найден, Warren только показывает ошибку и ничего не меняет;
- RF mode не ходит в GitHub/OpenWrt/GitHub releases, если нужные artifacts есть
  в mirror;
- если bundle не подходит под текущие OpenWrt release, package manager,
  target/arch или AWG kernel ABI, установка останавливается до изменений;
- большие компоненты скачиваются только после успешного `expand-root` и reboot.

Acceptance checks:

- fresh install на R5S/R5C OpenWrt `24.10.x`: pre-expand, reboot,
  post-expand, Warren menu;
- fresh install на R5S/R5C OpenWrt `25.12.x`: pre-expand, reboot,
  post-expand, Warren menu;
- отказ на неверный arch/target/kernel для AmneziaWG;
- отказ на повреждённый bundle или SHA256 mismatch до установки;
- resume после reboot продолжает RF flow, а не начинает заново;
- Podkop, AmneziaWG и VPS setup устанавливаются без GitHub/raw external fetch.

### Milestone 11 — USB Modem

Статус: `WIP placeholder`.

Что осталось:

- detect modem: USB device, network interface, uqmi/mbim/ppp availability;
- режимы: primary uplink или backup uplink;
- UCI network/firewall setup;
- status/diagnostics в shell и LuCI;
- rollback к обычному WAN.

Пока milestone не начат, shell и LuCI показывают только placeholder и не меняют состояние роутера.

### Milestone 12 — NaiveProxy

Статус: `WIP placeholder`.

Что осталось:

- отдельный сценарий настройки NaiveProxy на VPS;
- генерация client config/report;
- интеграция с Podkop как отдельный proxy source;
- LuCI card/status.

### Milestone 13 — Monitoring

Статус: `planned`.

Финальное решение:

- `luci-app-nlbwmon` остаётся для traffic per client;
- `luci-app-statistics` остаётся для общей системной статистики;
- NetData не включается в базовый install по умолчанию.

Что осталось:

- проверить `opkg` на `24.x` и `apk` на `25.x`;
- проверить enable hooks для `nlbwmon` и `collectd`;
- обновить roadmap и UI так, чтобы они ссылались на эту схему, а не на NetData.

### Milestone 14 — Version Pinning

Статус: `done` для `25.x` — hardware E2E 2026-09-25: fresh `25.12.5`, exact AWG release, Podkop `0.7.21`, 3x-ui `v3.5.0`, `40 PASS / 0 FAIL`. Fallback path AWG покрыт unit-тестами (same-kernel правило).

Сделано:

- policy по критичным зависимостям держится в `lib/versions.sh`;
- не пинятся все OpenWrt-пакеты: поддерживаются семейства `24.x` через `opkg` и `25.x` через `apk`;
- проверенный совместимый комплект: OpenWrt/AWG `25.12.5`, Podkop `0.7.21`, 3x-ui `v3.5.0`;
- hardware E2E устанавливает exact AWG packages и проверяет kernel module, `awg` keygen и netifd protocol, но не создаёт `awg0` и не меняет маршруты;
- пинятся `3x-ui`, Podkop installer, Warren bundle и Remote Admin protocol как компоненты, которые могут сломать API/CLI/протокол;
- не пинятся зависимости, которые ставит сам Podkop, но проверяется поведение `sing-box`/`xray` в diagnostics;
- для AmneziaWG используется источник `Slava-Shchipunov/awg-openwrt`, потому что `kmod-amneziawg` зависит от exact OpenWrt/kernel/target build;
- для AmneziaWG сначала ищется exact release `v${DISTRIB_RELEASE}`, а если его нет — предлагается nearest same-family fallback в shell и автоматически пробуется fallback из LuCI;
- force-install для AWG fallback не используется.

Что осталось проверить:

- fresh install на OpenWrt `25.12.x` через `apk` (`24.10.x` не тестируется);
- exact AmneziaWG release path;
- fallback AmneziaWG release path;
- diagnostics report на живом роутере с Podkop, AmneziaWG и VPS.

Что это даёт:

- одинаковое поведение на fresh install и на повторной установке;
- меньше регрессий из-за API/CLI несовместимости upstream;
- явный контроль над тем, какие именно версии считаются tested and supported;
- безопасный AWG fallback без смешивания пакетов разных OpenWrt-семейств.

### Milestone 15 — Network Resilience & Download Integrity

Статус: `done`.

Цель milestone — сделать сетевые операции Warren устойчивыми к временным сбоям и проверяемыми по целостности. Особенно важно для пользователей из РФ, где CDN и raw.githubusercontent.com периодически недоступны.

Retry/backoff:

- `warren_wget_retry url out [expected_sha [label]]` добавлен в `lib/common.sh`;
- стратегия: 3 попытки с задержками 0s, 5s, 15s;
- при исчерпании попыток — `fail` с понятным сообщением;
- retry добавлен в `download_file`, `fetch_lib`, `fetch_asset`, `warren_install_bootstrap_file` и самообновление;
- bootstrap и runtime используют одну семантику backoff; симуляция сетевого сбоя покрыта regression test.

SHA256 manifest для Warren-файлов:

- `SUMS.txt` находится рядом с `VERSION`; формат: `sha256  filename`;
- `tools/update-sums.sh` атомарно обновляет manifest и `SUMS_SHA256` в `VERSION`, `--check` ловит stale manifest;
- lib-файлы, assets, LuCI payload, bootstrap и самообновление проверяют SHA256 до замены;
- при mismatch скачанный файл удаляется и Warren падает с явным сообщением;
- `WARREN_SKIP_HASH_CHECK=1` позволяет обойти manifest только в dev-режиме.

Acceptance:

- симуляция временного обрыва сети: Warren повторяет попытку и продолжает установку;
- подмена lib-файла в download: Warren обнаруживает несоответствие SHA256 и останавливается;
- dev-режим с `WARREN_SKIP_HASH_CHECK=1` проходит без manifest;
- самообновление проверяет SHA256 перед заменой `warren.sh`.

Live regression: OpenWrt `25.12.5`, persistent manifest и 18 runtime payload-файлов проверены на R5S; короткий E2E после установки — `35 PASS / 0 FAIL`.

### Milestone 16 — Security Hardening

Статус: `done`.

Цель milestone — устранить архитектурные уязвимости, которые существуют независимо от того, что Warren работает с root-правами.

Реализовано:

- `load_conf_if_exists` читает только whitelist ключей и не source-ит конфиг;
- `save_conf` сохраняет backward-compatible shell-quoted формат;
- `conf_set` присваивает только явно поддержанные ключи через `case`;
- `ask()` использует `warren_set_var` без `eval`;
- после успешного VPS setup `VPS_ROOT_PASSWORD` очищается в `warren.conf` и runtime state;
- приватный VPS report остаётся с правами `0600` и содержит recovery copy плюс пояснение об очистке конфига;
- `log()` полностью маскирует сообщения, содержащие `PASSWORD`, `TOKEN` или `SECRET`.

Acceptance:

- файл `warren.conf` с дополнительными shell-командами не приводит к их выполнению при load_conf;
- `VPS_ROOT_PASSWORD` отсутствует в `warren.conf` после завершения VPS setup;
- `warren.log` не содержит plaintext паролей или токенов;
- `warren.conf` с предыдущими версиями читается корректно.

Live regression: на R5S подтверждены `report=0600`, очистка пароля из рабочего конфига, redaction лога и отсутствие исполнения command-like строки; полный короткий E2E после изменений — `35 PASS / 0 FAIL`.

### Milestone 17 — Podkop Watchdog

Статус: `implemented`, core live regression пройден.

Цель milestone — обеспечить автоматическое восстановление Podkop/sing-box после сбоя без участия пользователя.

Реализовано:

- отдельный procd service `/etc/init.d/warren-watchdog` и worker `/usr/libexec/warren/warren-watchdog`;
- loop с `WARREN_WATCHDOG_INTERVAL` (default `60s`);
- engine определяется точно через `/proc/<pid>/comm`, потому что BusyBox `pgrep -x` дал false negative на живом R5S;
- health требует `sing-box` и активные policy rules Podkop;
- restart delay, ограниченные ступени backoff `60s`, `120s`, `300s`, затем состояние `exhausted`;
- стабильное окно `WARREN_WATCHDOG_STABLE_WINDOW` (default `600s`) сбрасывает счётчики;
- состояние атомарно хранится в `/etc/warren/warren-watchdog.state`.

Уведомления:

- если настроен Telegram-бот, watchdog отправляет сообщение при перезапуске Podkop;
- формат: `[Warren Watchdog] Podkop перезапущен на <hostname> в <time>. Причина: sing-box не найден.`
- при исчерпании попыток: уведомление с пометкой «требуется ручное вмешательство».

Управление:

- `warren --watchdog status|enable|disable|reset|run-once`;
- LuCI card показывает installed/enabled/running/state, restart/failure counters и последнюю причину;
- LuCI кнопки: включить, выключить, сбросить счётчик;
- Watchdog включается автоматически после успешной настройки Podkop в `auto`/`podkop_setup`.

Acceptance:

- при kill sing-box watchdog его перезапускает в течение `WARREN_WATCHDOG_INTERVAL * 2` секунд;
- после 3 быстрых сбоев подряд watchdog переходит в backoff и не перезапускает бесконечно;
- Telegram-уведомление о перезапуске приходит если бот настроен;
- watchdog выживает после reboot роутера;
- `warren --watchdog status` корректно показывает состояние из shell и LuCI.

Live regression на R5S/OpenWrt `25.12.5`:

- точный PID `sing-box` завершён контролируемо;
- Watchdog зафиксировал `sing-box-not-running`, выполнил один Podkop restart и восстановил engine;
- policy rule и foreign HTTPS после восстановления работают;
- после reboot изменился boot ID, Watchdog остался enabled/running, `sing-box`, rules и HTTPS восстановились;
- hardware E2E перед fault injection: `35 PASS / 0 FAIL`.

Не проверено автономно: фактическая доставка Telegram alert, потому что на тестовом роутере нет настроенного bot token/chat.

### Milestone 18 — OpenWrt 26.x+ Graceful Compatibility

Статус: `implemented`, simulation regression пройден.

Цель milestone — Warren не должен категорически отказываться запускаться на семействах `26.x` и выше, которые не существовали при написании кода. Поддержка `24.x` и `25.x` закрыта Milestone 4.

Реализовано:

- для major release `26` и выше family помечается `unknown/graceful`;
- Warren выводит `WARN` и предлагает явное подтверждение;
- package manager определяется эвристически (`apk`, затем `opkg`);
- diagnostics VERSION POLICY помечает такой релиз как `unknown/graceful`;
- `WARREN_ALLOW_UNKNOWN_OPENWRT=1` убирает prompt для CI/автоматических прогонов.

AmneziaWG:

- exact/fallback resolver получает реальный release и package manager;
- отсутствие exact/fallback packages завершается явной ошибкой с release/arch/target, без force-install.

Acceptance:

- Warren запускается на условном `26.01.0` с предупреждением, но без краша;
- при `WARREN_ALLOW_UNKNOWN_OPENWRT=1` нет интерактивного prompt;
- diagnostics отчёт содержит корректный VERSION POLICY блок для `26.x`;
- `24.x` и `25.x` не затронуты (покрыты Milestone 4).

Regression:

- POSIX tests покрывают `26.01.0`, будущий `30.2.1` и noninteractive flag;
- аппаратная регрессия остаётся на поддерживаемом R5S/OpenWrt `25.12.5`;
- фактический `26.x` image пока не существует в тестовом наборе, поэтому hardware validation graceful path будет добавлен после выхода такого релиза.

### Milestone 19 — AmneziaWG Obfuscation by Default

Статус: `implemented`, hardware-проверка на R5S/OpenWrt `25.12.6` 2026-11-06 (решение 2026-09-25: остаёмся на AWG для доступа «устройства → роутер», VLESS-вход на роутере не делаем).

Реализовано (2026-11-06):

- `awg_generate_obfuscation` (`lib/amneziawg.sh`) генерирует параметры по правилам ниже; случайность — `tr -dc 0-9 </dev/urandom`:
  в BusyBox OpenWrt 25.12 нет `od`, а `awk printf "%d"` упирается в `2^31-1` (первая версия на этом зависала);
- единый источник — UCI `network.awg0.awg_*`: `ensure_awg_obfuscation_defaults` берёт явный `AWG_*` > UCI > новые значения
  (только для ещё не настроенного сервера); TG-бот (`amz_obfuscation_defaults`) читает только UCI и не выпускает конфиг без параметров;
- `awg0` может жить рядом с обычным `wg0`: подсеть берётся из UCI или первая свободная `10.10.N.0/24` (`10.10.10` часто занят `wg0`),
  порт — из UCI или случайный свободный `20000..60000`; endpoint без порта получает порт сервера, а старый `:51820` для нового сервера переводится на новый порт;
- ротация: режим `amnezia_rotate_obfuscation` и пункт 6 в «Управлении Amnezia» — новые параметры в UCI, перевыпуск всех `clients/*.conf` с сохранением ключей
  (LuCI-кнопки и TG-кнопки пока нет: TG и LuCI отдают уже перевыпущенные файлы);
- diagnostics: `awg_obfuscation=wireguard-compatible` + WARN, отдельный WARN на порт `51820`;
- изменения пиров/порта применяются `network reload` + `ifup awg0` вместо `network restart` (см. находку ниже).

Hardware 2026-11-06 (стенд, рядом с боевым `wg0`): `awg0` получил `10.10.20.0/24`, порт `41463`, 8 клиентов — все конфиги совпадают с UCI.
Клиент в netns: на проводе 5 junk-пакетов (71–469 байт), init `292` байта (`148+S1`), response `172` (`92+S2`), пакеты данных начинаются с `H4`, а не с `04000000`;
трафик клиент → `awg0` → Podkop → VLESS — HTTP 200, Exclusion — напрямую.

Находки по пути (исправлено):

- каждый create/delete AWG-клиента (shell, LuCI, TG) делал `/etc/init.d/network restart`: WAN всего дома падал примерно на 35 с, Podkop оставался
  сломанным (`missing default interface`) до ручного рестарта, а watchdog за 8 созданных клиентов выжигал бюджет перезапусков и уходил в `exhausted`;
- watchdog в первую минуту после загрузки дважды перезапускал Podkop (тот ещё качает списки, sing-box стартует позже) — добавлен
  `WARREN_WATCHDOG_BOOT_GRACE` (180 с по умолчанию).

Осталось: кнопки ротации в LuCI и TG; `--install-luci` не обновляет уже установленные сервисы (worker watchdog, `/usr/bin/warren-tg-bot`) —
после обновления Warren их нужно переустановить (`warren --watchdog enable`, режим `tg_bot`).

Проблема: текущие дефолты `Jc=4 Jmin=40 Jmax=70 S1=0 S2=0 H1..H4=1..4`, порт `51820` дают рукопожатие, побайтово совпадающее с обычным WireGuard (тот же тип сообщения и размер 148 байт, стандартный порт). Обфусцированы только junk-пакеты перед рукопожатием, поэтому сигнатурный DPI распознаёт трафик как WireGuard.

Целевые дефолты для новой установки (генерируются один раз на сервер и хранятся в UCI `network.awg0`):

- `H1..H4` — случайные, попарно различные, вне `1..4`, в диапазоне `5..2147483647`;
- `S1`, `S2` — случайные ненулевые `15..150`, при этом `S1 + 56 != S2` (иначе размеры init/response снова совпадают);
- `Jc` `4..8`, `Jmin`/`Jmax` в пределах `40..1000`, `Jmin < Jmax`;
- порт — случайный из `20000..60000` вместо `51820` (переопределяется явно);
- AWG 2.0: `I1` (имитация другого протокола) — только опцией, после проверки поддержки в клиентах AmneziaVPN/AmneziaWG для macOS/iOS/Android.

Единый источник параметров:

- после настройки сервера все генераторы клиентских конфигов читают параметры из UCI `network.awg0.awg_*`, а не из дефолтов в коде: `lib/amneziawg.sh` (`create_amneziawg_peer_config`) и `payload/warren-tg-bot` (`amz_obfuscation_defaults` сейчас захардкожен `H=1..4, S=0`);
- LuCI, shell и TG выдают одинаковые конфиги.

Существующие установки:

- параметры не меняются автоматически — иначе все выданные клиенты перестанут подключаться;
- отдельное действие «Перегенерировать обфускацию AWG» (shell, LuCI, TG): новые параметры → перезапуск `awg0` → перевыпуск конфигов/QR всем клиентам с явным предупреждением;
- diagnostics помечает `WARN`, если на сервере стоят WireGuard-совместимые значения (`S1=S2=0`, `H=1..4`) или порт `51820`.

Acceptance:

- fresh install генерирует параметры по правилам выше; повторный прогон не меняет их;
- конфиг клиента из shell, LuCI и TG совпадает с UCI сервера;
- клиент AmneziaWG с новым конфигом подключается (hardware E2E: handshake + трафик);
- rotate перевыпускает конфиги и старые перестают работать;
- tests: генератор соблюдает ограничения (`S1+56≠S2`, различные `H`, диапазоны), парсинг параметров из UCI.

Проверка эффекта (вне CI): рукопожатие WG vs AWG-по-новым-дефолтам из реально используемых сетей (мобильные операторы, чужой Wi-Fi).

### Milestone 20 — Local Settings Backup (Mac)

Статус: `implemented` (локальные проверки проходят; live-прогон на R5S ещё не делался).

Проблема: пользовательские списки Podkop (десятки доменов в белом и чёрном списках, IP напрямую и в
обход) живут только в UCI на роутере. Любая перепрошивка, `expand-root` или чистая переустановка
Podkop теряет их, а Warren до этого умел восстанавливать только канал (VLESS) и собственный конфиг.

Решение: Mac-side инструмент `tools/warren-settings.sh` (меню 17, `warren settings ...`).

- Снимок: `uci export podkop` по SSH → `podkop.uci` (полный, канонический источник), `sections.tsv`
  (ref, type, `connection_type`) и `lists/` — по одному текстовому файлу на опцию, значение в строке.
  Схему хранит `lists/index.tsv` (файл, kind, секция, тип секции, опция, количество), поэтому
  текстовые файлы можно править руками между save и restore.
- Что попадает в снапшот: любая опция списочного вида в любой секции (`user_domains`, `user_subnets`,
  `fully_routed_ips`, `routing_excluded_ips`, `community_lists`, `*_list_type`, `*_domains`, `*_subnets`,
  `*_ips`). Явно исключены `*proxy*` (ссылки и каналы — это Podkop-настройка Warren, не список
  пользователя) и `source_network_interfaces` (им управляет Warren при патче private iface).
  Секции не хардкодятся: `main`, `settings`, `Exclusion` и любые пользовательские обрабатываются
  одинаково, безымянные (`@section[N]`) читаются и сравниваются, но не создаются заново.
- Восстановление: `delete` + `add_list` (или `set` для скалярных `*_list_type`) потоком в `uci -q batch`,
  затем `uci commit podkop` и `/etc/init.d/podkop restart`. Передаются только данные, своих скриптов
  на роутере не появляется. `--merge` объединяет снапшот с текущими списками (ничего не удаляется),
  по умолчанию — замена. Отсутствующая секция создаётся вместе со своим `connection_type`.
- Безопасность процедуры: перед применением снимается снапшот текущего состояния роутера (не двигая
  `latest`) и печатается готовая команда отката; `--dry-run` показывает и человеческий diff, и
  сгенерированные команды; после применения состояние перечитывается и сверяется со снапшотом.
- Секреты: даже обычный снимок содержит полный `podkop.uci`, в котором могут быть VLESS-ссылки
  и другие доступы; вся папка снимка требует защиты и не должна попадать в Git. `--all`
  дополнительно сохраняет другие uci-пакеты и `warren.conf` в `extra/`; это не полный backup
  hop, AWG-ключей или файлов списков. Безопасное полное восстановление — Milestone 22.

Acceptance:

- save → restore на один и тот же роутер не меняет списки (diff пустой) — закрыто тестами на фикстуре;
- значения с кавычками выживают round-trip (`o'reilly.com`);
- `replace` убирает то, чего нет в снапшоте; `merge` сохраняет добавленное на роутере;
- live: снять списки с R5S, переустановить Podkop, восстановить, проверить `uci show podkop` и работу
  правил — остаётся к проверке на железе.

### Milestone 21 — Home Dashboard (главная страница LuCI)

Статус: `planned` (идея 2026-11-07, после переезда боевого R5S на 25.12.6).

Проблема: чтобы понять, всё ли в порядке, сейчас надо обойти Podkop, WireGuard, AmneziaWG,
страницу Warren, Vivpn и логи — или зайти по SSH. Базовые действия тоже разбросаны по разделам.

Цель: открыл LuCI — на первом экране коротко видно состояние всего и есть кнопки для базовых
действий. Без захода в подразделы и без SSH.

Статусы (одна строка или плитка на подсистему, зелёный/жёлтый/красный + короткая причина):

- WAN: up/down, внешний IP, аптайм линка;
- Podkop: sing-box жив, активный канал, проверка listed-домена (fake-IP + HTTP), время обновления списков;
- watchdog: `STATUS`, последний перезапуск и причина;
- WireGuard / AmneziaWG: сколько клиентов на связи (рукопожатие за 3 мин) из скольких, по именам;
- QoS: активные лимиты;
- TG-бот: запущен ли (procd `running`, а не только `enabled` — см. падение бота при переезде);
- Vivpn: если стоит `/usr/bin/vivpn` — поднят/опущен, время до разрыва сессии, срок сертификата ASA;
- система: версия OpenWrt и Warren, свободное место, память, температура.

Действия (каждое — одна кнопка с подтверждением, результат в той же плитке):

- перезапустить Podkop, обновить списки;
- перезапустить WG/AWG без `network restart`;
- AWG: добавить клиента, показать QR существующего;
- Vivpn: поднять/опустить (одна попытка — защита дефекта 7 сохраняется);
- перезапустить бота;
- снять диагностику (`warren diag`) и скачать.

Как делать:

- виджеты встраиваются в штатную главную LuCI через `/www/luci-static/resources/view/status/include/*.js`
  (так устроена Status → Overview), а не отдельной страницей — тогда это и есть первый экран после входа;
- данные — через один rpcd-метод, который отдаёт JSON по всем подсистемам за один вызов; действия —
  через `warren-luci-run` и режимы из `WARREN_MODES`, новые ACL — в `luci-app-warren.json`;
- Vivpn — необязательная плитка: модуль живёт в приватном репо, дашборд лишь вызывает `vivpn status`,
  если команда есть;
- проверить на 24.10 (opkg) и 25.12 (apk), в светлой и тёмной теме, на телефоне.

Acceptance:

- первый экран после входа в LuCI показывает все подсистемы без перехода в подразделы;
- статусы считаются не дольше ~2 с и не дёргают сеть (кроме одной проверки listed-домена);
- каждое действие из списка работает с первого экрана, опасные — с подтверждением;
- секреты (ключи, пароли, VLESS-ссылки) на дашборде не выводятся.

### Проверка обновления VPS — 2026-10-07

- Fresh reinstall через VPS flow на тестовом VPS из `.env`, Ubuntu 22.04.5 LTS amd64: 3x-ui `3.9.0`, bundled Xray `26.9.30`. Xray upstream помечает этот релиз как prerelease; он входит в стабильный релиз панели.
- Installer SHA256: `18616fe26c8f6c92db6daa2dcd7cd53c5143ee69ecfd26d8ea6dc9b2c78607a6`; официальный installer проверяет checksum release archive и загружает скрипты из заданного tag.
- SSH/key exchange, installer, admin setup, panel health/login, Reality inbound, VPS report и Remote Admin helper: успешно. HTTPS через отдельный Xray client к Reality inbound на loopback и с Mac через публичный адрес VPS: HTTP 200 в обоих случаях.
- Перед переустановкой сохранён backup `/etc/x-ui` и `/root/.warren` в `/root/warren-backups/`.
- APT upgrade теперь использует `--with-new-pkgs`: обновления с новыми зависимостями проходят без удаления пакетов. На тестовом VPS обновлены netplan, fwupd, sosreport; `dnsmasq-base` остаётся отложенным штатной политикой APT.
- Системные пакеты остаются на обновляемых репозиториях ОС; версии Ubuntu-пакетов не фиксируются глобально для всех поддерживаемых дистрибутивов. Xray закрепляется составом релиза 3x-ui. Локальные проверки `tools/check.sh`: 71 PASS / 0 FAIL. Полный router/hardware E2E этим VPS-прогоном не проверяется.
