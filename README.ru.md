# AVCS — ArchViz Version Control System

[English](README.md) · [Сборка и первый запуск (EN)](docs/getting-started.md) · [Как участвовать (EN)](CONTRIBUTING.md)

Централизованная система контроля версий для студий архитектурной визуализации на Unreal Engine. Состоит из сервера (`avcs-server`), фонового агента (`avcs-agent`), десктоп-клиента (`avcs-desktop`) и плагина Revision Control для UE (`AVCSSourceControl`).

Все требования лежат в [`docs/plan/`](docs/plan/00-overview.md). Правила работы ИИ-разработчика — в [`CLAUDE.md`](CLAUDE.md). Ход выполнения — в [`docs/plan/PROGRESS.md`](docs/plan/PROGRESS.md).

## Требования к окружению

Подробности и обоснование — в [`docs/plan/01-architecture.md`](docs/plan/01-architecture.md) §4.1. Точные версии, с которыми ведётся разработка, записаны в [`docs/plan/DECISIONS.md`](docs/plan/DECISIONS.md).

| Инструмент | Версия | Нужен для |
|---|---|---|
| Go | 1.27.x | сервер, агент, backend Desktop, `avcs-dev` |
| Task (go-task) | v3 | `Taskfile.yml` — единая точка сборки и тестов |
| golangci-lint | v2 | линтер |
| Git | любая актуальная | система контроля версий репозитория |
| Node.js | LTS ≥ 24 | сборка фронтенда Desktop (фаза 4) |
| Wails CLI (`wails3`) | та же версия, что модуль `github.com/wailsapp/wails/v3` | Desktop (фаза 4) |
| Visual Studio 2022 | 17.x, нагрузка «Разработка игр на C++» | плагин UE (фаза 5) |
| Unreal Engine | 5.5, 5.6, 5.7, 5.8 (Launcher-сборки) | плагин UE (фаза 5) |
| Inno Setup | 6.x | установщик клиента (фаза 7) |
| Docker | любая актуальная | образ сервера (опционально) |

Сборка ведётся без CGO (`CGO_ENABLED=0`). Агент, Desktop и плагин работают только в Windows 10/11 x64; сервер — в Windows Server 2019+ или Linux x64.

Установка инструментов на Windows одной командой:

```powershell
winget install --id GoLang.Go -e
winget install --id Git.Git -e
winget install --id Task.Task -e
winget install --id GolangCI.golangci-lint -e
```

## Сборка

Всё выполняется через `Taskfile.yml`. Результаты сборки попадают в `dist/`.

```powershell
task build:server    # dist/avcs-server.exe и dist/avcs-server-linux-amd64
task build:agent     # dist/avcs-agent.exe (без окна консоли)
task build:dev       # dist/avcs-dev.exe
```

Версия продукта подставляется через `-ldflags`; по умолчанию `0.0.0-dev`. Свою версию можно передать так:

```powershell
task build:server VER=1.0.0
.\dist\avcs-server.exe version
```

Дополнительные задачи сборки:

```powershell
task desktop:build
task plugin:build UE=5.7
task installer VER=0.1.0 PLUGINS="5.7"
```

Для проверки подключения используйте числовую версию клиента и соответствующий параметр сервера `min_client_version`. Сборка плагина для UE 5.8 и длительные приёмочные испытания ещё не завершены.

## Тесты и проверки

```powershell
task fmt                # gofmt, goimports (и prettier для фронтенда)
task lint               # golangci-lint (и eslint, tsc для фронтенда)
task test               # юнит-тесты: go test ./...
task test:integration   # интеграционные тесты (только Windows)
```

Перед завершением любой задачи плана должны проходить `task fmt`, `task lint` и `task test`.

## Лицензия

© AVCS

- Плагин Unreal Engine в каталоге [`ueplugin/AVCSSourceControl/`](ueplugin/AVCSSourceControl/) распространяется по [лицензии MIT](ueplugin/AVCSSourceControl/LICENSE.txt).
- Остальной код AVCS, включая сервер, агент и десктоп-клиент, распространяется по [GNU General Public License версии 3](LICENSE.txt) (`GPL-3.0-only`).

Сторонние компоненты сохраняют собственные лицензии. При сборке установщика их перечень записывается в `ThirdPartyNotices.txt`.
