package blobs

// SetBeforeInsert sets a hook that runs after the hash of a blob, before the
// transaction that inserts it.
func SetBeforeInsert(s *Service, f func()) { s.beforeInsert = f }

// LostChunksQuery is the query of the check of a registered blob.
const LostChunksQuery = lostChunksQuery
