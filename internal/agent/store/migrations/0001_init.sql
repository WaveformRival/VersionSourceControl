CREATE TABLE servers (
  url           TEXT PRIMARY KEY,
  server_id     TEXT NOT NULL DEFAULT '',
  name          TEXT NOT NULL DEFAULT '',
  login         TEXT NOT NULL DEFAULT '',
  user_json     TEXT NOT NULL DEFAULT '{}',
  cert_pin      TEXT NOT NULL DEFAULT '',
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
