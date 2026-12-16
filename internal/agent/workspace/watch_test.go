package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/pkg/core/hash"
)

// 04 §4.2: a second after the last change, at most five after the first.
func TestDebounce(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := start
	p := newPending()
	p.now = func() time.Time { return now }
	_, ok := p.due(time.Second, 5*time.Second)
	require.False(t, ok)

	p.changed([]fsChange{{path: "a"}})
	at, ok := p.due(time.Second, 5*time.Second)
	require.True(t, ok)
	require.Equal(t, start.Add(time.Second), at)

	now = start.Add(600 * time.Millisecond)
	p.changed([]fsChange{{path: "b"}})
	at, _ = p.due(time.Second, 5*time.Second)
	require.Equal(t, now.Add(time.Second), at)

	now = start.Add(4500 * time.Millisecond)
	p.changed([]fsChange{{path: "c"}})
	at, _ = p.due(time.Second, 5*time.Second)
	require.Equal(t, start.Add(5*time.Second), at, "not later than five seconds after the first")

	list, all := p.take()
	require.Len(t, list, 3)
	require.False(t, all)
	_, ok = p.due(time.Second, 5*time.Second)
	require.False(t, ok, "nothing is left")
}

func TestPendingPaths(t *testing.T) {
	p := newPending()
	p.changed([]fsChange{{path: ".avcs/state.db"}, {path: ".AVCS"}})
	_, ok := p.due(time.Second, time.Second)
	require.False(t, ok, "the service folder is of no interest")

	// A rename of the case only: the new spelling stays, and the folder stays deep.
	p.changed([]fsChange{{path: "Content/A", deep: true}, {path: "content/a"}})
	list, all := p.take()
	require.False(t, all)
	require.Equal(t, []fsChange{{path: "content/a", deep: true}}, list)

	for i := range maxDirty + 1 {
		p.changed([]fsChange{{path: fmt.Sprint(i)}})
	}
	list, all = p.take()
	require.True(t, all, "so many paths are a full scan")
	require.Empty(t, list)

	p.changed([]fsChange{{path: "a"}})
	p.overflowed()
	p.changed([]fsChange{{path: "b"}})
	list, all = p.take()
	require.True(t, all)
	require.Empty(t, list)

	p.failed(errors.New("gone"))
	require.EqualError(t, p.failure(), "gone")
	require.NoError(t, p.failure())
}

func TestDirtyScopes(t *testing.T) {
	w := create(t, Options{})
	require.NoError(t, os.MkdirAll(filepath.Join(w.Root(), "Content", "Maps"), 0o700))
	w.SetIgnore("/Saved/\n*.log\nCache/\n")
	require.NoError(t, os.MkdirAll(filepath.Join(w.Root(), "Cache"), 0o700))
	w.Update(func(tx *Tx) {
		h := hash.Sum([]byte("x"))
		tx.PutFile(FileRec{Path: "Saved/Keep/a.txt", HaveBlob: &h})
		tx.PutHead(HeadRec{Path: "server.log", Blob: h})
	})

	scopes, full := w.dirtyScopes([]fsChange{
		{path: "Content/Maps"},             // the times of a folder: its files are reported themselves
		{path: "Content/gone.uasset"},      // deleted meanwhile
		{path: "New", deep: true},          // a folder that appeared
		{path: "Saved/Logs/run.log"},       // ignored
		{path: "Saved/Keep", deep: true},   // ignored, but a tracked file is below
		{path: "server.log"},               // ignored, but the server has it
		{path: "Content/LONGNA~1.UAS"},     // a short name: its folder
		{path: "Cache", deep: true},        // an ignored folder that appeared
		{path: "Content/Maps", deep: true}, // below the same folder
	})
	require.False(t, full)
	require.Equal(t, []string{"Content", "Content/Maps", "Content/gone.uasset", "New", "Saved/Keep", "server.log"}, scopes)

	_, full = w.dirtyScopes([]fsChange{{path: ".avcsIgnore"}})
	require.True(t, full, "the rules changed")
	_, full = w.dirtyScopes([]fsChange{{path: "SHORTN~1"}})
	require.True(t, full)
}

func TestScopeSet(t *testing.T) {
	s := newScopeSet([]string{"Content/Maps", "a.txt"})
	for _, key := range []string{"content/maps", "content/maps/x/y", "a.txt"} {
		require.True(t, s.covers(key), key)
	}
	for _, key := range []string{"content", "content/mapsX", "b.txt"} {
		require.False(t, s.covers(key), key)
	}
	require.True(t, newScopeSet([]string{""}).covers("any/thing"))
}
