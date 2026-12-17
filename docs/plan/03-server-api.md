# 03. API сервера (REST + бинарные кадры + WebSocket)

Контракт между `avcs-server` и `avcs-agent`. Go-структуры всех запросов и ответов лежат в `pkg/api` и используются обеими сторонами. Имена JSON-полей — snake_case, ровно как в этом документе.

## 1. Общие правила

- Базовый URL: `https://<host>:7443/api/v1`. HTTP/2 включается автоматически через TLS.
- Формат: `application/json; charset=utf-8`. Исключения: NDJSON (`application/x-ndjson`) и кадры (`application/vnd.avcs.frames`).
- Заголовки запроса:
  - `Authorization: Bearer avcs_<токен>` — везде, кроме `/server/info`, `/auth/login` и `/healthz`.
  - `X-AVCS-Client: avcs-agent/<semver> windows`. Если версия ниже `min_client_version`, сервер отвечает `426 CLIENT_TOO_OLD`.
  - `X-Request-ID` (необязательный). Если его нет, сервер генерирует UUID. В ответе заголовок есть всегда.
- `{repo}` в пути — имя репозитория, `{branch}` — имя ветки в URL-кодировке (Go: `r.PathValue` возвращает уже декодированное значение).
- Все `*_at` передаются в UTC, RFC 3339 с наносекундами. Хеши — 64 символа hex в нижнем регистре. Пустой хеш — `null`.
- Маршрутизация через стандартный `net/http.ServeMux` (шаблоны вида `"POST /api/v1/repos/{repo}/commits"`).
- Таймауты сервера: `ReadHeaderTimeout = 10s`, `IdleTimeout = 120s`. Общего `WriteTimeout` нет: на длинных потоках дедлайны ставятся через `http.ResponseController`.

## 2. Ошибки

Тело любой ошибки:
```json
{ "error": { "code": "LOCKED_BY_OTHER", "message": "Файл заблокирован пользователем Иван Петров", "details": { } } }
```
`message` написан по-русски и годится для показа пользователю. Клиенты ветвят логику **только по `code`**.

| code | HTTP | Когда | details |
|---|---|---|---|
| `VALIDATION_FAILED` | 400 | некорректные поля | `{"field":"…","reason":"…"}` |
| `INVALID_PATH` | 400 | путь нарушает 02 §2.1 | `{"path":"…","reason":"…"}` |
| `HASH_MISMATCH` | 400 | хеш данных не совпал | `{"hash":"…"}` |
| `CHUNK_MISSING` | 400 | у blob или в batch-download нет чанков | `{"chunks":["…"]}` |
| `BLOB_MISSING` | 400 | у коммита нет blob | `{"blobs":["…"]}` |
| `UNAUTHENTICATED` | 401 | нет токена, неверный токен, неверный логин или пароль | — |
| `TOKEN_EXPIRED` | 401 | токен истёк или отозван | — |
| `ACCOUNT_DISABLED` | 403 | пользователь отключён | — |
| `PASSWORD_CHANGE_REQUIRED` | 403 | нужно сменить пароль | — |
| `FORBIDDEN` | 403 | не хватает роли | `{"required_role":"writer"}` |
| `BRANCH_PROTECTED` | 403 | коммит в защищённую ветку без роли maintainer | — |
| `NOT_FOUND` | 404 | объект не найден или недоступен | `{"kind":"repo"}` |
| `ALREADY_EXISTS` | 409 | имя занято | `{"kind":"branch"}` |
| `OUT_OF_DATE` | 409 | конфликты коммита (02 §6) | `{"conflicts":[Conflict]}` |
| `LOCKED_BY_OTHER` | 409 | путь заблокирован другим пользователем | `{"locks":[Lock]}` |
| `NOT_AT_HEAD` | 409 | блокировка неактуальной версии | `{"items":[{"path","head_blob","head_commit"}]}` |
| `PATH_CASE_CONFLICT` | 409 | конфликт регистра вне коммита | `{"path","existing_path"}` |
| `REPO_ARCHIVED` | 409 | запись в архивный репозиторий | — |
| `JOB_RUNNING` | 409 | уже идёт GC, fsck или backup | `{"job":Job}` |
| `FILE_TOO_LARGE` | 413 | blob больше `max_file_size_mb` | `{"limit_mb":51200}` |
| `PAYLOAD_TOO_LARGE` | 413 | тело запроса больше лимита | `{"limit_bytes":…}` |
| `CLIENT_TOO_OLD` | 426 | версия клиента ниже минимальной | `{"min_client_version":"…"}` |
| `RATE_LIMITED` | 429 | слишком много попыток | заголовок `Retry-After` |
| `INTERNAL` | 500 | непредвиденная ошибка (подробности только в логе) | `{"request_id":"…"}` |
| `UNAVAILABLE` | 503 | сервер останавливается; файл чанка удалила задача обслуживания во время загрузки (02 §11). Запрос можно повторить | — |

Недоступный по правам репозиторий отдаётся как `404 NOT_FOUND`, а не `403`, чтобы не раскрывать, что он существует.

## 3. Общие объекты

```jsonc
// UserShort
{ "id": 3, "login": "ivan", "display_name": "Иван Петров" }

// User (полный — для /me и admin)
{ "id": 3, "login": "ivan", "display_name": "Иван Петров", "email": "",
  "is_admin": false, "disabled": false, "must_change_password": false,
  "created_at": "2026-12-15T10:00:00Z" }

// Repo
{ "id": 1, "name": "villa-sochi", "description": "", "default_branch": "main",
  "archived": false, "created_at": "…", "my_role": "writer",          // reader|writer|maintainer|admin
  "settings": { "lockable_patterns": [], "text_patterns": [], "enforce_readonly": true, "max_file_size_mb": 51200 },
  "stats": { "commit_count": 124, "storage_bytes": 123456789 } }      // stats только в GET /repos/{repo}

// Branch
{ "name": "main", "head_commit_id": 124, "protected": false, "is_default": true,
  "created_at": "…", "created_by": UserShort }

// Commit
{ "id": 124, "branch": "main", "parents": [123], "author": UserShort,
  "message": "Обновил материалы фасада", "created_at": "…", "change_count": 3,
  "workspace_id": "6f1c…" }

// Change
{ "path": "Content/Mat/M_Facade.uasset", "action": "modify",          // add|modify|delete
  "old_blob": "…", "new_blob": "…", "size": 1048576, "moved_from": null }

// Conflict (в OUT_OF_DATE)
{ "path": "Config/DefaultEngine.ini", "kind": "OUT_OF_DATE",          // см. 02 §6
  "head_blob": "…", "head_commit": 123, "head_author": UserShort }

// Lock
{ "path": "Content/Maps/Villa.umap", "owner": UserShort, "workspace_id": "…",
  "workspace_name": "Villa (PC-07)", "host_name": "PC-07", "branch": "main",
  "comment": "", "created_at": "…" }

// Workspace
{ "id": "6f1c…", "name": "Villa", "host_name": "PC-07", "root_path": "D:\\Projects\\Villa",
  "branch": "main", "owner": UserShort, "created_at": "…", "last_seen_at": "…" }

// Job
{ "id": 7, "kind": "gc", "status": "running", "started_by": UserShort, "started_at": "…",
  "finished_at": null, "result": {} }
```

## 4. Сервер и аутентификация

### `GET /healthz` (без авторизации)
`200 text/plain "ok"`.

### `GET /api/v1/server/info` (без авторизации)
```json
{ "product": "AVCS", "version": "1.0.0", "api_version": 1, "min_client_version": "1.0.0",
  "server_id": "uuid", "server_name": "Studio VCS", "time": "…" }
```

### `POST /api/v1/auth/login`
Запрос: `{ "login": "ivan", "password": "…", "device_name": "PC-07 / avcs-agent" }`
Ответ 200: `{ "token": "avcs_…", "expires_at": "…", "user": User }`
- Токен: `avcs_` + base64url без паддинга от 32 случайных байт (`crypto/rand`). В БД хранится `SHA-256(token)`.
- Срок жизни — `security.token_ttl_days` (90), продлевается при использовании: `expires_at = now + ttl`. В БД это обновляется не чаще раза в час на токен.
- Неверный логин и неверный пароль дают одинаковый ответ `401 UNAUTHENTICATED`. На неизвестный логин всё равно вычисляется argon2 на фиктивном хеше, чтобы время ответа не выдавало, существует ли пользователь.
- Лимит: 5 неудачных попыток на логин за 15 минут или 20 на IP за 15 минут → `429` на 15 минут от последней неудачи. Проверка лимита и запись попытки идут одной транзакцией записи, до проверки пароля; попытка считается неудачей, пока пароль не окажется верным. Поэтому параллельные запросы не проходят лимит все сразу.
- Если `must_change_password = true`, вход успешен. Но все эндпоинты, кроме `GET /me`, `POST /me/password`, `POST /auth/logout` и `GET /server/info`, отвечают `403 PASSWORD_CHANGE_REQUIRED`.

### `POST /api/v1/auth/logout` → `204` (отзывает текущий токен)
### `GET /api/v1/me` → `User`
### `POST /api/v1/me/password`
`{ "old_password": "…", "new_password": "…" }` → `204`. Пароль: от 8 до 128 символов. Сбрасывает `must_change_password` и отзывает **все остальные** токены пользователя.

## 5. Пользователи

### `GET /api/v1/users` (любой вошедший) → `{ "users": [UserShort] }` (без отключённых)

### Администрирование (только `is_admin`)
| Метод | Путь | Тело | Ответ |
|---|---|---|---|
| GET | `/api/v1/admin/users` | — | `{ "users": [User] }` |
| POST | `/api/v1/admin/users` | `{login, display_name, email, password, is_admin, must_change_password}` | `201 User` |
| PATCH | `/api/v1/admin/users/{id}` | `{display_name?, email?, is_admin?, disabled?}` | `User` |
| POST | `/api/v1/admin/users/{id}/password` | `{new_password, must_change_password}` | `204` (отзывает все токены пользователя) |

- Логин: `^[A-Za-z0-9][A-Za-z0-9._-]{1,31}$`, уникален без учёта регистра.
- Админ не может отключить себя или снять с себя права админа (`VALIDATION_FAILED`).
- При `disabled = true` отзываются все токены. Блокировки пользователя **остаются**, снять их может maintainer или админ.
- Каждое действие пишется в `audit_log`.

## 6. Репозитории и участники

| Метод | Путь | Роль | Тело | Ответ |
|---|---|---|---|---|
| GET | `/api/v1/repos` | любой | — | `{ "repos": [Repo] }` (где пользователь участник; админ видит все) |
| POST | `/api/v1/repos` | admin | `{name, description, default_branch?, settings?}` | `201 Repo` |
| GET | `/api/v1/repos/{repo}` | reader | — | `Repo` со `stats` |
| PATCH | `/api/v1/repos/{repo}` | maintainer (`default_branch` — admin) | `{description?, default_branch?, settings?}` | `Repo`, событие `repo.updated` |
| POST | `/api/v1/repos/{repo}/archive` | admin | `{archived: bool}` | `Repo` |
| DELETE | `/api/v1/repos/{repo}?confirm=<name>` | admin | — | `204` |
| GET | `/api/v1/repos/{repo}/members` | maintainer | — | `{ "members": [{ "user": UserShort, "role": "writer" }] }` |
| PUT | `/api/v1/repos/{repo}/members/{user_id}` | maintainer | `{role}` | `204`, событие `repo.access_changed` |
| DELETE | `/api/v1/repos/{repo}/members/{user_id}` | maintainer | — | `204`, событие `repo.access_changed` |

Создание репозитория (одна транзакция плюс файловая система):
1. Проверить имя `^[a-z0-9][a-z0-9._-]{0,63}$` и его уникальность.
2. Сгенерировать `uuid`, создать каталог `objects/<uuid>/`.
3. `INSERT repos` (`settings` по умолчанию из 02 §8.1, если не переданы), сохранить пустое дерево `[]`, `INSERT branches(name=default_branch, head=0)`, `INSERT commits(id=0, …)`.
4. Записать `audit_log`.

Удаление: параметр `confirm` должен совпадать с именем. В транзакции удаляются строки репозитория из всех таблиц (`commits`, `commit_changes`, `trees`, `chunks`, `blobs`, `blob_chunks`, `locks`, `workspaces`, `branches`, `repo_members`, `events`, затем `repos`), после чего в фоне выполняется `os.RemoveAll(objects/<uuid>)`.

Архивный репозиторий доступен только на чтение: коммиты, блокировки и ветки отвечают `409 REPO_ARCHIVED`.

## 7. Ветки

| Метод | Путь | Роль | Тело | Ответ |
|---|---|---|---|---|
| GET | `/api/v1/repos/{repo}/branches` | reader | — | `{ "branches": [Branch] }` |
| POST | `/api/v1/repos/{repo}/branches` | writer | `{name, from_commit_id}` | `201 Branch`, событие `branch.created` |
| PATCH | `/api/v1/repos/{repo}/branches/{branch}` | maintainer | `{protected}` | `Branch` |
| DELETE | `/api/v1/repos/{repo}/branches/{branch}` | maintainer | — | `204` (нельзя удалить ветку по умолчанию), событие `branch.deleted` |

Удаление мягкое (`deleted_at`): коммиты ветки сохраняются, имя освобождается.

## 8. Рабочие копии

| Метод | Путь | Роль | Тело | Ответ |
|---|---|---|---|---|
| POST | `/api/v1/repos/{repo}/workspaces` | reader | `{id, name, host_name, root_path, branch}` | `201 Workspace`. Идемпотентно по `id`: повторная регистрация того же пользователя обновляет поля и отвечает `200` |
| GET | `/api/v1/repos/{repo}/workspaces[?all=1]` | reader (`all` — maintainer) | — | `{ "workspaces": [Workspace] }` |
| PATCH | `/api/v1/repos/{repo}/workspaces/{id}` | владелец | `{name?, branch?}` | `Workspace` |
| DELETE | `/api/v1/repos/{repo}/workspaces/{id}` | владелец или admin | — | `204` (мягкое удаление, блокировки остаются) |

`last_seen_at` обновляется при регистрации, PATCH, коммите и подключении WebSocket с заголовком `X-AVCS-Workspaces: id1,id2`.

## 9. Чанки и blob

### `POST /api/v1/repos/{repo}/chunks/missing` (writer)
`{ "hashes": ["…"] }` (не более 10 000) → `{ "missing": ["…"] }`, порядок как во входе.

### `PUT /api/v1/repos/{repo}/chunks/{hash}` (writer)
Заголовки: `Content-Type: application/octet-stream`, `X-AVCS-Compression: 0|1`, `X-AVCS-Raw-Size: <n>`. Тело — stored-байты, не больше 9 MiB (`http.MaxBytesReader`).
Сервер проверяет `raw_size ≤ 8 MiB`, распаковывает, сверяет длину и хеш, записывает (02 §9).
Ответ: `201 {"hash":"…","created":true}` или `200 {"hash":"…","created":false}`, если чанк уже был. Если файл чанка удалила задача обслуживания до вставки строки — `503 UNAVAILABLE` (02 §11).

### `POST /api/v1/repos/{repo}/chunks/batch-upload` (writer)
`Content-Type: application/vnd.avcs.frames`, тело — последовательность кадров (§13), не больше 64 MiB. Кадры обрабатываются потоково, строки `chunks` вставляются одной транзакцией в конце.
Ответ: `200 {"created": 12, "existed": 3}`. Если хеш хотя бы одного кадра не совпал → `400 HASH_MISMATCH`. Уже записанные кадры остаются: операция идемпотентна. Если файл какого-то чанка удалила задача обслуживания до вставки строк → `503 UNAVAILABLE`, строки остальных чанков вставлены (02 §11).

### `GET /api/v1/repos/{repo}/chunks/{hash}` (reader)
Тело — stored-байты. Заголовки: `X-AVCS-Compression`, `X-AVCS-Raw-Size`, `Content-Length`, `ETag: "<hash>"`, `Cache-Control: private, max-age=31536000, immutable`.

### `POST /api/v1/repos/{repo}/chunks/batch-download` (reader)
`{ "hashes": ["…"] }`: не более 4096 штук, сумма `stored_size` не больше 128 MiB, иначе `413`. Сначала сервер проверяет существование всех чанков (иначе `400 CHUNK_MISSING`), затем отдаёт кадры в порядке запроса. `Content-Type: application/vnd.avcs.frames`.

### `POST /api/v1/repos/{repo}/blobs/missing` (writer)
`{ "hashes": ["…"] }` (не более 10 000) → `{ "missing": ["…"] }`.

### `POST /api/v1/repos/{repo}/blobs` (writer)
```json
{ "blobs": [ { "hash": "…", "size": 3221225472,
               "chunks": [ { "h": "…", "s": 1048576 }, { "h": "…", "s": 734003 } ] } ] }
```
Ограничения: не больше 1000 blob и 200 000 ссылок на чанки в запросе. Blob обрабатываются по очереди. Для каждого: если уже существует → `existed`. Иначе проверяются наличие чанков, `Σs == size`, `size ≤ max_file_size_mb` и потоковый BLAKE3 по распакованным чанкам; затем одной транзакцией вставляются `blobs` и `blob_chunks`, и в ней же проверяется, что строки всех чанков ещё есть (иначе `CHUNK_MISSING`, 02 §11).
Ответ: `200 {"created": ["…"], "existed": ["…"]}`. Ошибки: `CHUNK_MISSING`, `HASH_MISMATCH`, `FILE_TOO_LARGE`.

### `POST /api/v1/repos/{repo}/blobs/manifests` (reader)
`{ "hashes": ["…"] }` (не более 1000) →
```json
{ "manifests": [ { "hash": "…", "size": 123, "chunks": [ { "h": "…", "s": 1048576, "z": 524288, "c": 1 } ] } ] }
```
`s` — несжатый размер, `z` — stored-размер, `c` — код сжатия. Если blob не найден → `400 BLOB_MISSING`.

## 10. Коммиты, снимки, diff

### `POST /api/v1/repos/{repo}/commits` (writer; для защищённой ветки — maintainer)
```json
{
  "request_id": "3d1e0c0e-…",            // UUID, обязателен
  "branch": "main",
  "workspace_id": "6f1c…",
  "message": "Обновил материалы фасада",
  "release_locks": true,                  // снять блокировки автора на закоммиченных путях
  "keep_locks": [],                       // пути-исключения
  "changes": [
    { "path": "Content/Maps/Villa.umap",  "action": "modify", "base_blob": "…", "new_blob": "…", "size": 734003200 },
    { "path": "Content/Props/Chair.uasset","action": "add",    "base_blob": null, "new_blob": "…", "size": 2048000 },
    { "path": "Content/Old/Lamp.uasset",  "action": "delete", "base_blob": "…" },
    { "path": "Content/New/Lamp.uasset",  "action": "add",    "base_blob": null, "new_blob": "…", "size": 1000, "moved_from": "Content/Old/Lamp.uasset" }
  ]
}
```
Ограничения: от 1 до 200 000 изменений, сообщение от 1 до 10 000 символов, тело не больше 64 MiB.

Порядок обработки (весь путь — под мьютексом `repo_id` в памяти процесса и внутри одной `WriteTx`):
1. **Идемпотентность**: если `(repo_id, request_id)` уже есть → вернуть `200` с этим коммитом и `released_locks: []`.
2. Валидация путей и полей. Для `add` и `modify` обязательны `new_blob` и `size`, для `modify` и `delete` — `base_blob`, для `add` значение `base_blob` равно `null`.
3. Все `new_blob` должны существовать в `blobs` → иначе `400 BLOB_MISSING`.
4. Ветка существует, репозиторий не архивный, защита ветки соблюдена.
5. **Блокировки**: если какой-то `path_key` из изменений заблокирован **другим** пользователем → `409 LOCKED_BY_OTHER` со всеми такими блокировками.
6. **Дерево**: применить изменения к корню головы ветки (02 §6) с `N = repos.next_commit_id`. Если есть конфликты → `409 OUT_OF_DATE`.
7. `INSERT commits` (`first_parent_id` = старая голова), `INSERT commit_changes` (по строке на изменение; для `add`/`modify` в `old_blob` пишется фактический прежний blob головы), `UPDATE blobs SET committed=1`, `UPDATE branches SET head_commit_id=N`, `UPDATE repos SET next_commit_id=N+1`.
8. Если `release_locks`: `DELETE FROM locks WHERE repo_id=? AND user_id=<автор> AND path_key IN (<пути коммита> минус keep_locks)` → список `released_locks`.
9. `INSERT events`: `commit.created` и, если что-то снято, `locks.released`. После `COMMIT` транзакции события публикуются в hub.

Ответ `201`:
```json
{ "commit": Commit, "released_locks": ["Content/Maps/Villa.umap"] }
```

### `GET /api/v1/repos/{repo}/commits?branch=&before=&limit=&path=` (reader)
- `branch` по умолчанию — ветка по умолчанию. Обход идёт по цепочке **первых родителей** от головы ветки (рекурсивный CTE по `first_parent_id`).
- `before=<id>`: начать с первого родителя коммита `<id>`. Этот коммит должен лежать в цепочке, иначе `400 VALIDATION_FAILED`.
- `limit`: по умолчанию 50, максимум 500.
- `path`: оставить только коммиты, где путь менялся (`commit_changes` по `path_key`). У каждого элемента появляется поле `path_change: Change`.
- Ответ: `{ "commits": [Commit], "next_before": 101 }`. Если коммитов больше нет, `next_before` равен `null`.

### `GET /api/v1/repos/{repo}/commits/{id}` (reader) → `Commit`
### `GET /api/v1/repos/{repo}/commits/{id}/changes?offset=0&limit=1000` (reader)
`limit` не больше 5000 → `{ "changes": [Change], "total": 51234 }`. Сортировка по `path_key`.

### `GET /api/v1/repos/{repo}/snapshot?commit=<id>&prefix=<dir>` (reader) — NDJSON
Первая строка: `{"commit_id":124,"root_tree":"…"}`. Далее по строке на файл: `{"p":"Content/A.uasset","b":"…","s":123,"c":120}`. Порядок — обход в глубину (02 §7). `prefix` (необязательный) ограничивает вывод поддеревом. Ответ отдаётся потоком с `Flush` каждые 1000 строк.

### `GET /api/v1/repos/{repo}/diff?from=<id>&to=<id>&prefix=<dir>` (reader) — NDJSON
Первая строка: `{"from":100,"to":124}`. Далее: `{"p":"…","a":"add|modify|delete","ob":"…|null","nb":"…|null","s":123,"c":124}`. `c` — коммит появления новой версии (для `delete` равен 0). Допустимо и `from > to`.

### `GET /api/v1/repos/{repo}/tree?commit=<id>&path=<dir>` (reader)
Одна папка: `{ "entries": [ { "name":"Maps", "type":"dir", "size": 123 }, { "name":"A.uasset", "type":"file", "blob":"…", "size":1, "commit":120 } ] }`.

## 11. Блокировки

### `GET /api/v1/repos/{repo}/locks?prefix=&user=<login>` (reader) → `{ "locks": [Lock] }`

### `POST /api/v1/repos/{repo}/locks` (writer)
```json
{ "workspace_id": "…", "branch": "main", "comment": "",
  "items": [ { "path": "Content/Maps/Villa.umap", "base_blob": "…" } ] }
```
Всё или ничего (одна `WriteTx`), не больше 10 000 элементов.
1. По каждому пути: если есть блокировка **другого** пользователя → копить для `409 LOCKED_BY_OTHER`.
2. Найти запись пути в голове ветки `branch`. Если `head_blob ≠ base_blob` (с учётом `null`, когда файла ещё нет) → копить для `409 NOT_AT_HEAD`.
3. Если ошибок нет: `INSERT OR REPLACE` (повторная блокировка своего пути обновляет `workspace_id`).
4. Событие `locks.acquired`. Ответ `200 { "locks": [Lock] }`.

Если есть и `LOCKED_BY_OTHER`, и `NOT_AT_HEAD`, возвращается `LOCKED_BY_OTHER`.

### `POST /api/v1/repos/{repo}/locks/release` (writer; `force` — maintainer)
`{ "paths": ["…"], "force": false }` → `200 { "released": ["…"], "not_owned": ["…"] }`.
При `force = true` снимаются и чужие блокировки: в событии `locks.released` появляется `forced_by`, в `audit_log` — запись `lock.force_release`.

## 12. Администрирование

| Метод | Путь | Ответ |
|---|---|---|
| GET | `/api/v1/admin/status` | `{version, uptime_sec, data_dir, db_size_bytes, objects_bytes, disk_free_bytes, disk_total_bytes, users, repos:[{name, commit_count, storage_bytes, locks}], jobs_running:[Job], backup_enabled}` (`backup_enabled` — задан ли `backup.dest`) |
| GET | `/api/v1/admin/audit?before=&limit=100` | `{ "entries": [{id, user: UserShort?, action, target, details, ip, created_at}], "next_before": … }` |
| POST | `/api/v1/admin/jobs` | `{kind: "gc"|"fsck"|"backup"}` → `202 Job` (`backup` возможен, только если задан `backup.dest`) |
| GET | `/api/v1/admin/jobs?limit=20` | `{ "jobs": [Job] }` |
| GET | `/api/v1/admin/jobs/{id}` | `Job` |

## 13. Бинарный формат кадров (`pkg/core/frames`)

```
Frame  = Hash[32 байта] | Compression[1 байт: 0|1] | RawSize[uint32 LE] | StoredSize[uint32 LE] | Data[StoredSize байт]
Stream = Frame* (без заголовка, до EOF)
```
- `RawSize ≤ 8 MiB`, `StoredSize ≤ RawSize + 64 KiB`.
- `frames.Writer` (метод `WriteFrame(h, code, raw, stored)`) и `frames.Reader` (метод `Next() (Frame, error)`, возвращает `io.EOF` ровно на границе кадра, обрыв посередине → `io.ErrUnexpectedEOF`).

## 14. События (WebSocket)

`GET /api/v1/events?since=<event_id>` с `Upgrade: websocket` (`github.com/coder/websocket`), авторизация заголовком `Authorization`. Необязательный заголовок `X-AVCS-Workspaces: <id>,<id>` обновляет `last_seen_at`.

Сервер → клиент, текстовые JSON-сообщения:
```json
{ "type": "hello", "last_id": 98765 }
{ "id": 98766, "type": "commit.created", "repo": "villa-sochi", "at": "…", "data": { … } }
{ "type": "resync_required" }
```
1. Первым приходит `hello`.
2. Если передан `since` и `since ≥ min(id) − 1` среди хранимых событий, сервер досылает все события с `id > since`, затем переходит в live-режим. Если `since` слишком старый, приходит `resync_required` (клиент полностью перечитывает состояние), а затем live.
3. Клиент получает только события репозиториев, к которым у него есть доступ. Серверные события без `repo` получают все.
4. Ping каждые 30 секунд (`conn.Ping`). Если ответа нет 60 секунд, соединение закрывается.
5. Hub в памяти: подписчик получает канал на 1024 события. Если канал переполнен, соединение закрывается с кодом 1013, и клиент переподключается с `since`.
6. Доступ проверяется и после подключения. Когда hub доставил `user.updated`, соединения этого пользователя, который теперь отключён или у которого изменился флаг администратора, закрываются сразу с кодом 1013 (само событие и всё, что было до него, пользователь получает). При каждом ping токен проверяется заново: отозванный или истёкший токен и отключённый пользователь закрывают соединение кодом 1008 с кодом ошибки в причине, изменённый флаг администратора — кодом 1013. Клиент переподключается, и сервер проверяет токен при подключении.

Типы и `data`:
| type | data |
|---|---|
| `commit.created` | `{branch, commit_id, author: UserShort, message, change_count}` |
| `branch.created` | `{branch, head_commit_id, created_by: UserShort}` |
| `branch.deleted` | `{branch}` |
| `locks.acquired` | `{owner: UserShort, workspace_id, host_name, paths: []}` |
| `locks.released` | `{owner: UserShort, paths: [], forced_by: UserShort?}` |
| `repo.updated` | `{}` (клиент перечитывает Repo) |
| `repo.access_changed` | `{user_id}` |
| `user.updated` | `{user_id}` (без repo, только этому пользователю и админам) |

## 15. Матрица прав

| Действие | reader | writer | maintainer | admin |
|---|:-:|:-:|:-:|:-:|
| Читать репозиторий, историю, скачивать | ✔ | ✔ | ✔ | ✔ |
| Регистрировать рабочую копию | ✔ | ✔ | ✔ | ✔ |
| Загружать чанки и blob, коммитить в незащищённую ветку | | ✔ | ✔ | ✔ |
| Брать и снимать свои блокировки | | ✔ | ✔ | ✔ |
| Создавать ветки | | ✔ | ✔ | ✔ |
| Коммитить в защищённую ветку, защищать и удалять ветки | | | ✔ | ✔ |
| Принудительно снимать чужие блокировки | | | ✔ | ✔ |
| Менять настройки репозитория и участников | | | ✔ | ✔ |
| Создавать, архивировать, удалять репозитории, менять `default_branch` | | | | ✔ |
| Пользователи, статус сервера, аудит, задачи | | | | ✔ |

Админ неявно имеет роль maintainer во всех репозиториях. Проверка прав — единая функция `authz.Require(ctx, repo, role)`.

## 16. Ограничения (конфигурируемые, значения по умолчанию)

| Параметр | Значение |
|---|---|
| JSON-тело | 64 MiB |
| PUT чанка | 9 MiB |
| batch-upload | 64 MiB |
| batch-download | 4096 хешей и 128 MiB |
| Одновременных загрузок чанков на сервер | 64 (семафор) |
| Изменений в коммите | 200 000 |
| Элементов в блокировке | 10 000 |
