# Журнал решений и отклонений

## Базовые решения
Ключевые решения D1–D12 описаны в `00-overview.md` §4. Здесь фиксируется всё, что уточняется и меняется по ходу работы.

Формат записи:
```
### YYYY-MM-DD — <кратко>
Контекст: …
Решение: …
Затронутые файлы плана: …
```

## Пиннинг версий (заполняется в T0.1, обновляется только отдельной задачей)
Версии определены 2026-12-15 запросом `go list -m <модуль>@latest` и `npm view <пакет> version` (последние стабильные).

| Компонент | Версия |
|---|---|
| Go | 1.27.5 (`go 1.27` в `go.mod` и `go.work`) |
| modernc.org/sqlite | v1.64.0 |
| github.com/zeebo/blake3 | v0.3.0 |
| github.com/restic/chunker | v0.5.0 |
| github.com/klauspost/compress | v1.21.0 |
| github.com/coder/websocket | v1.8.16 |
| golang.org/x/crypto | v0.61.0 |
| golang.org/x/sys | v0.51.0 |
| golang.org/x/sync | v0.25.0 |
| golang.org/x/time | v0.16.0 |
| github.com/BurntSushi/toml | v1.6.0 |
| github.com/google/uuid | v1.6.0 |
| github.com/kardianos/service | v1.3.0 |
| github.com/robfig/cron/v3 | v3.0.1 |
| gopkg.in/natefinch/lumberjack.v2 | v2.2.1 |
| github.com/go-git/go-git/v5 | v5.19.4 |
| github.com/Microsoft/go-winio | v0.6.4 |
| github.com/danieljoos/wincred | v1.2.3 |
| github.com/stretchr/testify | v1.12.1 |
| github.com/wailsapp/wails/v3 и CLI wails3 | v3.1.0 |
| Node.js | 24.18.0 (LTS) |
| React / Vite / Tailwind / TanStack Query / Zustand / i18next | react 19.3.1, vite 8.4.4 (окончательная версия — из шаблона Wails v3 `react-ts` в T4.1), tailwindcss и @tailwindcss/vite 4.3.5, @tanstack/react-query 5.108.7, @tanstack/react-virtual 3.15.0, zustand 5.1.0, i18next 27.2.13, react-i18next 18.0.3 |
| Остальной фронтенд | typescript 7.0.2, lucide-react 1.92.0, date-fns 4.4.0, sonner 2.0.8, vitest 5.1.2, @testing-library/react 16.3.3, @monaco-editor/react 4.7.0 (фаза 6) |
| Inno Setup | 6.7.3 (ставится в T7.1) |
| Task (go-task) | 3.55.0 |
| golangci-lint | 2.16.0 (v2) |
| Git | 2.56.1.2 |
| golang.org/x/tools (только `goimports` через `go run` в `task fmt`) | v0.54.0 |

## Различия API Unreal Engine (заполняется в фазе 5)
| Что | 5.5 | 5.6 | 5.7 | 5.8 | Как решено в коде |
|---|---|---|---|---|---|

## Значения, подобранные тестами
| Параметр | Значение | Тест | Дата |
|---|---|---|---|
| `UsesSoftRevertOnDelete` | | M12 | |

## Отклонения от плана

### 2026-12-15 — Go-зависимости попадают в `go.mod` при первом использовании
Контекст: `01` §4 требует записать точные версии в `go.mod`. В T0.1 ни один пакет из списка ещё не импортируется, а `go mod tidy` удаляет неиспользуемые `require`, так что версии в `go.mod` терялись бы.
Решение: источником пинов до первого импорта служит таблица выше. Задача, которая впервые подключает зависимость, делает `go get <модуль>@<версия из таблицы>`, после чего версия фиксируется в `go.mod` и `go.sum`. Версии из таблицы менять нельзя без отдельной задачи.
Затронутые файлы плана: нет (контракты не изменены).

### 2026-12-15 — Лимит распаковки в `compress.Decode`
Контекст: `02` §4 требует распаковывать «с лимитом `rawSize` (декодер с `WithDecoderMaxMemory`)». `WithDecoderMaxMemory` задаётся один раз при создании декодера, а `rawSize` разный для каждого вызова; кроме того, `rawSize` приходит из заголовка `X-AVCS-Raw-Size` и БД, поэтому его нельзя использовать для выделения памяти без проверки.
Решение: лимит равен `rawSize` в каждом вызове через `zstd.WithDecodeAllCapLimit(true)` и буфер `make([]byte, 0, rawSize)`; превышение даёт `ErrRawSize`. Сам `rawSize` должен лежать в `[0, MaxRawSize]`, `MaxRawSize = 64 MiB` (чанк ≤ 8 MiB, дерево заведомо меньше); `WithDecoderMaxMemory(MaxRawSize)` стоит как второй барьер. Значение 64 MiB можно увеличить, если дерево репозитория когда-нибудь не поместится.
Затронутые файлы плана: нет (контракт сохранён: превышение `rawSize` → ошибка).

### 2026-12-15 — Установка инструментов
Контекст: на машине разработки не было Go, Git, Task и golangci-lint.
Решение: установлены через `winget` (версии в таблице выше). Inno Setup пока не нужен и будет установлен в T7.1.
Затронутые файлы плана: нет.

### 2026-12-15 — Код возврата заглушек Taskfile
Контекст: `09` T0.1 требует, чтобы нереализованные задачи завершались с кодом 1.
Решение: команда-заглушка выполняет `exit 1`, но Task оборачивает отказ своим кодом (201). Важно только то, что код ненулевой, поэтому заглушки остаются как есть.
Затронутые файлы плана: нет.
