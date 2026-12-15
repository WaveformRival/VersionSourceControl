-- AVCS server schema, version 1. Copied from docs/plan/02-storage-model.md §8.
-- Do not edit: a change of the schema is a new migration file.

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
