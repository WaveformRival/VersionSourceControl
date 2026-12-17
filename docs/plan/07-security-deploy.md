# 07. Безопасность, конфигурация, развёртывание, бэкапы, установщики

## 1. Безопасность

### 1.1. Модель угроз
| Угроза | Защита |
|---|---|
| Перехват трафика в LAN или VPN | TLS 1.2+ всегда (режим `none` только для тестов). Самоподписанный сертификат с подтверждением отпечатка при первом подключении (TOFU) и пиннингом |
| Подбор пароля | argon2id, лимит попыток (03 §4), одинаковые ответы для неизвестного логина и неверного пароля |
| Кража токена с ПК | Токен лежит в Windows Credential Manager (защищён DPAPI пользователя), на сервере хранится только SHA-256. Срок жизни 90 дней, отзыв при смене пароля |
| Пользователь с ролью reader пытается писать | Проверка роли на каждом эндпоинте (`authz.Require`). Недоступные репозитории отдаются как 404 |
| Чужой процесс на ПК обращается к агенту | DACL на pipe разрешает доступ только SID текущего пользователя |
| Обход каталогов (path traversal) через пути | Валидация 02 §2.1. Пути к чанкам строятся только из hex-хеша и UUID репозитория из БД |
| Порча данных | Хеши проверяются на каждом шаге (02 §10), запись атомарная, есть бэкап и fsck |
| Секреты в логах | Пароли, токены и содержимое файлов не логируются. Тест `TestNoSecretsInLogs` прогоняет вход и коммит и ищет токен в буфере лога |

### 1.2. Пароли
argon2id: `time=3`, `memory=64 MiB` (65536 KiB), `threads=4`, `keyLen=32`, соль 16 байт из `crypto/rand`. Хранится PHC-строкой: `$argon2id$v=19$m=65536,t=3,p=4$<соль base64 RawStd>$<хеш base64 RawStd>`. Сравнение через `subtle.ConstantTimeCompare`. Пароль — от 8 до 128 символов.

### 1.3. Токены
Формат и жизненный цикл — 03 §4. Отзыв: logout, смена или сброс пароля, отключение пользователя. Проверка — поиск по `token_hash`, затем `revoked_at IS NULL AND expires_at > now`, пользователь не отключён.

### 1.4. Журнал аудита (`audit_log.action`)
`user.login_failed`, `user.create`, `user.update`, `user.password_reset`, `user.password_change`, `repo.create`, `repo.update`, `repo.archive`, `repo.delete`, `member.set`, `member.remove`, `branch.create`, `branch.delete`, `branch.protect`, `lock.force_release`, `job.start`, `server.start`. Успешные входы в аудит не пишутся (только в лог `info`).

### 1.5. Проверка зависимостей
`govulncheck ./...` в `task lint`. `npm audit --omit=dev` для фронтенда — как предупреждение.

## 2. Конфигурация сервера (`avcs-server.toml`)

По умолчанию файл ищется рядом с исполняемым файлом, иначе путь задаётся флагом `--config`. Все ключи с значениями по умолчанию:
```toml
[server]
listen             = "0.0.0.0:7443"
public_url         = "https://vcs.studio.local:7443"   # адрес, который вводят пользователи
name               = "Studio VCS"
min_client_version = "1.0.0"

[tls]
mode       = "self-signed"     # self-signed | files | none (none — только для тестов)
cert_file  = ""                # для mode = files (PEM)
key_file   = ""
extra_sans = []                # доп. имена и IP для самоподписанного сертификата

[storage]
data_dir = "C:/AVCSData"

[limits]
max_json_body_mb              = 64
max_concurrent_chunk_uploads  = 64

[security]
token_ttl_days             = 90
login_max_failures         = 5
login_lockout_minutes      = 15
login_max_failures_per_ip  = 20

[gc]
schedule = "0 3 * * 0"         # cron: мин час день месяц день_недели; "" — выключено

[backup]
dest     = ""                  # каталог для резервных копий; "" — выключено
schedule = ""                  # cron
keep     = 14                  # сколько снимков БД хранить

[events]
retention_days = 7

[log]
level = "info"                 # debug | info | warn | error
```
- Разбор через `github.com/BurntSushi/toml`. Неизвестные ключи — ошибка запуска с понятным сообщением.
- Расписания разбираются `github.com/robfig/cron/v3` (стандартный 5-польный формат).
- Самоподписанный сертификат (`tls.mode = self-signed`): ECDSA P-256, 10 лет. В SAN входят хост из `public_url`, `os.Hostname()`, `localhost`, `127.0.0.1` и `extra_sans`. Файлы `data_dir/tls/server.crt` и `server.key` генерируются при `init`, если их нет. Отпечаток (`SHA-256` DER, hex в верхнем регистре, пары через `:`) печатается при `init`, при `cert-info` и в лог при каждом старте.

## 3. Команды `avcs-server`

| Команда | Действие |
|---|---|
| `avcs-server run [--config]` | Запуск в консоли |
| `avcs-server init --admin-login admin [--admin-password …] [--config]` | Создать `data_dir`, БД, TLS и администратора. Если пароль не задан, сгенерировать 16 символов и напечатать (`must_change_password=1`). Напечатать отпечаток сертификата. Повторный запуск при существующей БД — ошибка |
| `avcs-server install --config <абсолютный путь>` | Установить службу (Windows: `AVCSServer` / «AVCS Server», автозапуск; Linux: systemd unit `avcs-server.service`). В Windows дополнительно добавить правило брандмауэра `netsh advfirewall firewall add rule name="AVCS Server" dir=in action=allow protocol=TCP localport=<порт>` |
| `avcs-server uninstall` / `start` / `stop` | Управление службой (`kardianos/service`) |
| `avcs-server backup [--dest]` | Резервная копия (§5) |
| `avcs-server fsck [--deep] [--fix]` | Проверка целостности (02 §11) |
| `avcs-server gc` | Сборка мусора (02 §11) |
| `avcs-server cert-info` | Отпечаток, SAN, срок действия |
| `avcs-server reset-password --login <login>` | Новый случайный пароль и `must_change_password=1` (работает и при запущенном сервере: WAL) |
| `avcs-server version` | Версия |

Код возврата: 0 — успех, 1 — ошибка (сообщение в stderr по-русски).

## 4. Установка сервера

### 4.1. Windows Server
1. Распаковать `avcs-server-<ver>-windows-amd64.zip` в `C:\AVCS\`.
2. Отредактировать `C:\AVCS\avcs-server.toml` (`public_url`, `data_dir`, `backup.dest`).
3. В консоли администратора: `avcs-server init --admin-login admin`, затем записать пароль и отпечаток.
4. `avcs-server install --config C:\AVCS\avcs-server.toml`, затем `avcs-server start`.
5. Проверка: `https://<host>:7443/healthz` отвечает `ok`.

### 4.2. Linux
- Бинарник в `/opt/avcs/`, конфиг в `/etc/avcs/avcs-server.toml`, данные в `/var/lib/avcs/`, пользователь `avcs`. Команда `install` создаёт systemd unit.
- **Docker**: `deploy/docker/Dockerfile`. Сборка многоступенчатая: `golang:1.27` (`CGO_ENABLED=0`) → `gcr.io/distroless/static:nonroot`. Том `/data`, порт `7443`, `ENTRYPOINT ["/avcs-server"]`, `CMD ["run","--config","/data/avcs-server.toml"]`. `deploy/docker-compose.yml` описывает один сервис с томом и `restart: unless-stopped`. Первичная инициализация: `docker compose run --rm avcs init --admin-login admin --config /data/avcs-server.toml`.

### 4.3. Рекомендации по железу
| Команда | CPU | RAM | Диск БД | Диск объектов | Сеть |
|---|---|---|---|---|---|
| до 10 человек, до 500 ГБ | 4 ядра | 8 ГБ | SSD 50 ГБ | HDD/RAID 2 ТБ | 1 Гбит |
| до 50 человек, до 2 ТБ | 8 ядер | 16 ГБ | NVMe 200 ГБ | RAID 6–8 ТБ | 10 Гбит до коммутатора |

Объём под объекты ≈ размер проекта × 2–3 (история). Антивирус на сервере должен исключать `data_dir`.

## 5. Резервное копирование и восстановление

Алгоритм `backup` (CLI, расписание или задача из API), одновременно только одна задача (таблица `jobs`):
1. `VACUUM INTO '<dest>/db/avcs-<YYYYMMDD-HHMMSS>.db'` — согласованный снимок БД без остановки сервера.
2. Скопировать `data_dir/tls/` в `<dest>/tls/`.
3. **После** снимка БД скопировать объекты: обойти `data_dir/objects/` и каждый файл, которого нет в `<dest>/objects/<тот же относительный путь>`, скопировать через временный файл и rename. Чанки неизменяемы, поэтому копирование инкрементальное. Порядок «сначала БД, потом объекты» гарантирует, что у каждого чанка, упомянутого в снимке, есть файл: чанк пишется на диск раньше, чем строка о нём попадает в БД.
4. Записать `<dest>/db/avcs-<ts>.json`: `{server_version, created_at, db_file, objects_copied, bytes_copied, duration_sec}`.
5. Оставить последние `keep` снимков БД. Объекты в `<dest>` не удаляются (лишние файлы безвредны).

Восстановление (вручную, описано в `docs/user/admin-guide.md`):
1. `avcs-server stop`.
2. Скопировать выбранный `avcs-<ts>.db` в `data_dir/avcs.db` и удалить `avcs.db-wal` и `avcs.db-shm`.
3. `robocopy <dest>\objects <data_dir>\objects /E` и скопировать `tls`.
4. `avcs-server fsck`, затем `avcs-server start`.
5. Предупредить пользователей: коммиты после времени снимка потеряны. Агенты, у которых `meta.head_commit` больше головы на сервере, должны выполнить пересинхронизацию. Агент определяет это сам: если `head_id < meta.head_commit`, он полностью перечитывает snapshot.

## 6. Установщик клиента (Inno Setup, `installer/client/avcs-client.iss`)

- `PrivilegesRequired=lowest`, установка для пользователя в `{localappdata}\Programs\AVCS`.
- Состав:
  - `avcs-agent.exe`, `avcs-desktop.exe`;
  - `ueplugin\UE_5.5|5.6|5.7|5.8\AVCSSourceControl\…` (результат BuildPlugin);
  - `docs\user-guide.pdf` (PDF-экспорт `docs/user/user-guide.md`), `LICENSE.txt`, `ThirdPartyNotices.txt`.
- Реестр: `HKCU\Software\AVCS` → `InstallDir`, `Version`. `HKCU\...\Run` → `AVCSAgent` (флажок «Запускать при входе», по умолчанию включён). Свой выбор установщик также пишет в `HKCU\Software\AVCS\Autostart` (DWORD 0/1), иначе агент вернул бы автозапуск по настройке по умолчанию (04 §1); при обновлении флажок берётся из того, есть ли значение в `Run`.
- Ярлык «AVCS Desktop» в меню «Пуск», ярлык на рабочем столе — по флажку.
- **WebView2**: проверить ключ `pv` в `HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}` или `HKCU\Software\Microsoft\EdgeUpdate\Clients\{…}`. Если его нет, запустить вложенный `MicrosoftEdgeWebview2Setup.exe /silent /install`.
- Перед установкой или обновлением выполнить `avcs-agent.exe --shutdown` (подключается к pipe, вызывает `agent.shutdown`, ждёт выхода процесса до 15 секунд) и закрыть `avcs-desktop.exe`.
- После установки: запустить агент и, по флажку, Desktop.
- Удаление: `--shutdown`, удалить ключи `Run` и `HKCU\Software\AVCS`, удалить `InstallDir`. Данные в `%LOCALAPPDATA%\AVCS` и рабочие копии **не удаляются**.
- Подпись кода: если заказчик предоставит сертификат, `signtool sign /fd SHA256 /tr <timestamp> …` для всех exe и установщика. Без подписи появляется предупреждение SmartScreen (написано в руководстве).

Флаги `avcs-agent.exe`: без флагов — запуск агента; `--version` — напечатать версию; `--shutdown` — остановить запущенный агент.

## 7. Поставка сервера
- `avcs-server-<ver>-windows-amd64.zip`: `avcs-server.exe`, `avcs-server.example.toml`, `admin-guide.pdf`.
- `avcs-server-<ver>-linux-amd64.tar.gz`: то же для Linux.
- Docker-образ `avcs-server:<ver>` (собирается `task build:docker`).

## 8. Логи
| Компонент | Путь | Ротация |
|---|---|---|
| Сервер | `<data_dir>/logs/avcs-server.log` (+ stdout при `run`) | 100 МБ × 10 |
| Агент | `%LOCALAPPDATA%\AVCS\logs\agent.log` | 20 МБ × 5 |
| Desktop | `%LOCALAPPDATA%\AVCS\logs\desktop.log` | 10 МБ × 3 |
| Плагин | `Saved/Logs/<Project>.log`, категория `LogAVCSSourceControl` | средствами UE |

## 9. Совместимость версий
- Сервер отклоняет клиентов ниже `min_client_version` (`426`). Desktop показывает: «Версия клиента устарела, установите версию X».
- Агент и Desktop ставятся одним установщиком, поэтому их версии совпадают.
- Плагин проверяет `agent.hello.protocol == 1`. Если не совпадает: «Версия плагина не совпадает с AVCS. Переустановите плагин из AVCS Desktop».
- Изменения API только добавляют поля. Удаление или переименование поля требует `api_version: 2` и нового префикса `/api/v2`.
