package db

import (
	"fmt"
	"time"
)

// timeLayout is RFC 3339 in UTC with always nine digits of fraction. time.RFC3339Nano
// drops the trailing zeros, so its strings do not sort like the times they
// stand for; this layout does, and SQL can compare the columns with < and >.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

// FormatTime returns the text that the server stores in a time column.
func FormatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

// ParseTime reads the text of a time column.
func ParseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse the stored time %q: %w", s, err)
	}
	return t.UTC(), nil
}
