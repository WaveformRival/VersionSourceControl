package chunks

// SetBeforeInsert sets a hook that runs after the files of an upload are
// written, before their rows are inserted.
func SetBeforeInsert(s *Store, f func()) { s.beforeInsert = f }
