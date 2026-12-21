# Источники и использование опыта

Срез исследования: 05.12.2026. Ссылки на версии фиксируют исследованное состояние;
это не отчёт о проверке R5S. Основной движок выбран mihomo, отдельным процессом.
Статусы и roadmap — только в [Milestone 23](../../../TECHNICAL_README.md#milestone-23--единый-warren-и-маршрутизация-на-mihomo).

## Основание выбора, 05.12.2026

Пользователь подтвердил выбор mihomo после проверки его использования в
[OpenClash](https://github.com/vernesong/OpenClash/blob/master/README.md): проект прямо
описывает себя как клиент mihomo для OpenWrt. Это подтверждение практического применения
движка в целевой ОС; совместимость нашей схемы и конкретной сборки на R5S проверяется отдельно.
В [ветке Alpha](https://github.com/MetaCubeX/mihomo/commits/Alpha/) продолжаются изменения
сетевого кода; последний проверенный commit —
[8800161](https://github.com/MetaCubeX/mihomo/commit/8800161758a6203680a83c4ed96c96b17e48576a)
от 04.12.2026 UTC. Выбираем готовый движок отдельным процессом, без собственного форка ядра.

## Несоответствие источника, проверка 05.12.2026

Главная страница MetaCubeX/mihomo и default-ветка main сейчас показывают Python Pydantic-
библиотеку для Honkai: Star Rail. Это подтвердили web-чтение, публичный GitHub API и raw
README. Причина не установлена; предположение о причине не используется в архитектуре.

Проверенные отдельные источники proxy engine:

- [README ветки Meta](https://github.com/MetaCubeX/mihomo/blob/Meta/README.md) описывает
  HTTP/SOCKS, VLESS, DNS/FakeIP, группы и API.
- [Go-модуль тега v1.19.34](https://github.com/MetaCubeX/mihomo/blob/v1.19.34/go.mod)
  содержит module github.com/metacubex/mihomo и Go-зависимости.
- read-only `git ls-remote --symref` подтвердил: HEAD/main —
  008b91bfe8c0e2daca0ab69061efd9ea1ad71bd2; Meta и тег v1.19.34 —
  0455d0d28c4526937380505153e65a843d8612e8; Alpha —
  8800161758a6203680a83c4ed96c96b17e48576a.
- Публичный API release/latest вернул v1.19.34 от 11.11.2026.

Это доказывает наличие кода proxy engine в конкретных refs, но само по себе не доказывает
происхождение всех бинарных артефактов и не объясняет содержимое main. На W0 нужно связать
проверенный source commit, доверенный upstream и конкретный пакет/digest. Эта связь для
изолированной лаборатории зафиксирована ниже; на роутер артефакты ещё не устанавливались.
Описание корневой страницы не используется
как доказательство функций, перечисленных в архитектуре.

## Проверка конкретного артефакта и протокола, 06.12.2026

[Build 42974987698](https://github.com/MetaCubeX/mihomo/actions/runs/42974987698) завершён
успешно на commit 0455d0d28c4526937380505153e65a843d8612e8 из Alpha.
[Workflow этого commit](https://github.com/MetaCubeX/mihomo/blob/0455d0d28c4526937380505153e65a843d8612e8/.github/workflows/build.yml)
строит матрицу платформ и при выпуске переносит Alpha в Meta/создаёт тег. Это объясняет
путь публикации кода, но не причину содержания main.
[Workflow OpenClash](https://github.com/vernesong/OpenClash/blob/master/.github/workflows/compile_meta_core.yml)
явно клонирует этот upstream/Alpha и собирает ядро для OpenWrt.

SHA256 архива mihomo Linux ARM64 совпал с Release API, а `go version -m` подтвердил source
commit. Бинарник не является побайтово воспроизводимой проверенной сборкой:
`vcs.modified=true`, workflow обновляет CA bundle перед build. Все ограничения и точные
digest находятся в [lock](../lab/engine.lock.json).

В [изолированной лаборатории](../../../tools/mihomo-lab/README.md) прошли 36 проверок,
включая настоящий VLESS Reality handshake с текущим Xray-пином Warren v25.12.8.
Архив Xray также сверён с Release API и lib/versions.sh; в нём нет встроенной vcs.revision.

Toolchain и целевая платформа сверены с первичными источниками:
[Go downloads](https://go.dev/dl/?mode=json),
[OpenWrt profiles 25.12.6](https://downloads.openwrt.org/releases/25.12.6/targets/rockchip/armv8/profiles.json),
[SDK checksums](https://downloads.openwrt.org/releases/25.12.6/targets/rockchip/armv8/sha256sums).
Для guard исследованы [ruleset fw4](https://github.com/openwrt/firewall4/blob/master/root/usr/share/firewall4/templates/ruleset.uc)
и [init firewall](https://github.com/openwrt/firewall4/blob/master/root/etc/init.d/firewall):
flow-offload стоит до chain-prepend forward, START=19 не доказывает безопасный boot при
ошибке firewall. Эти ссылки относятся к прочитанному master, а не к уже проверенному
пакету точного образа; W2/W3 обязаны сверить реальные hooks и kernel.

## Собственный код и границы переноса

[Карта кода](../../INDEX.md), [реестр режимов](../../../lib/modes.sh),
[Milestone 22](../../../TECHNICAL_README.md#milestone-22--управляемая-маршрутизация-llm-списков-и-vps-hop)
и [FUNCTIONALITY.md](FUNCTIONALITY.md) описывают существующий объём Warren.
Патч [приоритета Podkop](../../patches/podkop-0.7.24-llm-priority.patch) и
[четыре локальных сценария](../../../tests/test-podkop-priority.py) фиксируют требуемый
эффект; новый компилятор не должен воспроизводить привязку к имени Anthropic-out.
Исторические архивы/права не разрешают новые изменения боевого устройства.

## Mihomo

| Источник | Для чего нужен |
|---|---|
| [Release v1.19.34](https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.34) | Закреплённый лабораторный Linux ARM64; аппаратная приёмка R5S отдельно |
| [Пример конфигурации v1.19.34](https://github.com/MetaCubeX/mihomo/blob/v1.19.34/docs/config.yaml) | Группы, providers, controller, VLESS Reality и XHTTP; примеры не заменяют стенд |
| [CLI исходник v1.19.34](https://github.com/MetaCubeX/mihomo/blob/v1.19.34/main.go) | Флаги -t/-d/-f; проверка кандидата в изолированном home |
| [DNS](https://wiki.metacubex.one/en/config/dns/) | FakeIP, исключения и DNS-направления; сверять функции с закреплённой версией |
| [Группы](https://wiki.metacubex.one/en/config/proxy-groups/) | Использовать select/url-test/fallback/load-balance вместо второго собственного алгоритма |
| [Fallback-код v1.19.34](https://github.com/MetaCubeX/mihomo/blob/v1.19.34/adapter/outboundgroup/fallback.go) | Пустая группа и все dead nodes — разные случаи, проверять отдельно |
| [API](https://wiki.metacubex.one/en/api/) | Наблюдение и управление движком; HTTP success не является commit поколения Warren |
| [Configs API v1.19.34](https://github.com/MetaCubeX/mihomo/blob/v1.19.34/hub/route/configs.go) | Понять границы reload/patch, не считать engine reload общей транзакцией OpenWrt |
| [Правила](https://wiki.metacubex.one/en/config/rules/) | Domain/IP/source-условия, порядок и ограничения компиляции |

Опубликованная документация может описывать более новые возможности, чем stable-пакет.
Capabilities должны быть проверены на выбранном артефакте. На Unix controller socket
нельзя рассчитывать на проверку secret вместо защиты правами файловой системы.

## Другие проекты

| Источник | Что сохраняем как опыт |
|---|---|
| [Оригинальный Podkop, c654bf5](https://github.com/itdoginfo/podkop/tree/c654bf5da75309754e3fb63b9441981db65fff68) | Совместимость импорта, UCI, причины локальных патчей |
| [Go podkop-experimental, 09142de](https://github.com/podkop-net/podkop-experimental/tree/09142dea5d1e5cc0cf29e4c40cf835c022c681c2) | Разделение модели/плана/применения, откат и тестовые сценарии; не база репозитория |
| [NetShift, 95cbcc5](https://github.com/yandexru45/netshift/tree/95cbcc5f259390a2904775ea7c0ea0844e1d3afb) | Политики отказа и UX, OpenWrt regression-сценарии |
| [Okop, bacefe7](https://github.com/trahelman/okop/tree/bacefe7ad576e202144127580a66297f68fced16) | Сохранение DNS и списков, стенд с отдельным LAN-клиентом |
| [podkop-engine, 32bd083](https://github.com/podkop-net/podkop-engine/tree/32bd0833e51a79a29a5bb0fa16ae5e364ac22844) | Цена зависимости от встроенного API и случаи несовместимости; не новая обязательная зависимость Warren |
| [OpenClash](https://github.com/vernesong/OpenClash) | Практика использования mihomo в OpenWrt; не основа всего интерфейса/репозитория Warren |
| [Xray-core](https://github.com/XTLS/Xray-core) | Существующий серверный контур VPS; совместимость VLESS/REALITY проверяется отдельно |

## PR как требования

| Источник | Поведение для собственной реализации | Проверки |
|---|---|---|
| [#450](https://github.com/itdoginfo/podkop/pull/450) | Существующий файл не исключает список из новой генерации | T13–T17 |
| [#456](https://github.com/itdoginfo/podkop/pull/456) | Последовательные lifecycle-операции без дубликатов и гонок | T13–T14 |
| [#351](https://github.com/itdoginfo/podkop/pull/351) | Direct-исключение согласовано с DNS/FakeIP | T04, T07–T08 |
| [#411](https://github.com/itdoginfo/podkop/pull/411) | Пользовательский порядок; отдельно priority выше полного устройства | T01–T05 |
| [#467](https://github.com/itdoginfo/podkop/pull/467) | Статус действующей схемы, а не one-shot init-процесса | T11, T25, T31 |
| [#462](https://github.com/itdoginfo/podkop/pull/462) | Защита restart/update и явные ограничения cold boot/IPv6 | T11–T14, T29–T30 |
| [#457](https://github.com/itdoginfo/podkop/pull/457) | Импорт больших списков без лишних процессов/повторной склейки всего JSON | T18 |
| [#470](https://github.com/itdoginfo/podkop/pull/470) | Версионированная проверяемая доставка APK | T29–T30 |

PR не означает готовый корректный код: в исследованном #351 обнаружены буквальные +
перед shell-командами/fi; #411 не решает priority над fully-routed сам по себе.
При заимствовании кода сохранять URL/commit, автора, лицензию, назначение и собственные
проверки. Публичные фикстуры обезличены; реальные конфиги, ключи и сырые packet capture
остаются в предназначенном локальном хранилище.
