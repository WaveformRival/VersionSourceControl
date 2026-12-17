# 02. Модель хранения: хеши, пути, чанки, деревья, БД сервера

Этот документ — контракт. Форматы данных, алгоритмы и DDL нужно реализовать **в точности**, как написано здесь.

## 1. Хеширование (`pkg/core/hash`)

- Алгоритм: **BLAKE3**, 256 бит (`github.com/zeebo/blake3`, `blake3.Sum256`, потоковый `blake3.New()`).
- Тип: `type Hash [32]byte`. Методы: `String()` возвращает 64 символа hex в нижнем регистре, `IsZero()`, `MarshalJSON` и `UnmarshalJSON` (строка hex). Функции: `Parse(s string) (Hash, error)` принимает ровно 64 символа `[0-9a-f]`, `Sum(b []byte) Hash`, `NewHasher()` реализует `io.Writer` и возвращает `Sum() Hash`.
- Тест: `Sum([]byte(""))` = `af1349b9f5f9a1a6a0404dea36dcc9499bcb25c9adc112b7cc9a93cae41f3262`. Дополнительно — несколько векторов из официального `test_vectors.json` репозитория BLAKE3 (поле `hash`, первые 32 байта).

Что чем хешируется:
| Объект | Хеш вычисляется от |
|---|---|
| Чанк | несжатых байтов чанка |
| Blob | всего несжатого содержимого файла (конкатенации чанков) |
| Дерево | канонической JSON-кодировки (§5.3) **до** сжатия |

Blob из одного чанка имеет тот же хеш, что и этот чанк. Это нормально и ожидаемо.

## 2. Пути (`pkg/core/paths`)

Путь в репозитории — UTF-8 строка относительно корня рабочей копии с разделителем `/`.

### 2.1. Правила валидации (`Validate(p string) error`, ошибка `INVALID_PATH` с причиной)
1. Валидный UTF-8, длина от 1 до 1024 байт.
2. Не начинается и не заканчивается на `/`, нет `//`.
3. Каждый сегмент: не пустой, не `.` и не `..`, длина ≤ 255 единиц UTF-16, не заканчивается на `.` или пробел.
4. Запрещённые символы: `< > : " \ | ? *` и коды `0x00–0x1F`.
5. Зарезервированные имена Windows (без учёта регистра и с любым расширением): `CON PRN AUX NUL COM1–COM9 LPT1–LPT9`. Например, `aux.uasset` запрещён.
6. Первый сегмент не может быть `.avcs` (без учёта регистра).

### 2.2. Нормализация
- `FromOS(root, abs string) (string, error)`: абсолютный путь Windows переводится в путь репозитория. Делается `filepath.Clean`, проверяется, что путь лежит внутри `root` (сравнение без учёта регистра), обратные слэши заменяются на `/`, затем `Validate`.
- `ToOS(root, p string) string` — обратное преобразование.
- Unicode **не нормализуется** (NFC/NFD не применяется): Windows этого не делает.

### 2.3. Ключ сравнения
`PathKey(p) = strings.ToLower(p)`. Уникальность путей в дереве, блокировки, индексы истории и сопоставления в агенте строятся **по ключу**. В выводе используется оригинальное написание (`path`). Два пути, отличающиеся только регистром, одновременно существовать не могут (ошибка `PATH_CASE_CONFLICT`).

## 3. Чанкинг (`pkg/core/chunker`)

- Библиотека: `github.com/restic/chunker`.
- Полином: константа `Pol = chunker.Pol(0x3DA3358B4DC173)`. В тесте проверяется `Pol.Irreducible() == true`. **Менять полином после релиза нельзя**: дедупликация не сломается, но перестанет работать между старыми и новыми версиями.
- Границы: `MinSize = 512 KiB`, `MaxSize = 8 MiB`, средний размер — `SetAverageBits(20)` (≈1 MiB).
- Файл размером ≤ `MinSize` — это ровно один чанк, chunker не запускается (результат тот же, просто быстрее).
- Файл размером 0 — это blob с `size=0` и `chunk_count=0`, хеш = BLAKE3 пустой строки.
- API пакета:
```go
type Chunk struct {
    Index  int
    Offset int64
    Size   int64     // несжатый размер
    Hash   hash.Hash
}
// Split читает r до EOF, для каждого чанка вызывает fn (data валиден только внутри вызова),
// параллельно считает хеш всего blob и возвращает его вместе с размером.
func Split(ctx context.Context, r io.Reader, fn func(c Chunk, data []byte) error) (blob hash.Hash, size int64, err error)
```
- Буфер берётся из `sync.Pool` (8 MiB). Внутри `Split` аллокаций на каждый чанк быть не должно.

## 4. Сжатие (`pkg/core/compress`)

- Коды: `0 = none`, `1 = zstd`.
- `Encode(raw []byte) (stored []byte, code int)`:
  1. Если `len(raw) < 4096` → вернуть `raw, 0`.
  2. Сжать zstd с уровнем `zstd.SpeedDefault` (энкодеры из пула, `EncodeAll`).
  3. Если `len(compressed) > len(raw)*95/100` → вернуть `raw, 0`, иначе `compressed, 1`.
- `Decode(stored []byte, code int, rawSize int) ([]byte, error)`: при `code=1` распаковать с лимитом `rawSize` (декодер с `WithDecoderMaxMemory`) и проверить длину.
- Агент **не пытается сжимать** чанки файлов с расширениями `.png .jpg .jpeg .webp .mp4 .mov .mkv .avi .zip .7z .rar .gz .mp3 .ogg .flac`: сразу код `0`.

## 5. Объекты

### 5.1. Чанк
Хранится в файле `objects/<repo_uuid>/<hh>/<hh>/<hex64>`, где `hh` — первые 2 и следующие 2 символа hex. Содержимое файла — `stored`-байты (сжатые или нет). Код сжатия и размеры записаны в таблице `chunks`.

### 5.2. Blob (манифест)
Таблицы `blobs` и `blob_chunks`: упорядоченный список `(chunk_hash, raw_size)`. Смещение чанка не хранится, оно равно сумме `raw_size` предыдущих чанков.

### 5.3. Дерево
```go
type TreeEntry struct {
    Name   string `json:"n"` // имя сегмента в оригинальном регистре
    Type   string `json:"t"` // "f" — файл, "d" — папка
    Hash   string `json:"h"` // hex: для f — blob, для d — дерево
    Size   int64  `json:"s"` // для f — размер файла; для d — сумма размеров всех файлов поддерева
    Commit int64  `json:"c"` // для f — номер коммита, в котором эта версия появилась по этому пути; для d — 0
}
```
- **Каноническая кодировка**: `json.Marshal([]TreeEntry)` (стандартный `encoding/json`), элементы отсортированы по `Name` побайтно (`sort.Slice` по `a.Name < b.Name`). Пустое дерево — `[]`.
- Хеш дерева = `BLAKE3(каноническая кодировка)`.
- В таблице `trees.data` дерево хранится сжатым через zstd (всегда код 1, без эвристики).
- Внутри одного дерева нет двух записей с одинаковым `strings.ToLower(Name)`.
- Пустых папок в деревьях не бывает: папка, ставшая пустой, удаляется из родителя.
- Сервер держит LRU-кеш декодированных деревьев (ключ — `(repo_id, hash)`, лимит 128 МБ по оценке размера).

### 5.4. Коммит
Строка в таблице `commits`: `id` (номер внутри репозитория), `branch_id`, `first_parent_id`, `second_parent_id` (только у слияний, фаза 6), `root_tree`, автор, сообщение (1–10 000 символов, пробелы по краям обрезаются), `workspace_id`, `request_id`, `change_count`, `created_at`. Коммит `0` создаётся вместе с репозиторием: дерево пустое, сообщение `Repository created`, автор — создатель.

### 5.5. Ветка
`branches.head_commit_id` — номер коммита. Имя ветки: 1–64 символа, разрешены буквы Unicode, цифры и `. _ -`, первый символ — буква или цифра. Без учёта регистра имя уникально среди неудалённых веток репозитория.

## 6. Алгоритм применения изменений к дереву (`internal/server/trees`)

Вход: корень головы ветки `root`, номер нового коммита `N` и список изменений `[]Change{Path, Action, BaseBlob, NewBlob, Size, MovedFrom}`.
Выход: новый корень и список конфликтов. Если конфликтов больше нуля, транзакция откатывается.

```
1. Провалидировать каждый Path (§2.1). Дубликаты по PathKey в одном запросе → VALIDATION_FAILED.
2. Построить дерево групп: узел = {files: map[lowerName]Change, dirs: map[lowerName]*узел, dirName: map[lowerName]оригинальноеИмя}.
3. newHash, empty := apply(rootHash, rootNode)
   apply(h, node):
     entries := loadTree(h)                       // nil-хеш → пусто
     idx := map[lower(Name)]*entry
     // 3a. файлы: сначала delete, потом modify, потом add (детерминированный порядок)
     for ch in node.files отсортированные (delete, modify, add):
       e := idx[lower(name)]
       switch ch.Action:
       case delete:
         if e == nil: пропустить (уже удалён — результат тот же)
         elif e.Type != "f": конфликт TYPE_CONFLICT
         elif e.Hash != ch.BaseBlob: конфликт OUT_OF_DATE
         else удалить e
       case modify:
         if e == nil: конфликт DELETED_ON_SERVER
         elif e.Type != "f": конфликт TYPE_CONFLICT
         elif e.Hash != ch.BaseBlob: конфликт OUT_OF_DATE
         else e.Hash, e.Size, e.Commit = ch.NewBlob, ch.Size, N   // имя сохраняет регистр из e
       case add:
         if e == nil: вставить {name, "f", NewBlob, Size, N}
         elif e.Type == "f" && e.Hash == ch.NewBlob && e.Name == name: ничего (идемпотентно)
         elif e.Type == "f" && e.Name != name: конфликт PATH_CASE_CONFLICT
         else: конфликт ALREADY_EXISTS (или TYPE_CONFLICT, если e — папка)
     // 3b. подпапки
     for (lname, sub) in node.dirs:
       e := idx[lname]
       if e != nil && e.Type == "f": конфликт TYPE_CONFLICT для всех изменений в sub; continue
       h2, empty2 := apply(e?.Hash, sub)
       if empty2: удалить e (если был)
       elif e == nil: вставить {dirName[lname], "d", h2, size(h2), 0}
       else e.Hash, e.Size = h2, size(h2)
     если entries пуст → вернуть (nil, true)
     отсортировать, закодировать, h := BLAKE3, INSERT OR IGNORE INTO trees, вернуть (h, false)
4. Если корень пуст → newRoot = хеш пустого дерева "[]" (он тоже сохраняется).
```
Конфликт содержит: `path`, `kind` (`OUT_OF_DATE | DELETED_ON_SERVER | ALREADY_EXISTS | TYPE_CONFLICT | PATH_CASE_CONFLICT`), `head_blob` (если есть) и `head_commit` (`e.Commit`, если есть).

## 7. Алгоритм diff деревьев

`Diff(a, b Hash, prefix string, emit func(DiffEntry))`, где `DiffEntry{Path, Action(add|modify|delete), OldBlob, NewBlob, Size, Commit}`:
```
if a == b: return
A := loadTree(a) (nil → пусто), B := loadTree(b)
для каждого lowerName из объединения, в порядке сортировки B-имени (иначе A-имени) побайтно:
  ea, eb := A[ln], B[ln]
  ea=nil, eb=f            → add(eb)
  ea=f,  eb=nil           → delete(ea)
  ea=f,  eb=f, hash≠      → modify; при равном хеше и разном регистре имени → delete(ea)+add(eb)
  ea=d,  eb=d             → Diff(ea.h, eb.h, prefix+eb.n+"/")
  ea=nil, eb=d            → Diff(nil, eb.h, …)
  ea=d,  eb=nil           → Diff(ea.h, nil, …)
  ea=f,  eb=d             → delete(ea); Diff(nil, eb.h, …)
  ea=d,  eb=f             → Diff(ea.h, nil, …); add(eb)
```
Результат детерминирован, обход идёт в глубину. Тот же алгоритм с `a = nil` выдаёт полный снимок.

## 8. Схема БД сервера (`internal/server/migrations/0001_init.sql`)

Миграции — файлы `NNNN_name.sql` (embed). Раннер создаёт таблицу `schema_migrations(version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)` и применяет недостающие миграции по возрастанию, каждую в своей транзакции.

```sql
CREATE TABLE users (
  id                   INTEGER PRIMARY KEY,
  login                TEXT    NOT NULL,
  login_key            TEXT    NOT NULL UNIQUE,            -- lower(login)
  display_name         TEXT    NOT NULL,
  email                TEXT    NOT NULL DEFAULT '',
  password_hash        TEXT    NOT NULL,                   -- PHC-строка argon2id
  is_admin             INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0,1)),
  disabled             INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0,1)),
  must_change_password INTEGER NOT NULL DEFAULT 0 CHECK (must_change_password IN (0,1)),
  created_at           TEXT    NOT NULL,
  updated_at           TEXT    NOT NULL
);

CREATE TABLE tokens (
  id           INTEGER PRIMARY KEY,
  user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token_hash   BLOB    NOT NULL UNIQUE,                    -- SHA-256 от токена
  device_name  TEXT    NOT NULL,
  created_at   TEXT    NOT NULL,
  last_used_at TEXT    NOT NULL,
  expires_at   TEXT    NOT NULL,
  revoked_at   TEXT
);
CREATE INDEX tokens_user ON tokens(user_id);

CREATE TABLE login_attempts (
  id        INTEGER PRIMARY KEY,
  login_key TEXT    NOT NULL,
  ip        TEXT    NOT NULL,
  success   INTEGER NOT NULL,
  at        TEXT    NOT NULL
);
CREATE INDEX login_attempts_key_at ON login_attempts(login_key, at);

CREATE TABLE repos (
  id             INTEGER PRIMARY KEY,
  uuid           TEXT    NOT NULL UNIQUE,                  -- имя папки в objects/
  name           TEXT    NOT NULL,                         -- [a-z0-9][a-z0-9._-]{0,63}
  name_key       TEXT    NOT NULL UNIQUE,
  description    TEXT    NOT NULL DEFAULT '',
  default_branch TEXT    NOT NULL,
  settings_json  TEXT    NOT NULL,                         -- §8.1
  next_commit_id INTEGER NOT NULL DEFAULT 1,
  archived       INTEGER NOT NULL DEFAULT 0 CHECK (archived IN (0,1)),
  created_by     INTEGER REFERENCES users(id),
  created_at     TEXT    NOT NULL
);

CREATE TABLE repo_members (
  repo_id INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role    TEXT    NOT NULL CHECK (role IN ('reader','writer','maintainer')),
  PRIMARY KEY (repo_id, user_id)
) WITHOUT ROWID;

CREATE TABLE branches (
  id             INTEGER PRIMARY KEY,
  repo_id        INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  name           TEXT    NOT NULL,
  name_key       TEXT    NOT NULL,
  head_commit_id INTEGER NOT NULL,
  protected      INTEGER NOT NULL DEFAULT 0 CHECK (protected IN (0,1)),
  created_by     INTEGER REFERENCES users(id),
  created_at     TEXT    NOT NULL,
  deleted_at     TEXT
);
CREATE UNIQUE INDEX branches_live_name ON branches(repo_id, name_key) WHERE deleted_at IS NULL;

CREATE TABLE commits (
  repo_id          INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  id               INTEGER NOT NULL,
  branch_id        INTEGER NOT NULL REFERENCES branches(id),
  first_parent_id  INTEGER,
  second_parent_id INTEGER,
  root_tree        BLOB    NOT NULL,
  author_id        INTEGER NOT NULL REFERENCES users(id),
  message          TEXT    NOT NULL,
  workspace_id     TEXT,
  request_id       TEXT,
  change_count     INTEGER NOT NULL,
  created_at       TEXT    NOT NULL,
  PRIMARY KEY (repo_id, id)
) WITHOUT ROWID;
CREATE UNIQUE INDEX commits_request ON commits(repo_id, request_id) WHERE request_id IS NOT NULL;

CREATE TABLE commit_changes (
  repo_id    INTEGER NOT NULL,
  commit_id  INTEGER NOT NULL,
  path_key   TEXT    NOT NULL,
  path       TEXT    NOT NULL,
  action     TEXT    NOT NULL CHECK (action IN ('add','modify','delete')),
  old_blob   BLOB,
  new_blob   BLOB,
  size       INTEGER NOT NULL DEFAULT 0,
  moved_from TEXT,
  PRIMARY KEY (repo_id, commit_id, path_key)
) WITHOUT ROWID;
CREATE INDEX commit_changes_by_path ON commit_changes(repo_id, path_key, commit_id DESC);

CREATE TABLE trees (
  repo_id INTEGER NOT NULL,
  hash    BLOB    NOT NULL,
  data    BLOB    NOT NULL,                                -- zstd(каноничный JSON)
  PRIMARY KEY (repo_id, hash)
) WITHOUT ROWID;

CREATE TABLE chunks (
  repo_id     INTEGER NOT NULL,
  hash        BLOB    NOT NULL,
  raw_size    INTEGER NOT NULL,
  stored_size INTEGER NOT NULL,
  compression INTEGER NOT NULL CHECK (compression IN (0,1)),
  created_at  TEXT    NOT NULL,
  PRIMARY KEY (repo_id, hash)
) WITHOUT ROWID;

CREATE TABLE blobs (
  repo_id     INTEGER NOT NULL,
  hash        BLOB    NOT NULL,
  size        INTEGER NOT NULL,
  chunk_count INTEGER NOT NULL,
  committed   INTEGER NOT NULL DEFAULT 0 CHECK (committed IN (0,1)),
  created_at  TEXT    NOT NULL,
  PRIMARY KEY (repo_id, hash)
) WITHOUT ROWID;

CREATE TABLE blob_chunks (
  repo_id    INTEGER NOT NULL,
  blob_hash  BLOB    NOT NULL,
  idx        INTEGER NOT NULL,
  chunk_hash BLOB    NOT NULL,
  raw_size   INTEGER NOT NULL,
  PRIMARY KEY (repo_id, blob_hash, idx)
) WITHOUT ROWID;
CREATE INDEX blob_chunks_by_chunk ON blob_chunks(repo_id, chunk_hash);

CREATE TABLE workspaces (
  id           TEXT    PRIMARY KEY,                        -- UUID от агента
  repo_id      INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  user_id      INTEGER NOT NULL REFERENCES users(id),
  name         TEXT    NOT NULL,
  host_name    TEXT    NOT NULL,
  root_path    TEXT    NOT NULL,
  branch       TEXT    NOT NULL,
  created_at   TEXT    NOT NULL,
  last_seen_at TEXT    NOT NULL,
  deleted_at   TEXT
);

CREATE TABLE locks (
  repo_id      INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  path_key     TEXT    NOT NULL,
  path         TEXT    NOT NULL,
  user_id      INTEGER NOT NULL REFERENCES users(id),
  workspace_id TEXT    NOT NULL,
  branch       TEXT    NOT NULL,                           -- ветка, в которой взята (для информации)
  comment      TEXT    NOT NULL DEFAULT '',
  created_at   TEXT    NOT NULL,
  PRIMARY KEY (repo_id, path_key)
) WITHOUT ROWID;
CREATE INDEX locks_by_user ON locks(user_id);

CREATE TABLE events (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  repo_id    INTEGER,                                      -- NULL для серверных событий
  type       TEXT    NOT NULL,
  data       TEXT    NOT NULL,                             -- JSON
  created_at TEXT    NOT NULL
);
CREATE INDEX events_created ON events(created_at);

CREATE TABLE audit_log (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id    INTEGER,
  action     TEXT    NOT NULL,                             -- см. 07 §1.4
  target     TEXT    NOT NULL,
  details    TEXT    NOT NULL DEFAULT '{}',
  ip         TEXT    NOT NULL DEFAULT '',
  created_at TEXT    NOT NULL
);

CREATE TABLE jobs (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  kind        TEXT    NOT NULL CHECK (kind IN ('gc','fsck','backup')),
  status      TEXT    NOT NULL CHECK (status IN ('running','succeeded','failed')),
  started_by  INTEGER,
  started_at  TEXT    NOT NULL,
  finished_at TEXT,
  result_json TEXT    NOT NULL DEFAULT '{}'
);

CREATE TABLE server_meta (
  key   TEXT PRIMARY KEY,                                  -- 'server_id', 'created_at'
  value TEXT NOT NULL
) WITHOUT ROWID;
```

### 8.1. Настройки репозитория (`repos.settings_json`)
```json
{
  "lockable_patterns": ["*.uasset", "*.umap", "..."],
  "text_patterns": ["*.ini", "*.uproject", "..."],
  "enforce_readonly": true,
  "max_file_size_mb": 51200
}
```
Значения по умолчанию — константы в `pkg/core/lockpolicy`:
- `DefaultLockable`: `*.uasset *.umap *.upk *.ubulk *.uexp *.fbx *.obj *.abc *.glb *.usd *.usdc *.usdz *.max *.ma *.mb *.blend *.c4d *.skp *.rvt *.rfa *.3dm *.3ds *.dwg *.psd *.psb *.tif *.tiff *.exr *.hdr *.tga *.png *.jpg *.jpeg *.bmp *.dds *.webp *.mp4 *.mov *.avi *.mkv *.wav *.mp3 *.ogg *.flac *.zip *.7z *.rar *.pdf *.docx *.xlsx *.pptx`.
- `DefaultText`: `*.ini *.uproject *.uplugin *.cpp *.h *.hpp *.c *.cc *.inl *.cs *.py *.json *.txt *.md *.xml *.csv *.yaml *.yml *.toml *.usf *.ush *.hlsl *.bat *.cmd *.ps1 *.sh *.avcsignore *.gitignore *.editorconfig *.natvis *.udatasmith *.ies *.cube`.
- Синтаксис шаблонов — как у gitignore. Сопоставление выполняется по lower-case пути и lower-case шаблону. Шаблон без `/` сравнивается с именем файла на любой глубине.
- Если файл не подходит под `text_patterns`, его тип определяется по содержимому: в первых 8000 байтах нет `0x00`, значит текст. Используется только для diff и слияния в UI.

### 8.2. Подключение к SQLite (`internal/server/db`)
- Файл `<data_dir>/avcs.db`.
- **Пул записи**: `sql.Open("sqlite", "file:<path>?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(10000)&_txlock=immediate")`, `SetMaxOpenConns(1)`. Все изменяющие транзакции идут только через него.
- **Пул чтения**: тот же DSN без `_txlock`, но с `&mode=ro`, `SetMaxOpenConns(runtime.NumCPU()*2)`.
- Обёртка `db.WriteTx(ctx, func(tx *sql.Tx) error)` и `db.Read(ctx) *sql.DB`.
- Раз в час выполняется `PRAGMA wal_checkpoint(TRUNCATE)`, при старте — `PRAGMA optimize`.

## 9. Раскладка `data_dir` сервера

```
<data_dir>/
├── avcs.db (+ -wal, -shm)
├── tls/server.crt, tls/server.key
├── objects/<repo_uuid>/<hh>/<hh>/<64 hex>   # чанки
├── tmp/                                       # временные файлы загрузок (тот же том)
├── logs/avcs-server.log                       # ротация lumberjack: 100 МБ × 10
└── downloads/                                 # фаза 6: установщики клиента
```

Запись чанка: поток → `tmp/<uuid>` → проверка хеша → `fsync` → `os.Rename` в конечный путь (каталоги создаются через `MkdirAll`) → `INSERT OR IGNORE INTO chunks`. Если файл уже существует, rename его перезаписывает. Это безопасно: содержимое идентично. В транзакции вставки сервер проверяет, что файл чанка на месте, и вставляет строку только тогда (правило «есть строка → есть файл», §11).

## 10. Где проверяется целостность

| Момент | Кто | Что проверяется |
|---|---|---|
| Приём чанка | сервер | `BLAKE3(decode(stored)) == hash`, `len(raw) == raw_size ≤ 8 MiB` |
| Регистрация blob | сервер | все чанки существуют; сумма `raw_size` = `size`; BLAKE3 потоковой конкатенации чанков = `hash` |
| Коммит | сервер | все `new_blob` существуют в `blobs` |
| Скачивание чанка | агент | `BLAKE3(decode) == hash` |
| Сборка файла | агент | BLAKE3 собранного файла = blob; только после этого rename на место |
| `avcs-server fsck` | сервер | наличие файлов всех чанков; с `--deep` — пересчёт хешей |

## 11. Сборка мусора (GC) и fsck

GC запускается по расписанию (`gc.schedule`, по умолчанию воскресенье 03:00) или вручную. Одновременно может работать только одна задача из `gc`, `fsck` и `backup` (проверка по таблице `jobs`).

1. **Blob**: удалить строки `blobs` и `blob_chunks`, где `committed = 0` и `created_at < now − 7 дней`, если blob не упоминается ни в одном shelf (фаза 6: таблица `shelf_files`).
2. **Чанки**: выбрать `chunks`, на которые нет ссылок в `blob_chunks` и у которых `created_at < now − 24 часа`. Пакетами по 1000 штук: сначала `DELETE` строк в транзакции (оба условия проверяются в ней ещё раз), **потом** удалить файлы. Файлы удаляются в отдельной транзакции записи, пачками по 100: под блокировкой записи SQLite, общей для всех процессов, сервер проверяет, что строка чанка не появилась снова, и только тогда удаляет файл. Если между этими шагами произойдёт сбой, останется осиротевший файл. Это безвредно, `fsck --fix` его уберёт.
3. **Деревья** не удаляются: они маленькие, а история неизменяема.
4. **События** старше 7 дней удаляются. **login_attempts** — старше 30 дней. **Токены**, истёкшие более 30 дней назад, — тоже.
5. Результат (сколько удалено и сколько байт освобождено) пишется в `jobs.result_json` и `audit_log`.

24-часовое окно не закрывает гонку «клиент проверил `chunks/missing`, а GC удалил чанк»: агент может повторить неудавшийся коммит через несколько дней и сослаться на чанки, загруженные тогда. Поэтому при любом порядке событий выполняется правило «есть строка чанка → есть файл, есть `blob_chunks` → есть строка чанка», в том числе когда `gc` или `fsck --fix` запущены командой при работающем сервере:
- регистрация blob в той же транзакции, где вставляет `blob_chunks`, проверяет, что строки всех его чанков есть, иначе `CHUNK_MISSING`. Если файл чанка пропал во время подсчёта хеша, ответ тоже `CHUNK_MISSING`. Агент повторяет проверку `chunks/missing` и дозагружает чанки (см. 04 §6.3, шаг 6);
- строка `chunks` вставляется, только если файл на месте (§9). Если файл удалила задача обслуживания уже после записи, строка не вставляется, а запрос загрузки получает `503 UNAVAILABLE`; агент повторяет его (04 §8.3). Остальные чанки пакета сохраняются;
- GC и `fsck --fix` удаляют файл чанка только под блокировкой записи и только если строки нет. Вставка строки и удаление файла не могут пересечься.

`avcs-server fsck [--deep] [--fix]`: для каждой строки `chunks` проверяет наличие файла (и хеш при `--deep`). Для каждого файла в `objects/` проверяет наличие строки. Файл без строки перед отчётом проверяется ещё раз: строка могла появиться во время обхода, пока шла загрузка. При `--fix` лишние файлы удаляются по правилам GC: в транзакции записи, после ещё одной проверки строки. Отчёт выводится в stdout и `jobs`.

## 12. Шаблон `.avcsignore` для UE (константа `ignore.DefaultUETemplate`)

Записывается в корень рабочей копии при импорте проекта, если файла ещё нет. Папка `.avcs/` игнорируется всегда, независимо от файла.
```
# AVCS ignore — синтаксис как у .gitignore
# Unreal Engine: генерируемые папки
/Binaries/
/Intermediate/
/DerivedDataCache/
/Saved/
/Build/**/Intermediate/
Plugins/**/Intermediate/
# Для C++-проектов бинарники плагинов можно игнорировать; для Blueprint-only проектов НЕ игнорируйте Plugins/**/Binaries/
# IDE
/.vs/
/.vscode/
/.idea/
*.sln
*.suo
*.sdf
*.opensdf
*.VC.db
*.VC.opendb
# Системный мусор
Thumbs.db
Desktop.ini
.DS_Store
~$*
*.tmp
```
`.avcsignore` в подпапках не поддерживается: действует только файл в корне. Отслеживаемый файл, попавший под ignore, остаётся отслеживаемым, как в Git.
