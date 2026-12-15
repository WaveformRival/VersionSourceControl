package db

import "database/sql"

// FileURI exposes fileURI to the tests of the package.
func FileURI(path string) string { return fileURI(path) }

// WriteStats exposes the statistics of the write pool to the tests.
func (d *DB) WriteStats() sql.DBStats { return d.write.Stats() }
