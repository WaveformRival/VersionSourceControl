package commits

import (
	"database/sql"
	"time"

	"avcs/internal/server/db"
	"avcs/pkg/api"
)

const changeSelect = `SELECT x.path, x.action, x.old_blob, x.new_blob, x.size, x.moved_from FROM commit_changes x`

// pathChange is the columns of a row of commit_changes.
type pathChange struct {
	path, action string
	oldBlob      []byte
	newBlob      []byte
	size         int64
	moved        sql.NullString
}

func (p *pathChange) dest() []any {
	return []any{&p.path, &p.action, &p.oldBlob, &p.newBlob, &p.size, &p.moved}
}

func (p *pathChange) change() *api.Change {
	c := &api.Change{Path: p.path, Action: api.ChangeAction(p.action), Size: p.size}
	if h, err := toHash(p.oldBlob); err == nil {
		c.OldBlob = &h
	}
	if h, err := toHash(p.newBlob); err == nil {
		c.NewBlob = &h
	}
	if p.moved.Valid {
		c.MovedFrom = &p.moved.String
	}
	return c
}

func parseTime(s string) (time.Time, error) { return db.ParseTime(s) }
