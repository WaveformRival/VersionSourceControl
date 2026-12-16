package workspace

import (
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

// Every row of the table of 04 §5.1, and the order of the rows.
func TestLocalStateTable(t *testing.T) {
	w := create(t, Options{})
	w.SetIgnore("*.log\n")
	a, b := sum("a"), sum("b")
	size := ptr(int64(1))
	conflict := &rpcproto.ConflictInfo{Kind: rpcproto.ConflictBothModified}
	cases := []struct {
		name string
		f    *FileRec
		want rpcproto.LocalState
	}{
		{"conflict wins over everything", &FileRec{Path: "a.log", Conflict: conflict, Excluded: true}, rpcproto.LocalConflicted},
		{"untracked, on disk, ignored", &FileRec{Path: "a.log", DiskSize: size}, rpcproto.LocalIgnored},
		{"ignored wins over excluded", &FileRec{Path: "a.log", DiskSize: size, Excluded: true}, rpcproto.LocalIgnored},
		{"untracked, excluded", &FileRec{Path: "a.txt", DiskSize: size, Excluded: true}, rpcproto.LocalExcluded},
		{"untracked, on disk", &FileRec{Path: "a.txt", DiskSize: size}, rpcproto.LocalAdded},
		{"untracked, not on disk", &FileRec{Path: "a.txt"}, rpcproto.LocalAbsent},
		{"only in the head", nil, rpcproto.LocalAbsent},
		{"tracked, not on disk", &FileRec{Path: "a.txt", HaveBlob: a}, rpcproto.LocalDeleted},
		{"tracked, same content", &FileRec{Path: "a.log", HaveBlob: a, DiskSize: size, DiskBlob: a}, rpcproto.LocalUnchanged},
		{"tracked, other content", &FileRec{Path: "a.txt", HaveBlob: a, DiskSize: size, DiskBlob: b}, rpcproto.LocalModified},
		{"tracked, content unknown", &FileRec{Path: "a.txt", HaveBlob: a, DiskSize: size}, rpcproto.LocalModified},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, w.localStateLocked(c.f))
		})
	}
}

// Every row of the table of 04 §5.2.
func TestRemoteStateTable(t *testing.T) {
	a, b := sum("a"), sum("b")
	head := &HeadRec{Path: "a.txt", Blob: *a}
	cases := []struct {
		name  string
		known bool
		have  *hash.Hash
		head  *HeadRec
		want  rpcproto.RemoteState
	}{
		{"head never received", false, a, head, rpcproto.RemoteUnknown},
		{"only local", true, nil, nil, rpcproto.RemoteNone},
		{"new on the server", true, nil, head, rpcproto.RemoteNewOnServer},
		{"deleted on the server", true, a, nil, rpcproto.RemoteDeletedOnServer},
		{"current", true, a, head, rpcproto.RemoteCurrent},
		{"outdated", true, b, head, rpcproto.RemoteOutdated},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, remoteState(c.known, c.have, c.head))
		})
	}
}

// 04 §5.2, last paragraph: the same file added here and on the server is
// taken as received.
func TestSameFileAddedOnBothSides(t *testing.T) {
	w := create(t, Options{})
	w.Update(func(tx *Tx) {
		tx.PutHead(HeadRec{Path: "a.txt", Blob: *sum("same"), Size: 4, Commit: 2})
		tx.SetHeadCommit(ptr(int64(2)))
	})
	write(t, w, "a.txt", "same")
	scanAll(t, w)
	got := w.status(statusQuery{rels: []string{"a.txt"}})
	require.Len(t, got, 1)
	require.Equal(t, rpcproto.LocalUnchanged, got[0].Local)
	require.Equal(t, rpcproto.RemoteCurrent, got[0].Remote)
}

// A22 (08): a rename of the case only is not a change.
func TestA22CaseOnlyRename(t *testing.T) {
	w := create(t, Options{})
	w.Update(func(tx *Tx) {
		tx.PutFile(FileRec{Path: "A.uasset", HaveBlob: sum("x"), HaveSize: 1, HaveCommit: 1})
		tx.PutHead(HeadRec{Path: "A.uasset", Blob: *sum("x"), Size: 1, Commit: 1})
		tx.SetHeadCommit(ptr(int64(1)))
	})
	write(t, w, "a.uasset", "x")
	scanAll(t, w)
	got := w.status(statusQuery{rels: []string{""}, recursive: true})
	require.Len(t, got, 1)
	require.Equal(t, rpcproto.LocalUnchanged, got[0].Local)
	require.Equal(t, rpcproto.RemoteCurrent, got[0].Remote)
	require.Empty(t, w.changes(0).Changes)
	require.Empty(t, w.Summary(0).Problems)
}

func TestOFPA(t *testing.T) {
	cases := map[string]string{
		"Content/__ExternalActors__/Maps/Villa/0/1A/QWERTY.uasset":   "/Game/Maps/Villa",
		"Content/__ExternalObjects__/Villa/F/9Z/QWERTY.uasset":       "/Game/Villa",
		"content/__externalactors__/Maps/L1/Sub/A/BC/x.uasset":       "/Game/Maps/L1/Sub",
		"Content/__ExternalActors__/0/1A/x.uasset":                   "",
		"Content/__ExternalActors__/Maps/Villa/000/1A/x.uasset":      "",
		"Content/Maps/__ExternalActors__/Villa/0/1A/x.uasset":        "",
		"Plugins/P/Content/__ExternalActors__/Maps/V/0/1A/x.uasset":  "",
		"Content/__ExternalActors__/Maps/Villa/0/1A/sub/more.uasset": "",
	}
	for path, level := range cases {
		got := ofpa(path)
		if level == "" {
			require.Nil(t, got, path)
			continue
		}
		require.NotNil(t, got, path)
		require.Equal(t, level, got.Level, path)
	}
}
