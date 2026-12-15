# 01. Архитектура, стек, структура репозитория

## 1. Компоненты и связи

```mermaid
flowchart LR
  subgraph PC["ПК сотрудника (Windows)"]
    UE["Unreal Editor\n+ плагин AVCSSourceControl (C++)"]
    DESK["avcs-desktop\n(Wails v3: Go + React)"]
    AGENT["avcs-agent\n(Go, фоновый процесс пользователя)"]
    WS[("Рабочая копия\nD:/Projects/Villa\n+ .avcs/state.db")]
    UE -- "Named Pipe\nJSON-кадры" --> AGENT
    DESK -- "Named Pipe\nJSON-кадры" --> AGENT
    AGENT -- "чтение/запись файлов" --> WS
  end
  subgraph SRV["Сервер студии"]
    SERVER["avcs-server (Go)"]
    DB[("avcs.db\nSQLite WAL")]
    OBJ[("objects/\nчанки")]
    SERVER --> DB
    SERVER --> OBJ
  end
  AGENT -- "HTTPS REST + бинарные кадры\nWebSocket (события)" --> SERVER
```

| Компонент | Ответственность | Чего НЕ делает |
|---|---|---|
| `avcs-server` | Аутентификация, права, хранение чанков и blob, деревья, коммиты, ветки, блокировки, события, админ-функции, бэкап, GC | Ничего не знает о файлах на дисках клиентов |
| `avcs-agent` | Владеет состоянием всех рабочих копий пользователя: сканирует диск, считает статусы, синхронизирует, отправляет коммиты, берёт блокировки, хранит токены, держит WebSocket к серверу | Не имеет UI |
| `avcs-desktop` | UI поверх агента, мастер подключения, администрирование (вызывает admin-API сервера через агента), установка плагина UE | Не трогает файлы рабочей копии напрямую и не хранит её состояние |
| `AVCSSourceControl` | Реализует `ISourceControlProvider` для UE. Переводит операции редактора в вызовы агента | Не ходит на сервер напрямую |
| `avcs-dev` | Внутренняя утилита: вызывает методы агента из консоли, генерирует тестовые проекты, запускает бенчмарки | Пользователям не поставляется |

Desktop вызывает admin-API сервера **через агента** (метод `server.call` в `04-agent.md`), потому что токен и TLS-доверие хранятся только в агенте.

## 2. Модель версионирования (кратко; детали в 02 и 04)

1. На сервере у каждого репозитория есть последовательность коммитов `0, 1, 2, …`. Коммит `0` создаётся вместе с репозиторием, у него пустое дерево. Ветка `main` указывает на `0`.
2. Коммит хранит корневое дерево (снимок всего проекта), родителей, автора и сообщение, а также индекс изменённых путей (`commit_changes`) для быстрой истории файла.
3. У каждого файла рабочей копии есть своя have-версия (blob и номер коммита). Один «базовый коммит» на всю рабочую копию не хранится.
4. При коммите клиент для каждого изменённого пути передаёт `base_blob` (свою have-версию). Сервер проверяет, что текущая голова ветки содержит по этому пути ровно `base_blob`. Если нет, коммит отклоняется с ошибкой `OUT_OF_DATE` и списком путей. Если да, сервер накладывает изменения **на текущую голову ветки**, а не на старое состояние клиента. Поэтому чужие несвязанные коммиты не мешают отправке.
5. Блокировка — это запись на сервере «путь → владелец». Чтобы её взять, have-версия файла должна совпадать с головой ветки (`NOT_AT_HEAD`).

## 3. Ключевые потоки

### 3.1. Клонирование (создание рабочей копии)
1. Desktop → агент: `workspace.create {server, repo, branch, root_path}`.
2. Агент → сервер: `POST /repos/{r}/workspaces` (регистрирует рабочую копию), затем `GET /repos/{r}/snapshot?commit=<head>` (NDJSON-список всех файлов).
3. Агент → сервер: `POST /blobs/manifests` (пакетами), затем `POST /chunks/batch-download` для мелких чанков и `GET /chunks/{h}` для крупных. В 8 параллельных потоков.
4. Каждый файл собирается во временном файле `.avcs/tmp/…`, его BLAKE3 сверяется с хешем blob, затем файл переименовывается на место. Блокируемые файлы получают атрибут «только чтение».
5. Have-версии записываются в `state.db`.

### 3.2. Коммит
1. Плагин или Desktop → агент: `commit.create {paths, message}`.
2. Агент проверяет статусы: нет конфликтов, изменённые и удалённые файлы актуальны, никто чужой их не заблокировал.
3. Агент → сервер: `POST /blobs/missing`. Для отсутствующих blob агент режет файл на чанки, затем `POST /chunks/missing`, выгружает недостающие (`PUT /chunks/{h}` или `POST /chunks/batch-upload`) и регистрирует манифесты (`POST /blobs`).
4. Агент → сервер: `POST /repos/{r}/commits` с `request_id`. Сервер в одной транзакции проверяет базы и блокировки, строит новое дерево, создаёт коммит, двигает голову, снимает блокировки и пишет событие.
5. Агент обновляет have-версии. Блокируемые файлы, чьи блокировки сняты, снова становятся read-only.

### 3.3. Блокировка
`locks.acquire {paths}` → агент проверяет актуальность → `POST /repos/{r}/locks` (всё или ничего) → снимает read-only → событие `locks.acquired` уходит всем клиентам.

### 3.4. Получение изменений (Sync)
Агент держит в памяти снимок головы ветки (таблица `head`). Его обновляет событие `commit.created` с последующим `GET /diff?from=<известная>&to=<новая>`. Sync сравнивает `head` и `have` и скачивает, удаляет или помечает конфликты (алгоритм в `04-agent.md` §7).

### 3.5. События в реальном времени
Агент держит одно WebSocket-соединение на каждый сервер: `GET /api/v1/events?since=<last_id>`. После разрыва переподключается с `since` и получает пропущенные события. Агент пересылает их подписчикам pipe (Desktop и плагину UE) в виде `workspace_changed` и `server_event`.

## 4. Стек и зависимости

Правило пинования: при старте проекта (задача T0.1) берётся **последняя стабильная** версия каждой зависимости. Её точное значение записывается в `go.mod`, `package.json` (без `^` и `~`) и `DECISIONS.md`. Обновлять зависимости можно только отдельной задачей.

### 4.1. Инструменты разработчика
| Инструмент | Версия | Назначение |
|---|---|---|
| Go | 1.27.x | Сервер, агент, backend Desktop, `avcs-dev` |
| Task (go-task) | v3 | `Taskfile.yml` — единая точка сборки и тестов |
| golangci-lint | v2 | Линтер |
| Node.js | LTS ≥ 24 | Сборка фронтенда |
| Wails CLI | `wails3` той же версии, что модуль `github.com/wailsapp/wails/v3` (3.0.x) | Desktop |
| Visual Studio 2022 | 17.x, нагрузка «Разработка игр на C++» | Плагин UE |
| Unreal Engine | 5.5, 5.6, 5.7, 5.8 (Launcher-сборки) | Плагин |
| Inno Setup | 6.x | Установщик клиента |
| Docker | любая актуальная | Образ сервера (опционально) |

### 4.2. Go-зависимости (разрешённый список)
| Пакет | Где | Зачем |
|---|---|---|
| `modernc.org/sqlite` | сервер, агент | SQLite без CGO |
| `github.com/zeebo/blake3` | `pkg/core` | Хеширование (SIMD) |
| `github.com/restic/chunker` | `pkg/core` | CDC-чанкинг |
| `github.com/klauspost/compress/zstd` | `pkg/core` | Сжатие чанков и деревьев |
| `github.com/coder/websocket` | сервер, агент | WebSocket |
| `golang.org/x/crypto/argon2` | сервер | Хеши паролей |
| `golang.org/x/sys/windows`, `golang.org/x/sys/windows/registry` | агент, desktop | Атрибуты файлов, ReadDirectoryChangesW, мьютекс, реестр, SID |
| `golang.org/x/sync` (errgroup, semaphore) | везде | Параллелизм |
| `golang.org/x/time/rate` | агент, сервер | Лимиты скорости и попыток входа |
| `github.com/BurntSushi/toml` | сервер, агент | Конфиги |
| `github.com/google/uuid` | везде | UUID v4/v7 |
| `github.com/kardianos/service` | сервер | Служба Windows и systemd |
| `github.com/robfig/cron/v3` | сервер | Расписания GC и бэкапа |
| `gopkg.in/natefinch/lumberjack.v2` | сервер, агент | Ротация логов |
| `github.com/go-git/go-git/v5/plumbing/format/gitignore` | `pkg/core/ignore` | Синтаксис игнорирования, совместимый с gitignore |
| `github.com/Microsoft/go-winio` | агент, desktop, `pkg/agentclient` | Named Pipes |
| `github.com/danieljoos/wincred` | агент | Хранение токенов в Windows Credential Manager |
| `github.com/stretchr/testify` | только тесты | `require` и `assert` |
| `github.com/wailsapp/wails/v3` | desktop | Каркас приложения |

### 4.3. Фронтенд (Desktop)
React 19, TypeScript (strict), Vite (версия из шаблона Wails v3 `react-ts`), Tailwind CSS 4 (`@tailwindcss/vite`), shadcn/ui (компоненты копируются в проект и работают на Radix), `@tanstack/react-query` 5, `@tanstack/react-virtual` 3, `zustand` 5, `i18next` + `react-i18next`, `lucide-react`, `date-fns` (локаль `ru`), `sonner` (тосты), `vitest` + `@testing-library/react`. В фазе 6 добавляется `@monaco-editor/react` для diff текста.

### 4.4. Плагин UE
Только модули движка: `Core`, `CoreUObject`, `Engine`, `Slate`, `SlateCore`, `InputCore`, `SourceControl`, `Json`, `Projects`, `ToolMenus`, `UnrealEd`, `AssetRegistry`. Named Pipe реализуется через Win32 API (`CreateFileW`, `ReadFile`, `WriteFile`, `WaitNamedPipeW`). Сторонних библиотек нет.

## 5. Структура монорепозитория

```
VersionSourceControl/
├── CLAUDE.md
├── README.md
├── Taskfile.yml
├── .golangci.yml
├── .gitignore
├── go.work                      # use ( . ./desktop )
├── go.mod                       # module avcs
├── cmd/
│   ├── avcs-server/main.go
│   ├── avcs-agent/main.go       # //go:build windows
│   └── avcs-dev/main.go
├── pkg/                         # общие пакеты (их импортирует и desktop-модуль)
│   ├── brand/                   # имена, порты, пути (см. 00 §7)
│   ├── core/
│   │   ├── hash/                # BLAKE3: тип Hash, hex, потоковый хешер
│   │   ├── chunker/             # CDC-нарезка и вычисление хеша blob
│   │   ├── compress/            # zstd + эвристика
│   │   ├── paths/               # нормализация, валидация, PathKey
│   │   ├── ignore/              # .avcsignore + шаблон UE
│   │   ├── lockpolicy/          # шаблоны блокируемых и текстовых файлов
│   │   └── frames/              # бинарный формат пакетной передачи чанков
│   ├── api/                     # DTO REST API и коды ошибок (сервер и агент)
│   ├── rpcproto/                # протокол pipe: кадры, сообщения, методы, DTO
│   └── agentclient/             # Go-клиент агента (для desktop и avcs-dev)
├── internal/
│   ├── server/
│   │   ├── config/  db/  migrations/ (*.sql, embed)
│   │   ├── auth/  users/  repos/  storage/  trees/  commits/
│   │   ├── branches/  locks/  events/  workspaces/  admin/
│   │   ├── httpapi/             # роутер, middleware, хендлеры
│   │   ├── backup/  gc/  fsck/  tlsutil/  service/
│   │   └── server.go            # сборка зависимостей
│   ├── agent/
│   │   ├── config/  store/ (agent.db)  creds/  serverclient/
│   │   ├── workspace/           # state.db, модель, scan, watch, status
│   │   ├── ops/                 # sync, commit, locks, revert, conflicts, branches, history
│   │   ├── rpc/                 # pipe-сервер, диспетчер методов, подписки
│   │   └── winfs/               # readonly, атомарная запись, занятость файлов
│   ├── clock/                   # Clock: Real и Fake
│   └── testutil/                # поднятие сервера и агента в тестах, генератор проектов
├── desktop/                     # module avcs/desktop (Wails v3)
│   ├── go.mod  main.go  Taskfile.yml  build/
│   ├── services/                # Go-сервисы, привязанные к фронтенду
│   └── frontend/                # React + TS
├── ueplugin/
│   └── AVCSSourceControl/       # исходники плагина (см. 06)
├── installer/
│   ├── client/avcs-client.iss
│   └── server/                  # zip-раскладка и пример конфига
├── deploy/
│   ├── docker/Dockerfile
│   └── docker-compose.yml
├── scripts/                     # build-plugin.ps1, e2e.ps1, bench.ps1
└── docs/
    ├── plan/                    # этот план
    └── user/                    # руководства (фаза 7)
```

## 6. Соглашения

### 6.1. Go
- Каждая функция с вводом-выводом принимает `ctx context.Context` первым параметром.
- Ошибки оборачиваются: `fmt.Errorf("load tree %s: %w", h, err)`. Доменные ошибки — тип `*apierr.Error{Code, Message, Details}` из `pkg/api`. HTTP-слой отображает `Code` в статус по таблице из `03-server-api.md` §2.
- Логирование через `log/slog` в формате JSON. В каждой записи есть `component`, а в серверных — ещё `request_id`. Пароли, токены и содержимое файлов в логи не пишутся.
- Время хранится и передаётся в UTC, формат RFC 3339 с наносекундами (`time.RFC3339Nano`). В SQLite — `TEXT`.
- Хеши в JSON записываются строкой из 64 символов hex в нижнем регистре, в SQLite — `BLOB(32)`.
- Без CGO (`CGO_ENABLED=0`). Код только для Windows лежит в файлах `*_windows.go` или под `//go:build windows`.
- Тесты табличные. Интеграционные тесты помечены `//go:build integration` и запускаются через `task test:integration`.
- Глобальное изменяемое состояние запрещено. Зависимости собираются в `main` и передаются явно.
- Текущее время на сервере и в агенте берётся только через интерфейс `internal/clock.Clock` (`Now() time.Time`). В проде это `clock.Real{}`, в тестах — `clock.Fake`.
- Точки внедрения сбоев для тестов: пакет `internal/agent/testhooks` (переменные-функции, по умолчанию `nil`, вызываются только если не `nil`).

### 6.2. TypeScript и React
- `strict: true`, `any` запрещён. Все строки UI берутся через `t('key')`. Ключи лежат в `frontend/src/i18n/ru.json` и `en.json`.
- Данные от агента загружаются только через TanStack Query (хуки в `frontend/src/api/`). Локальное состояние UI хранится в Zustand.
- Списки длиннее 200 элементов виртуализируются.

### 6.3. C++ (UE)
- Стиль Epic Coding Standard: префиксы `F`, `I`, `S`, `T`, `E`.
- Сетевые и блокирующие вызовы выполняются только в рабочих потоках (worker). Доступ к кешу состояний — только с игрового потока.
- Все строки пользователю оборачиваются в `LOCTEXT` (namespace `AVCSSourceControl`).

### 6.4. Идентификаторы
| Что | Формат |
|---|---|
| Пользователь, репозиторий, ветка (в БД) | `INTEGER` |
| Коммит | целое число, своё для каждого репозитория (`#124`) |
| Рабочая копия | UUID v4 (строка) |
| `request_id` коммита, `op_id` операции агента | UUID v4 |
| Событие | `INTEGER AUTOINCREMENT` |

## 7. Сборка (Taskfile)

| Задача | Что делает |
|---|---|
| `task fmt` | `gofmt -w`, `goimports`, `prettier` для фронтенда |
| `task lint` | `golangci-lint run ./...`, `eslint` и `tsc --noEmit` для фронтенда |
| `task test` | `go test ./...` (юнит-тесты) |
| `task test:integration` | `go test -tags integration ./...` (только Windows) |
| `task build:server` | `go build -trimpath -ldflags "-s -w -X avcs/pkg/brand.Version=$VER" -o dist/avcs-server.exe ./cmd/avcs-server`, плюс сборка под `GOOS=linux` |
| `task build:agent` | то же для `./cmd/avcs-agent` с `-H windowsgui`, чтобы не появлялось окно консоли |
| `task build:dev` | `./cmd/avcs-dev` |
| `task desktop:dev` / `task desktop:build` / `task desktop:test` | делегирует в `desktop/Taskfile.yml` (`wails3 dev` и `wails3 build`, `vitest run`) |
| `task plugin:build UE=5.8` | `scripts/build-plugin.ps1` → `RunUAT BuildPlugin` |
| `task installer` | собирает всё и запускает `ISCC installer/client/avcs-client.iss` |

Версия продукта — SemVer `MAJOR.MINOR.PATCH`. Она хранится в `pkg/brand/version.go` и подставляется через `-ldflags`.
