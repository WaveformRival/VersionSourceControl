// Package migrations holds the SQL migrations of the server database
// (docs/plan/02-storage-model.md §8). A migration is a file NNNN_name.sql.
// The files are only ever added: a released migration is never edited.
package migrations

import "embed"

// FS contains the migration files.
//
//go:embed *.sql
var FS embed.FS
