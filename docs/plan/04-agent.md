# 04. Агент `avcs-agent`: состояние, алгоритмы, протокол pipe

Агент — единственный владелец состояния рабочих копий на ПК. Desktop и плагин UE ничего не вычисляют сами, они только вызывают методы агента (§12).

## 1. Процесс

- Один экземпляр на пользователя Windows. Мьютекс `Local\AVCS-Agent-<SID>` (`windows.CreateMutex`). Если он уже занят, процесс сразу завершается с кодом 0.
- Сборка с `-ldflags -H=windowsgui`: окна нет, консоли нет.
- Флаги командной строки: без флагов — запуск агента; `--version` — напечатать версию; `--shutdown` — подключиться к pipe, вызвать `agent.shutdown` и ждать завершения процесса до 15 секунд (нужен установщику).
- Переменные окружения для тестов: `AVCS_AGENT_HOME` (вместо `%LOCALAPPDATA%\AVCS`), `AVCS_PIPE_NAME` (вместо имени по SID), `AVCS_CREDS=memory` (токены в памяти, без Credential Manager), `AVCS_NO_AUTOSTART=1`. В проде они не заданы.
- Автозапуск: значение `AVCSAgent` в `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` = `"<InstallDir>\avcs-agent.exe"`. Ставит и убирает агент по настройке `autostart`. Флажок установщика передаётся значением `HKCU\Software\AVCS\Autostart` (DWORD 0/1): агент при старте переносит его в настройку и удаляет значение (07 §6).
- `InstallDir` записывается установщиком в `HKCU\Software\AVCS\InstallDir`. Плагин UE и Desktop находят агент по этому ключу.
- Запуск:
  1. Создать `%LOCALAPPDATA%\AVCS\{logs,revisions}`.
  2. Открыть `agent.db` (§2.1) и применить миграции.
  3. Удалить файлы в `revisions\` старше 7 дней.
  4. Поднять pipe-сервер (§11), записать `agent-endpoint.json`.
  5. Для каждого сервера с сохранённым токеном поднять клиента и WebSocket (§9).
  6. Открыть каждую рабочую копию (§3.4) параллельно.
- Остановка (метод `agent.shutdown` или `SIGTERM` в тестах): отменить операции, дождаться их завершения не дольше 10 секунд, сбросить состояние в БД, закрыть БД, удалить `agent-endpoint.json`. Всё спроектировано так, чтобы пережить и аварийное завершение (§6.6).

## 2. Хранение на диске клиента

```
%LOCALAPPDATA%\AVCS\
├── agent.db
├── agent-endpoint.json     {"pipe":"\\\\.\\pipe\\avcs-agent-<SID>","pid":1234,"version":"1.0.0","protocol":1,"started_at":"…"}
├── logs\agent.log          lumberjack: 20 МБ × 5 файлов
└── revisions\<blob>\<имя файла>   экспорт ревизий для diff и открытия
<корень рабочей копии>\
└── .avcs\                  (атрибут Hidden)
    ├── workspace.json      {"workspace_id","server_url","repo"} — для обнаружения и восстановления
    ├── state.db
    └── tmp\                временные файлы загрузки (тот же том, что и рабочая копия)
```
Токены хранятся в Windows Credential Manager (`wincred`): target `AVCS/<server_url>`, `UserName` = логин, `CredentialBlob` = токен, `Persist = LocalMachine`.

### 2.1. `agent.db`
```sql
CREATE TABLE servers (
  url           TEXT PRIMARY KEY,            -- нормализованный https://host:port
  server_id     TEXT NOT NULL DEFAULT '',
  name          TEXT NOT NULL DEFAULT '',
  login         TEXT NOT NULL DEFAULT '',
  user_json     TEXT NOT NULL DEFAULT '{}',  -- api.User
  cert_pin      TEXT NOT NULL DEFAULT '',    -- SHA-256 hex листового сертификата (TOFU) или ''
  last_event_id INTEGER NOT NULL DEFAULT 0,
  added_at      TEXT NOT NULL
);
CREATE TABLE workspaces (
  id         TEXT PRIMARY KEY,
  root_path  TEXT NOT NULL UNIQUE COLLATE NOCASE,
  server_url TEXT NOT NULL REFERENCES servers(url),
  repo       TEXT NOT NULL,
  name       TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
```
Настройки и значения по умолчанию: `autostart=true`, `transfer_parallelism=8` (1–32), `bandwidth_limit_mbps=0` (0 — без ограничения), `full_rescan_minutes=10` (1–120), `notifications=true`.

### 2.2. `state.db` (у каждой рабочей копии своя)
```sql
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID;
-- ключи: schema_version, workspace_id, server_url, repo, branch,
--        head_commit (номер коммита, до которого актуальна таблица head; '' — неизвестно)
CREATE TABLE files (
  path_key    TEXT PRIMARY KEY,
  path        TEXT NOT NULL,
  have_blob   BLOB,               -- NULL: файл не отслеживается (новый локальный)
  have_size   INTEGER,
  have_commit INTEGER,
  disk_size   INTEGER,            -- NULL: файла на диске нет
  disk_mtime  INTEGER,            -- ModTime().UnixNano()
  disk_blob   BLOB,               -- хеш содержимого при этих size и mtime; NULL — не вычислен
  excluded    INTEGER NOT NULL DEFAULT 0,
  conflict    TEXT                -- JSON ConflictInfo (§5.3) или NULL
) WITHOUT ROWID;
CREATE TABLE head (
  path_key  TEXT PRIMARY KEY,
  path      TEXT NOT NULL,
  blob      BLOB NOT NULL,
  size      INTEGER NOT NULL,
  commit_id INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE journal (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  op         TEXT NOT NULL CHECK (op IN ('commit')),
  data       TEXT NOT NULL,       -- JSON: тело запроса коммита
  created_at TEXT NOT NULL
);
```
Строка `files` удаляется, когда `have_blob IS NULL AND disk_size IS NULL AND conflict IS NULL`.
DSN тот же, что у сервера (WAL, `synchronous=NORMAL`), но с одним соединением.

## 3. Модель в памяти

### 3.1. Структуры
```go
type FileRec struct {   // зеркало строки files
    Path string; HaveBlob *hash.Hash; HaveSize, HaveCommit int64
    DiskSize *int64; DiskMtime int64; DiskBlob *hash.Hash; DiskRacy bool
    Excluded bool; Conflict *ConflictInfo
}
type HeadRec struct { Path string; Blob hash.Hash; Size, Commit int64 }

type Workspace struct {
    mu      sync.RWMutex          // защищает files, head, locks, settings
    opMu    sync.Mutex            // одна «тяжёлая» операция за раз: sync, commit, revert, resolve, switch, clone
    files   map[string]*FileRec   // ключ — PathKey
    head    map[string]*HeadRec
    locks   map[string]api.Lock   // блокировки всего репозитория, ключ — PathKey
    repo    api.Repo              // настройки, включая шаблоны
    lockM, textM, ignoreM matcher
    db      *sql.DB
}
```
- Все чтения статуса работают по памяти под `mu.RLock`.
- Изменения пишутся сначала в память, затем батчем в `state.db`: отложенный сброс раз в 500 мс или немедленно в конце операции, одной транзакцией.
- Если «тяжёлая» операция уже идёт, повторный вызов возвращает `WORKSPACE_BUSY` с `details: {op_id, kind}`. Блокировки, статус и история работают параллельно с ней.

### 3.2. Открытие рабочей копии
1. Загрузить `files`, `head`, `meta` в память.
2. Если в `journal` есть запись `commit`, выполнить восстановление коммита (§6.6).
3. Прочитать `.avcsignore`, построить матчеры.
4. Запустить полное сканирование (§4.1), затем watcher (§4.2).
5. Если сервер онлайн, обновить информацию о сервере (§9.3).

## 4. Обнаружение изменений на диске

### 4.1. Полное сканирование
1. `filepath.WalkDir(root)`. Каталог `.avcs` пропускается всегда.
2. Каталог, попадающий под ignore, пропускается (`SkipDir`), **если** под ним нет отслеживаемых файлов. Это проверяется по отсортированному срезу `have`-путей через бинарный поиск префикса.
3. Для каждого обычного файла:
   - путь валидируется (02 §2.1). Невалидный путь, символическая ссылка или reparse point не отслеживаются и попадают в `problems` (`invalid_path`, `symlink`);
   - если `size` и `mtime` совпадают с `FileRec` и `DiskBlob != nil && !DiskRacy`, хеш не пересчитывается. Исключение — `workspace.refresh` с `rehash: true`: тогда хеш пересчитывается у каждого файла области. Так проверяют рабочую копию после сбоя питания или порчи диска, которые не меняют размер и `mtime`;
   - иначе файл ставится в очередь хеширования (пул из `min(4, NumCPU)` воркеров, буфер 1 MiB, потоковый BLAKE3).
4. **Правило racy-файла**: если `now − mtime < 2 s`, то после хеширования ставится `DiskRacy = true`, и на следующем проходе файл будет пересчитан.
5. Файлы, которые были в `files` с `DiskSize != nil`, но не встретились при обходе, получают `DiskSize = nil` и `DiskBlob = nil`.
6. **Самовосстановление**: если `HaveBlob != DiskBlob`, а `DiskBlob == head.Blob` (по этому пути), то `Have := head`. Файл фактически уже синхронизирован, например при сбое между записью файла и обновлением БД.
7. В конце: сохранить, разослать событие `workspace_changed {paths: null, reason: "scan"}`.

Сканирование запускается при открытии, каждые `full_rescan_minutes`, по `workspace.refresh` и при переполнении watcher.

### 4.2. Watcher (ReadDirectoryChangesW)
- `windows.CreateFile(root, FILE_LIST_DIRECTORY, FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE, nil, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, 0)`.
- В отдельной горутине цикл `windows.ReadDirectoryChanges(h, buf[64 KiB], true, FILE_NOTIFY_CHANGE_FILE_NAME|FILE_NOTIFY_CHANGE_DIR_NAME|FILE_NOTIFY_CHANGE_SIZE|FILE_NOTIFY_CHANGE_LAST_WRITE|FILE_NOTIFY_CHANGE_CREATION, …)`. Остановка через `windows.CancelIoEx(h, nil)`.
- Разбор `FILE_NOTIFY_INFORMATION` даёт относительные пути. Всё под `.avcs\` отбрасывается, остальное добавляется в множество «грязных» путей.
- `retlen == 0` или ошибка `ERROR_NOTIFY_ENUM_DIR` означает переполнение и запускает полное сканирование.
- Debounce: обработка через 1 секунду после последнего события, но не позже чем через 5 секунд после первого.
- Обработка грязного пути: `os.Lstat`.
  - Файл: пересчитать хеш, если изменились размер или mtime.
  - Каталог: просканировать поддерево (§4.1 для префикса).
  - Нет такого пути: отметить файл, а если это был каталог — все файлы с этим префиксом, как отсутствующие на диске.
- Если watcher не стартовал (сетевой диск, `GetDriveTypeW == DRIVE_REMOTE`), писать предупреждение в лог и сканировать каждые 60 секунд.
- Собственные записи агента (sync, revert) сразу обновляют `DiskSize`, `DiskMtime` и `DiskBlob`, поэтому последующее событие watcher не вызовет повторного хеширования.

## 5. Статус файла

### 5.1. Локальное состояние (`local`) — проверка сверху вниз
| Условие | `local` |
|---|---|
| `Conflict != nil` | `conflicted` |
| `HaveBlob == nil`, на диске есть, ignored | `ignored` (по умолчанию не возвращается) |
| `HaveBlob == nil`, на диске есть, `Excluded` | `excluded` |
| `HaveBlob == nil`, на диске есть | `added` |
| `HaveBlob == nil`, на диске нет | `absent` (только у файлов, которые есть в `head`) |
| `HaveBlob != nil`, на диске нет | `deleted` |
| `DiskBlob == HaveBlob` | `unchanged` |
| иначе | `modified` |

### 5.2. Состояние относительно сервера (`remote`)
| Условие | `remote` |
|---|---|
| голова ещё ни разу не получена (`meta.head_commit == ''`) | `unknown` |
| нет ни `head`, ни `have` | `none` (файл только локальный) |
| `head` есть, `have` нет | `new_on_server` |
| `head` нет, `have` есть | `deleted_on_server` |
| `head.Blob == HaveBlob` | `current` |
| иначе | `outdated` |

Пара `local = added` и `remote = new_on_server` при `DiskBlob == head.Blob` сразу превращается в `Have := head` (одинаковый файл добавлен и локально, и на сервере).

### 5.3. DTO `FileStatus` (возвращается методами pipe)
```jsonc
{
  "path": "Content/Maps/Villa.umap",
  "abs_path": "D:\\Projects\\Villa\\Content\\Maps\\Villa.umap",
  "local": "modified",                 // unchanged|modified|added|deleted|absent|excluded|ignored|conflicted
  "remote": "current",                 // current|outdated|deleted_on_server|new_on_server|none|unknown
  "tracked": true,                     // HaveBlob != nil
  "lockable": true,
  "text": false,
  "lock": {                            // или null
    "owner_login": "ivan", "owner_name": "Иван Петров", "is_mine": false,
    "workspace_id": "…", "host_name": "PC-07", "since": "…" },
  "have_commit": 120, "head_commit": 124,
  "size": 734003200,                   // размер на диске; если файла нет — размер head или have
  "readonly": true,
  "conflict": null                     // ConflictInfo: {"kind":"both_modified|modified_vs_deleted|deleted_vs_modified|both_added","server_blob":"…","server_commit":124,"base_blob":"…"}
}
```
`lock.is_mine` = владелец — текущий пользователь сервера (вне зависимости от рабочей копии). Если `is_mine`, но `workspace_id` другой, UI показывает «заблокирован вами на другом ПК».

### 5.4. Особый случай OFPA
Путь вида `Content/__ExternalActors__/<путь уровня>/<X>/<YY>/<hash>.uasset` (и `__ExternalObjects__`) получает в DTO дополнительное поле `"ofpa": {"level": "/Game/<путь уровня>"}`. `<путь уровня>` — сегменты между `__ExternalActors__` и первыми двумя служебными сегментами длиной 1–2 символа. Desktop группирует такие файлы по уровню.

## 6. Операции

Каждая длинная операция принимает `op_id` (UUID от клиента), отправляет прогресс (§11.4) и поддерживает отмену (`ops.cancel`). Отмена проверяется между файлами и между запросами: уже записанные файлы остаются, состояние остаётся консистентным.

### 6.1. Клонирование и импорт (`workspace.create`)
Параметры: `{server_url, repo, branch, root_path, name, mode: "clone"|"adopt", op_id}`.
1. Проверки:
   - `clone`: `root_path` не существует или пуст;
   - `adopt`: каталог существует;
   - путь не лежит внутри другой рабочей копии и не содержит её (`ROOT_OVERLAPS_WORKSPACE`);
   - сетевой диск разрешён, но добавляет предупреждение `warnings: ["network_drive"]`.
2. Создать `.avcs` (Hidden), `state.db`, `workspace.json`. Сгенерировать `workspace_id`, записать строку в `agent.db`. Зарегистрировать на сервере (`POST /workspaces`).
3. Получить `Repo` (настройки), голову ветки и `snapshot` в таблицу `head`, `meta.head_commit`.
4. `clone`: выполнить sync (§6.2) при пустом `have`.
5. `adopt`:
   - если головное дерево пустое и `.avcsignore` отсутствует, записать шаблон 02 §12;
   - полное сканирование;
   - для каждого файла на диске с записью в `head`: `Have := head`. Если `DiskBlob == head.Blob`, файл `unchanged`, иначе он становится `modified` поверх серверной версии;
   - файлы `head`, которых нет на диске, остаются `absent` и `new_on_server`, их скачает следующий sync;
   - остальные файлы диска становятся `added`.
6. `workspace.adopt_preview` с теми же параметрами без побочных эффектов возвращает `{matching, differing, local_only, server_only, upload_bytes_estimate}`. Desktop показывает это до подтверждения.

### 6.2. Получение изменений (`sync.run`)
Параметры: `{workspace_id, paths?, to_commit?, op_id}`. Пути — файлы или каталоги, абсолютные или относительные. Пусто — вся рабочая копия.
1. Обновить `head` до последней головы ветки (§9.3). Если задан `to_commit`, целевое состояние = `snapshot(to_commit)`, иначе `head`.
2. Для каждого пути из области (объединение целевых путей, `have` и диска) определить действие:

| `local` ↓ / цель → | цель = have | цель ≠ have (обе есть) | цели нет, have есть | цель есть, have нет |
|---|---|---|---|---|
| `unchanged` | — | **скачать** | **удалить файл** | — |
| `modified` | — | если `DiskBlob == цель`: `Have := цель`, иначе **конфликт** `both_modified` | **конфликт** `modified_vs_deleted` | — |
| `deleted` | — | **конфликт** `deleted_vs_modified` | `Have := ∅` (удалено с обеих сторон) | — |
| `added` / `excluded` | — | — | — | если `DiskBlob == цель`: `Have := цель`, иначе **конфликт** `both_added` |
| `absent` | — | — | — | **скачать** |
| `conflicted` | пропустить | пропустить | пропустить | пропустить |

   Конфликт записывает в `files.conflict` значение `{kind, server_blob, server_commit, base_blob: HaveBlob}`. Сам файл не меняется.
3. **Скачивание** (параллелизм `transfer_parallelism`):
   1. `POST /blobs/manifests` пакетами по 500.
   2. Мелкие чанки (stored ≤ 1 MiB) группируются в `batch-download` до 32 MiB, крупные скачиваются по одному через `GET /chunks/{h}`.
   3. Каждый чанк проверяется: `BLAKE3(decode) == h`.
   4. Сборка файла: `.avcs/tmp/<uuid>` пишется **строго по порядку чанков** через буфер переупорядочивания (до 8 чанков на файл), параллельно считается потоковый BLAKE3. Итог должен совпасть с blob, иначе `HASH_MISMATCH` и повтор файла один раз. Перед закрытием данные временного файла сбрасываются на диск (`File.Sync`, то есть `FlushFileBuffers`). Без этого после сбоя питания переименование (метаданные NTFS журналируются) может сохраниться, а содержимое — нет, и сканирование по размеру и `mtime` подмены не заметит.
   5. Установка: если у целевого файла стоит read-only, снять его. Затем `windows.MoveFileEx(tmp, dst, MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH)`. Родительские каталоги создаются заранее.
   6. Ошибки `ERROR_SHARING_VIOLATION`, `ERROR_ACCESS_DENIED`, `ERROR_LOCK_VIOLATION` повторяются 3 раза с паузой 200 мс. Если не помогло, временный файл удаляется, в отчёт пишется `FILE_IN_USE` с путём, операция продолжается с другими файлами.
   7. После установки: `Have := цель`, обновить `Disk*` по `Stat`, применить правило read-only (§7).
4. **Удаление**: снять read-only и удалить (`FILE_IN_USE` обрабатывается так же). Затем удалить ставшие пустыми каталоги вверх до корня. `.avcs` и корень не удаляются.
5. Результат: `{downloaded, deleted, bytes, conflicts: [path], failed: [{path, code, message}], head_commit, up_to_date: bool}`. `up_to_date` = в области нет `outdated` и `new_on_server`.

### 6.3. Коммит (`commit.create`)
Параметры: `{workspace_id, paths, message, keep_locks?: [], op_id}`. Каталоги разворачиваются в изменённые файлы под ними.
1. Синхронно перехешировать указанные файлы (§4.1, шаг 3).
2. Собрать изменения: `added` → `add`, `modified` → `modify`, `deleted` → `delete`. Файлы `unchanged` и `excluded` пропускаются.
3. Если изменений нет: если среди путей есть файлы, заблокированные мной, снять эти блокировки и вернуть `{commit: null, released_locks}`. Иначе вернуть `NOTHING_TO_COMMIT`.
4. Локальные проверки (каждая возвращает **все** проблемные пути):
   - есть `conflicted` → `CONFLICTS_PRESENT`;
   - `modify` или `delete` при `remote ≠ current` → `OUT_OF_DATE` (`details.paths`);
   - блокировка другого пользователя → `LOCKED_BY_OTHER`;
   - размер больше `max_file_size_mb` → `FILE_TOO_LARGE`.
5. **Переносы**: для каждой пары `delete D` / `add A` с `A.DiskBlob == D.HaveBlob` (однозначное сопоставление; при нескольких кандидатах — с совпадающим именем файла) ставится `A.moved_from = D.path`.
6. **Выгрузка**:
   1. `POST /blobs/missing` для всех `new_blob` (пакеты по 10 000).
   2. Для каждого отсутствующего blob:
      - файл ≤ 64 MiB: прочитать целиком в память, `chunker.Split`, сжать (02 §4), запомнить чанки;
      - файл > 64 MiB, проход 1: `Split` только ради хешей и размеров;
      - в обоих случаях затем `POST /chunks/missing`;
      - файл > 64 MiB, проход 2: повторный `Split`, выгружаются только отсутствующие чанки. Хеши второго прохода должны совпасть с первым.
      - Если итоговый хеш blob ≠ ожидаемому (файл изменился после сканирования): обновить `DiskBlob` и повторить. После 3 попыток → `FILE_CHANGED_DURING_UPLOAD`.
   3. Чанки со stored ≤ 1 MiB отправляются `batch-upload` пакетами до 16 MiB, остальные — `PUT` по одному. Всего в полёте не больше `transfer_parallelism` запросов.
   4. Регистрация `POST /blobs`: blob ≤ 64 MiB — пакетами по 500; крупные — по одному с таймаутом `60 s + size / (50 MiB/s)`. На `CHUNK_MISSING` нужно заново проверить `chunks/missing`, дозагрузить и повторить один раз.
7. **Журнал**: `INSERT journal(op='commit', data=<тело запроса>)` с новым `request_id`.
8. `POST /commits`. Сетевые ошибки и 502/503/504 повторяются до 5 раз с **тем же** `request_id`.
   - `409 OUT_OF_DATE` или `LOCKED_BY_OTHER`: удалить запись журнала, обновить `head` и `locks`, вернуть ошибку с `details` сервера.
9. **Успех** (одна транзакция `state.db`):
   - для `add`/`modify`: `Have := (new_blob, size, commit.id)`, `head[path] := (new_blob, size, commit.id)`;
   - для `delete`: `Have := ∅`, удалить `head[path]`;
   - удалить запись журнала.
   - `meta.head_commit` **не** двигается: событие `commit.created` подтянет и чужие изменения через diff (§9.3).
   - Убрать снятые блокировки из кеша и применить правило read-only (§7).
10. Результат: `{commit: Commit, released_locks, uploaded_bytes, dedup_bytes}`.

### 6.4. Блокировки
- `locks.acquire {workspace_id, paths, comment?}`: только файлы (каталог → `INVALID_PARAMS`).
  1. Локальная проверка: у каждого пути `remote ∈ {current, none}`, иначе `NOT_AT_HEAD` (`details.paths`).
  2. Вызвать `POST /locks` с `base_blob = HaveBlob`.
  3. При успехе обновить кеш и снять read-only.
- `locks.release {workspace_id, paths, allow_modified?: false, force_others?: false}`:
  1. Если какой-то путь `modified` или `deleted`, а `allow_modified = false` → `LOCAL_CHANGES_PRESENT`. UI спрашивает подтверждение и повторяет вызов с `true`.
  2. Вызвать `POST /locks/release` с `force = force_others`.
  3. Применить правило §7.
- `locks.list {workspace_id, mine_only?, prefix?}` — из кеша.

### 6.5. Отмена, исключение, конфликты
- `changes.revert {workspace_id, paths, delete_added?: false, release_locks?: true, op_id}`:
  - `modified`, `deleted`, `conflicted` → скачать `HaveBlob` и записать как в §6.2.3, очистить `conflict`;
  - `added` → при `delete_added` удалить файл, иначе `excluded = 1`;
  - затем снять мои блокировки на этих путях (если `release_locks`) и применить §7.
- `changes.exclude` / `changes.include {workspace_id, paths}` — только для файлов с `HaveBlob == nil`.
- `conflicts.resolve {workspace_id, paths, resolution: "mine"|"theirs", op_id}`:

| kind | mine (оставить своё) | theirs (взять серверное) |
|---|---|---|
| `both_modified` | `Have := сервер`, файл не трогать (станет `modified`) | скачать сервер, `Have := сервер` |
| `modified_vs_deleted` | `Have := ∅` (файл станет `added`) | удалить файл, `Have := ∅` |
| `deleted_vs_modified` | `Have := сервер`, файла нет (станет `deleted`) | скачать сервер, `Have := сервер` |
| `both_added` | `Have := сервер` (станет `modified`) | скачать сервер, `Have := сервер` |

  После обоих вариантов `conflict = NULL`. «Сервер» — это `server_blob` и `server_commit` из `ConflictInfo`; если голова с тех пор ушла вперёд, берётся текущий `head`.

### 6.6. Восстановление после сбоя
- **Коммит**: если в `journal` есть запись, повторить `POST /commits` с тем же телом. Это делается при открытии, когда сервер становится онлайн, и в начале каждого `commit.create`: пока запись есть, новый коммит не отправляется, иначе те же изменения могли бы попасть на сервер дважды.
  - `201` или `200` (дубликат) → применить §6.3, шаг 9.
  - `409` или другой отказ `4xx`, кроме `401` → удалить запись (коммит не состоялся).
  - Сеть недоступна, нужен вход, не принят сертификат или операция отменена (`SERVER_UNREACHABLE`, `AUTH_REQUIRED`, `CERT_*`, `CANCELLED`) → оставить запись и повторить, когда сервер станет онлайн. `commit.create` возвращает эту ошибку как есть.
  - Повтор не удался по другой причине (`5xx`, ответ не разобран, запись журнала не читается) → запись остаётся, а `commit.create` возвращает `PENDING_COMMIT` с `details: {message, paths, reason}`: описание и пути неподтверждённого коммита (пустые, если запись не читается) и текст причины.
  - `commit.discard_pending {workspace_id}` → `{discarded: bool}` удаляет запись журнала по решению пользователя. Это тяжёлая операция рабочей копии (`WORKSPACE_BUSY`, если идёт другая). Файлы и модель не меняются: изменения остаются локальными и отправляются новым коммитом. Если сервер всё же принял коммит, он придёт как входящий, и правило самовосстановления (§4.1, п. 6) совместит его с файлами на диске. Метод доступен только `desktop` и `dev` (§11.5).
- **Sync**: журнала нет. Целостность обеспечивают атомарный rename и правило самовосстановления (§4.1, п. 6). Осиротевшие файлы в `.avcs/tmp` удаляются при открытии.

### 6.7. Ветки
- `branches.list {workspace_id}` → `{branches: [Branch], current}`.
- `branches.create {workspace_id, name, from_commit_id?, switch?: false}`. По умолчанию `from` = `meta.head_commit`.
- `branches.switch {workspace_id, name, op_id}`:
  1. Требуется отсутствие локальных изменений (`modified`, `added`, `deleted`, `conflicted`; `excluded` допускается). Иначе `LOCAL_CHANGES_PRESENT` со списком.
  2. Получить `snapshot` головы целевой ветки и выполнить sync с этой целью.
  3. Заменить таблицу `head`, записать `meta.branch` и `meta.head_commit`, вызвать `PATCH /workspaces/{id} {branch}`.
  4. Блокировки остаются: они действуют на весь репозиторий.

### 6.8. История и ревизии
- `history.list {workspace_id, path?, branch?, before?, limit?}` проксирует `GET /commits`. Если указан путь, добавляет `have_commit` этого файла.
- `history.commit {workspace_id, commit_id, offset?, limit?}` → `{commit, changes, total}`.
- `files.export_revision {workspace_id, path, commit_id, dest_path?}`:
  1. Найти blob через `GET /tree?commit=<id>&path=<родительская папка>`. Если записи нет → `NOT_FOUND`.
  2. Скачать (§6.2.3) в `dest_path` или в `%LOCALAPPDATA%\AVCS\revisions\<blob>\<имя>`.
  3. Вернуть `{written_path}`. Файл получает атрибут read-only.

### 6.9. Известные ограничения v1
- Переименование, меняющее только регистр (`A.uasset` → `a.uasset`), не отслеживается: файлы сопоставляются по `PathKey`, и статус остаётся `unchanged`. На сервере остаётся прежнее написание. Чтобы сменить регистр, нужно два коммита через промежуточное имя. Это описано в руководстве пользователя.
- Символические ссылки и reparse points не версионируются (попадают в `problems`).
- Пустые каталоги не версионируются.

## 7. Правило read-only

Применяется, только если `repo.settings.enforce_readonly = true`. Файл должен быть **только для чтения** тогда и только тогда, когда:
`tracked && lockable && local == unchanged && !(lock != nil && lock.is_mine)`.
Изменённые файлы не делаются read-only: пользователь сознательно сделал их записываемыми.
Правило применяется после записи файла при sync или revert, после коммита, после взятия или снятия блокировки, после события `locks.*` и после изменения настроек репозитория (проход по всем файлам).
Реализация: `GetFileAttributes`, затем установка или снятие `FILE_ATTRIBUTE_READONLY` через `SetFileAttributes` с сохранением остальных битов. Ошибки только логируются.

## 8. Связь с сервером (`internal/agent/serverclient`)

### 8.1. TLS и доверие (TOFU)
- URL нормализуется: схема `https`, хост в нижнем регистре, порт по умолчанию 7443, без завершающего `/`.
- Если у сервера в `servers.cert_pin` записан отпечаток: `InsecureSkipVerify = true` плюс `VerifyConnection`, сравнивающий `hex(SHA-256(leaf.Raw))` с отпечатком через `subtle.ConstantTimeCompare`. Расхождение даёт ошибку `CERT_CHANGED` с `details {expected, actual}`.
- Если отпечатка нет: обычная проверка системными корнями. Ошибка `x509.UnknownAuthorityError` или имени даёт `CERT_UNTRUSTED` с `details {fingerprint, subject, not_after}`. Пользователь подтверждает отпечаток в Desktop (`auth.trust_certificate`), после чего он записывается в `cert_pin`.
- `MinVersion = TLS 1.2`.

### 8.2. HTTP
- Один `http.Client` на сервер. `Transport`: `ForceAttemptHTTP2 = true`, `MaxIdleConnsPerHost = 32`, dial — 10 s, TLS handshake — 10 s.
- Таймауты через контекст: обычный JSON-запрос — 60 s, `POST /commits` — 10 min, регистрация blob — §6.3, передача чанка — 5 min.
- Заголовки: `Authorization`, `X-AVCS-Client: avcs-agent/<ver> windows`.
- Ошибки `401` (`UNAUTHENTICATED` или `TOKEN_EXPIRED`) переводят сервер в состояние `auth_required` и рассылают событие `connection`. Операции завершаются с `AUTH_REQUIRED`.
- Лимит скорости: при `bandwidth_limit_mbps > 0` `rate.Limiter` по байтам оборачивает тела запросов и ответов.

### 8.3. Повторы
Повторяются только идемпотентные запросы: все GET, `chunks/*`, `blobs/*`, `POST /commits` (тот же `request_id`), `locks` и `locks/release`. Повтор при сетевой ошибке и статусах 502, 503, 504, с паузами 0.5, 1, 2, 4, 8 s (до 5 попыток). На остальные 4xx повторов нет.

### 8.4. Состояние соединения сервера
`online | offline | auth_required | cert_untrusted | cert_changed`. В состоянии `offline` переподключение идёт с экспоненциальной паузой от 1 s до 30 s. Локальные статусы работают и офлайн: `remote` берётся из последнего известного `head`.

## 9. Отслеживание сервера

### 9.1. WebSocket
Одно соединение на сервер: `GET /api/v1/events?since=<servers.last_event_id>`, заголовок `X-AVCS-Workspaces` перечисляет рабочие копии этого сервера. После каждого обработанного события `last_event_id` сохраняется (не чаще раза в секунду). На `resync_required` все рабочие копии сервера выполняют §9.3 с полной перезагрузкой блокировок и настроек.

### 9.2. Обработка событий
| Событие | Действие агента |
|---|---|
| `commit.created` (репозиторий и ветка рабочей копии) | если `commit_id > meta.head_commit` → §9.3; уведомление `notification{kind:"commit"}`, если автор — не я |
| `locks.acquired` / `locks.released` | обновить `locks`, применить §7 к путям, `workspace_changed{paths}`. Если `forced_by` есть и снята моя блокировка → `notification{kind:"lock_forced"}` |
| `repo.updated` | перечитать `GET /repos/{repo}`, пересобрать матчеры, применить §7 ко всем |
| `repo.access_changed` | перечитать репозиторий; на `404` рабочая копия получает `connection = "no_access"` |
| `branch.deleted` (ветка рабочей копии) | `notification{kind:"branch_deleted"}`. Работа продолжается, коммиты будут получать `NOT_FOUND` |
| остальные | переслать подписчикам как `server_event` |

### 9.3. Обновление головы
1. `GET /repos/{repo}/branches` → `head_id` ветки.
2. Если `meta.head_commit == ''`: загрузить `snapshot(head_id)` целиком в `head`.
3. Иначе, если `head_id > meta.head_commit`: применить `GET /diff?from=<meta.head_commit>&to=<head_id>` к таблице `head`. Если `head_id < meta.head_commit` (сервер восстановлен из бэкапа), очистить `head` и загрузить `snapshot(head_id)` целиком, записать в лог предупреждение.
4. Записать `meta.head_commit = head_id` и разослать `workspace_changed`.
5. Блокировки: при открытии и после `resync_required` — `GET /locks` целиком.

## 10. Пути от клиентов
Методы принимают абсолютные пути (UE присылает `D:/Projects/Villa/Content/A.uasset` с прямыми слэшами) или пути репозитория. Агент приводит путь к виду репозитория через `paths.FromOS`, поиск рабочей копии идёт по префиксу без учёта регистра. Путь вне рабочей копии даёт `PATH_OUTSIDE_WORKSPACE`. В ответах есть и `path`, и `abs_path` (с обратными слэшами Windows и регистром как на диске).

## 11. Протокол pipe (`pkg/rpcproto`)

### 11.1. Транспорт
- Named Pipe `\\.\pipe\avcs-agent-<SID текущего пользователя>`. SID берётся из `windows.GetCurrentProcessToken().GetTokenUser()`.
- `winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;<SID>)", InputBufferSize: 65536, OutputBufferSize: 65536})` — доступ только текущему пользователю.
- Соединение можно использовать для нескольких запросов **последовательно**. Параллелизм обеспечивается несколькими соединениями. Каждое соединение обслуживает своя горутина.

### 11.2. Кадрирование
`[длина: uint32 little-endian][UTF-8 JSON длиной «длина» байт]`. Максимум 64 MiB. Превышение — ошибка, соединение закрывается.

### 11.3. Сообщения
```jsonc
// запрос клиента
{ "id": "42", "method": "status.get", "params": { … } }
// успешный ответ
{ "id": "42", "result": { … } }
// ошибка
{ "id": "42", "error": { "code": "LOCKED_BY_OTHER", "message": "…", "details": { … } } }
// прогресс (0..N кадров до финального ответа на тот же id)
{ "id": "42", "progress": { "op_id": "…", "stage": "upload", "message": "Отправка: Villa.umap",
                            "files_done": 3, "files_total": 10, "bytes_done": 1048576, "bytes_total": 734003200 } }
// событие (только на соединении после events.subscribe)
{ "event": "workspace_changed", "data": { … } }
```
Стадии прогресса: `register`, `snapshot`, `scan`, `hash`, `upload`, `commit`, `download`, `apply`, `delete`. Прогресс отправляется не чаще 10 раз в секунду.

### 11.4. Отмена и подписка
- `ops.cancel {op_id}` из **другого** соединения отменяет контекст операции. Операция завершается ошибкой `CANCELLED`.
- `events.subscribe {workspace_ids?: []}`: после ответа `{ "result": {} }` соединение превращается в поток событий до закрытия клиентом. Типы:

| event | data |
|---|---|
| `workspace_changed` | `{workspace_id, paths: [..] \| null, reason: "scan\|sync\|commit\|locks\|server\|revert\|resolve"}` |
| `workspace_info` | `WorkspaceInfo` (при изменении счётчиков) |
| `connection` | `{server_url, state}` |
| `op_progress` | объект прогресса |
| `op_finished` | `{op_id, kind, workspace_id, ok, error?}` |
| `server_event` | `{server_url, event}` (сырое событие WebSocket) |
| `notification` | `{kind: "commit\|lock_forced\|branch_deleted\|sync_failed", title, text, workspace_id?}` |

### 11.5. Клиенты
Первым запросом на соединении можно отправить `agent.hello {client: "desktop"|"ue-plugin"|"dev", client_version}`. Методы `agent.shutdown`, `server.call`, `agent.settings.set` и `commit.discard_pending` доступны только для `desktop` и `dev`, иначе `NOT_ALLOWED_FOR_CLIENT`.

## 12. Методы

| Метод | Параметры | Результат | Длинный |
|---|---|---|:-:|
| `agent.hello` | `{client, client_version}` | `{agent_version, protocol: 1, pid}` | |
| `agent.shutdown` | `{}` | `{}` | |
| `agent.settings.get` / `.set` | `{}` / частичный `Settings` | `Settings` | |
| `agent.diagnostics` | `{dest_path}` | `{written_path}` (zip: логи и `agent.db` без токенов) | |
| `auth.servers` | `{}` | `{servers: [{url, name, server_id, login, user, state}]}` | |
| `auth.probe` | `{server_url}` | `{server_info, cert: {fingerprint, subject, not_after, trusted, pinned_fingerprint?}}`. `pinned_fingerprint` есть, только если сохранённый отпечаток не совпадает с предъявленным (сертификат сменился) | |
| `auth.trust_certificate` | `{server_url, fingerprint}` | `{}` | |
| `auth.login` | `{server_url, login, password}` | `{user}` | |
| `auth.change_password` | `{server_url, old_password, new_password}` | `{}` | |
| `auth.logout` | `{server_url}` | `{}` | |
| `auth.remove_server` | `{server_url}` | `{}` (если у сервера нет рабочих копий) | |
| `server.call` | `{server_url, method, path, query?, body?}` | `{status, body}` (path начинается с `/api/v1/`) | |
| `repos.list` | `{server_url}` | `{repos: [Repo]}` | |
| `repos.branches` | `{server_url, repo}` | `{branches: [Branch]}` | |
| `workspace.list` | `{}` | `{workspaces: [WorkspaceInfo]}` | |
| `workspace.adopt_preview` | `{server_url, repo, branch, root_path}` | см. §6.1 | ✔ |
| `workspace.create` | §6.1 | `WorkspaceInfo` | ✔ |
| `workspace.find` | `{path}` | `WorkspaceInfo` или `WORKSPACE_NOT_FOUND` | |
| `workspace.info` | `{workspace_id}` | `WorkspaceInfo` | |
| `workspace.refresh` | `{workspace_id, paths?, rehash?: false}` (§4.1, п. 3) | `{}` | ✔ |
| `workspace.remove` | `{workspace_id, delete_files: false}` | `{}` (удаляет `.avcs`, снимает регистрацию; файлы при `delete_files`) | |
| `status.get` | `{workspace_id, paths, recursive?: true, only_interesting?: false, include_history?: false, history_limit?: 50}` | `{files: [FileStatus], history?: {<path>: [Revision]}}` | |
| `changes.list` | `{workspace_id}` | `{changes: [FileStatus], excluded: [FileStatus], conflicts: [FileStatus]}` | |
| `incoming.list` | `{workspace_id}` | `{head_commit, items: [{path, action, size, commit_id, conflict}]}` | |
| `sync.run` | §6.2 | `SyncResult` | ✔ |
| `commit.create` | §6.3 | `CommitResult` | ✔ |
| `commit.discard_pending` | `{workspace_id}` (§6.6) | `{discarded: bool}` | |
| `locks.list` / `locks.acquire` / `locks.release` | §6.4 | `{locks}` / `{locks}` / `{released, not_owned}` | |
| `changes.revert` | §6.5 | `{reverted, failed}` | ✔ |
| `changes.exclude` / `changes.include` | `{workspace_id, paths}` | `{}` | |
| `conflicts.resolve` | §6.5 | `{resolved, failed}` | ✔ |
| `history.list` / `history.commit` | §6.8 | см. §6.8 | |
| `files.export_revision` | §6.8 | `{written_path}` | ✔ |
| `branches.list` / `.create` / `.switch` | §6.7 | — | switch ✔ |
| `ops.cancel` | `{op_id}` | `{}` | |
| `ops.list` | `{}` | `{ops: [{op_id, kind, workspace_id, started_at, progress}]}` | |
| `events.subscribe` | `{workspace_ids?}` | поток событий | |

`only_interesting = true` означает: вернуть только файлы, у которых `local ∉ {unchanged, ignored}`, или `remote ∉ {current, none}`, или есть `lock`.

При `recursive = false` и единственном пути-каталоге ответ дополнительно содержит `dirs: [{path, name}]`: непосредственные подкаталоги по объединению путей `head`, `have` и диска, без игнорируемых и без `.avcs`. Сортировка по имени без учёта регистра. Так работает вкладка «Файлы» в Desktop.

### 12.1. `WorkspaceInfo`
```jsonc
{ "id": "…", "name": "Villa", "root_path": "D:\\Projects\\Villa", "server_url": "https://vcs:7443",
  "repo": "villa-sochi", "branch": "main", "user_login": "ivan", "head_commit": 124,
  "incoming_count": 3, "change_count": 5, "conflict_count": 0, "excluded_count": 1, "my_locks_count": 2,
  "connection": "online",          // online|offline|auth_required|cert_untrusted|cert_changed|no_access
  "scan_state": "idle", "last_scan_at": "…",
  "enforce_readonly": true, "lockable_patterns": ["*.uasset", "…"],
  "problems": [ { "path": "Content/aux.uasset", "kind": "invalid_path", "message": "…" } ],
  "busy_op": null }                // или {op_id, kind}
```

### 12.2. `Revision` (история файла для UE)
`{commit_id, author_login, author_name, message, created_at, action: "add|modify|delete", blob, size, moved_from}`

## 13. Коды ошибок агента
К серверным кодам (03 §2), которые передаются как есть, добавляются:
`INVALID_PARAMS`, `UNKNOWN_METHOD`, `NOT_ALLOWED_FOR_CLIENT`, `WORKSPACE_NOT_FOUND`, `PATH_OUTSIDE_WORKSPACE`, `WORKSPACE_BUSY`, `SERVER_UNREACHABLE`, `AUTH_REQUIRED`, `CERT_UNTRUSTED`, `CERT_CHANGED`, `CONFLICTS_PRESENT`, `LOCAL_CHANGES_PRESENT`, `NOTHING_TO_COMMIT`, `FILE_IN_USE`, `FILE_CHANGED_DURING_UPLOAD`, `CANCELLED`, `ROOT_NOT_EMPTY`, `ROOT_OVERLAPS_WORKSPACE`, `PENDING_COMMIT`, `INTERNAL`.
`PENDING_COMMIT` (§6.6) несёт `details: {message, paths, reason}`.
К `RATE_LIMITED` агент добавляет `details {retry_after_sec}` из заголовка `Retry-After`: Desktop показывает, через сколько минут повторить.
Коды `NOT_AT_HEAD` и `OUT_OF_DATE` агент возвращает и сам, по результатам локальной проверки. Тогда в `details` лежит `{paths: [...]}`.
