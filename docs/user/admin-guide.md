# Руководство администратора AVCS Server

Подробные требования: `docs/plan/07-security-deploy.md`.

## Установка на Windows Server
1. Распакуйте `avcs-server-<версия>-windows-amd64.zip` в `C:\AVCS\`.
2. Отредактируйте `C:\AVCS\avcs-server.toml` (образец: `avcs-server.example.toml`): `public_url`, `data_dir`, `backup.dest`.
3. В консоли администратора выполните `avcs-server init --admin-login admin --config C:\AVCS\avcs-server.toml`. Запишите пароль (он временный и показан один раз) и отпечаток сертификата: пользователи сверяют его при первом подключении.
4. `avcs-server install --config C:\AVCS\avcs-server.toml`, затем `avcs-server start`. Команда `install` добавляет правило брандмауэра «AVCS Server» для порта из `server.listen`.
5. Откройте `https://<сервер>:7443/healthz`: должно ответить `ok`.

Служба называется `AVCSServer` и запускается автоматически при старте Windows. Лог — `<data_dir>\logs\avcs-server.log` (100 МБ × 10 файлов). Антивирус должен исключать `data_dir`.

## Docker
```
docker compose -f deploy/docker-compose.yml run --rm avcs init --admin-login admin --config /data/avcs-server.toml
docker compose -f deploy/docker-compose.yml up -d
```
Данные лежат в томе `avcs-data` (`/data`). Измените `public_url` в `/data/avcs-server.toml` на адрес, который вводят пользователи.

## Резервное копирование
Задайте `backup.dest` (каталог вне `data_dir`, лучше на другом диске) и, при желании, `backup.schedule` (cron, например `0 2 * * *`). Копию можно сделать вручную, не останавливая сервер:
```
avcs-server backup [--dest D:\Backup] --config C:\AVCS\avcs-server.toml
```
или кнопкой в API (`POST /api/v1/admin/jobs`, `{"kind":"backup"}`). В каталоге копии:
- `db\avcs-<дата>-<время>.db` — согласованный снимок базы и `.json` с описанием; хранятся последние `backup.keep` снимков;
- `objects\` — все чанки; повторные копии докопируют только новые файлы;
- `tls\` — сертификат и ключ.

## Восстановление
1. `avcs-server stop`.
2. Скопируйте выбранный `avcs-<дата>-<время>.db` в `<data_dir>\avcs.db`, удалите `avcs.db-wal` и `avcs.db-shm`.
3. `robocopy <dest>\objects <data_dir>\objects /E`, затем скопируйте `<dest>\tls` в `<data_dir>\tls`.
4. `avcs-server fsck`, затем `avcs-server start`.
5. Предупредите пользователей: коммиты после времени снимка потеряны. Агент, у которого последний коммит новее головы на сервере, сам полностью перечитает состояние.

## Обслуживание
- `avcs-server gc` — сборка мусора (по умолчанию по воскресеньям в 03:00).
- `avcs-server fsck [--deep] [--fix]` — проверка целостности; `--deep` перечитывает и хеширует все чанки.
- `avcs-server reset-password --login <логин>` — новый временный пароль.
- `avcs-server cert-info` — отпечаток и срок действия сертификата.
