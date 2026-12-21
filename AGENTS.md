# Warren

POSIX `sh` установщик/помощник для OpenWrt (NanoPi R5S/R5C): basic + expand-root → VPS (3x-ui, VLESS Reality)
→ Podkop → AmneziaWG → QoS, Watchdog, TG-бот, Remote Admin, LuCI UI.

- Карта кода: [docs/INDEX.md](docs/INDEX.md). Все функции по файлам: [docs/SYMBOLS.md](docs/SYMBOLS.md).
- Roadmap и статусы milestones — только в [TECHNICAL_README.md](TECHNICAL_README.md#milestones-разработки).

## Правила

- Существующий shell-код роутера — только POSIX `sh` + BusyBox (ash): без bash-измов, `local`, массивов, `[[ ]]`, GNU-флагов (`payload/check-sni.sh` для VPS — bash).
- Новый компонент маршрутизации в `core/` — Go, по контрактам `docs/warren-next/docs/W0_DECISIONS.md`.
  Mihomo остаётся отдельным процессом, не Go-зависимостью Warren. Go не меняет правила legacy shell/payload.
  Dev-лаборатория `tools/mihomo-lab/` работает только в изолированном Docker; она не поставляется на роутер.
- Не использовать `eval` и не source-ить конфиг; новые ключи `warren.conf` добавлять в
  `warren_assign_config_key` (`lib/state.sh`), поля LuCI-формы — в `write_form_env` (`controller/warren.lua`).
- Новый файл в `lib/`, `assets/` или `payload/`: добавить в `WARREN_LIB_LIST` / `WARREN_ASSET_LIST` /
  `WARREN_PAYLOAD_LIST` (`warren.sh`) — это единственный манифест; `check.sh` ловит пропуски.
- Новый режим — одна строка в `WARREN_MODES` (`lib/modes.sh`): меню, диспетчер и resume строятся из неё;
  кнопка LuCI (`name="mode" value="..."`) должна ссылаться на режим из реестра — это проверяет `tests/run.sh`.
- Сервисы для роутера/VPS — отдельные файлы в `payload/`, ставятся через `warren_install_payload`;
  они работают отдельным процессом и не видят `lib/*.sh`. Не встраивать скрипты heredoc-ом.
- Сообщения пользователю — на русском; секреты не логировать (`log` маскирует PASSWORD/TOKEN/SECRET).

## После изменений

```sh
sh tools/update-sums.sh   # если менялся любой runtime-файл (warren.sh, lib, assets, luci-app-warren)
sh tools/gen-index.sh     # если добавлены/переименованы функции или файлы
sh tools/check.sh         # всё локально: syntax, SUMS, SYMBOLS, tests/run.sh, upload bundle
```

При появлении `core/go.mod`: обязательны offline `go test ./...`, `go vet ./...` и сборка
`CGO_ENABLED=0 GOOS=linux GOARCH=arm64`; эти проверки не требуют сети/роутера и не запускают apply.
Отдельная проверка движка: `python3 tools/mihomo-lab/run.py` (Go/Docker, закреплённые архивы;
результаты и бинарники — только в `.warren-dev/`). Она не добавляется в обязательные проверки legacy shell.

Живой прогон: `sh tools/test-e2e.sh` (нужен R5S на 192.168.1.1 и VPS из `.env`). Не коммитить `.env`,
`tools/os/`, `tools/test-runs/`, `diagnostics/`, `.warren-dev/`.

## Работа над Warren 2.0

- Задачи и предложения ведутся в GitHub Issues. Реализация по назначению владельца с меткой `v2-ready`.
- Для внешнего участника — ветка в личном форке и Draft PR с явной базой `delonet-ai/Warren:v2`. Слияние и выпуск выполняет владелец. PR участников в `main` не открывать.
- Согласовывать изменения общих интерфейсов до реализации. Разные задачи вести в отдельных ветках.
- Использовать синтетические данные и изолированные среды. Работа с реальным оборудованием и внешними VPS требует отдельного разрешения. Никогда не публиковать ключи, персональные ссылки, приглашения, дампы и отчёты стенда.
