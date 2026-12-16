-- state.db of a working copy (docs/plan/04-agent.md §2.2).
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE files (
  path_key    TEXT PRIMARY KEY,
  path        TEXT NOT NULL,
  have_blob   BLOB,
  have_size   INTEGER,
  have_commit INTEGER,
  disk_size   INTEGER,
  disk_mtime  INTEGER,
  disk_blob   BLOB,
  excluded    INTEGER NOT NULL DEFAULT 0,
  conflict    TEXT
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
  data       TEXT NOT NULL,
  created_at TEXT NOT NULL
);
INSERT INTO meta (key, value) VALUES ('schema_version', '1'), ('head_commit', '');
