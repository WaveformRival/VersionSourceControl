package db_test

import (
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/internal/server/db"
)

func TestTimeFormat(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	require.Equal(t, "2026-12-15T10:00:00.000000000Z", db.FormatTime(t0), "always nine digits")
	require.Equal(t, "2026-12-15T10:00:00.123456789Z", db.FormatTime(t0.Add(123456789)))

	// A time in another zone is stored in UTC.
	msk := time.FixedZone("MSK", 3*3600)
	require.Equal(t, "2026-12-15T10:00:00.000000000Z", db.FormatTime(time.Date(2026, 12, 15, 13, 0, 0, 0, msk)))

	got, err := db.ParseTime(db.FormatTime(t0.Add(42)))
	require.NoError(t, err)
	require.Equal(t, t0.Add(42), got)
	require.Equal(t, time.UTC, got.Location())

	// The text of RFC3339Nano without the trailing zeros is read as well.
	got, err = db.ParseTime("2026-12-15T10:00:00.5Z")
	require.NoError(t, err)
	require.Equal(t, t0.Add(500*time.Millisecond), got)

	_, err = db.ParseTime("yesterday")
	require.Error(t, err)
}

func TestFormattedTimesSortLikeTimes(t *testing.T) {
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	times := []time.Time{base, base.Add(1), base.Add(time.Millisecond), base.Add(time.Second), base.Add(time.Minute), base.Add(time.Hour)}
	texts := make([]string, len(times))
	for i, tm := range times {
		texts[i] = db.FormatTime(tm)
	}
	require.True(t, sort.StringsAreSorted(texts), "SQL compares the columns as text: %v", texts)
}
