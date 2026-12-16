package workspace

import (
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

// The table of 04 §6.5: every kind of conflict with both resolutions.
func TestPlanResolve(t *testing.T) {
	base, server, disk := hash.Sum([]byte("base")), hash.Sum([]byte("server")), hash.Sum([]byte("disk"))
	size := int64(4)
	rec := func(have, onDisk *hash.Hash) FileRec {
		f := FileRec{Path: "a", HaveBlob: have, Conflict: &rpcproto.ConflictInfo{}}
		if onDisk != nil {
			f.DiskBlob, f.DiskSize = onDisk, &size
		}
		return f
	}
	head := &HeadRec{Path: "a", Blob: server, Size: 6, Commit: 7}

	for _, c := range []struct {
		name           string
		rec            FileRec
		head           *HeadRec
		mine, theirs   resolveAction
		have           *hash.Hash
		mineStateAfter rpcproto.LocalState
	}{
		{"both_modified", rec(&base, &disk), head, resolveKeep, resolveDownload, &server, rpcproto.LocalModified},
		{"modified_vs_deleted", rec(&base, &disk), nil, resolveKeep, resolveDelete, nil, rpcproto.LocalAdded},
		{"deleted_vs_modified", rec(&base, nil), head, resolveKeep, resolveDownload, &server, rpcproto.LocalDeleted},
		{"both_added", rec(nil, &disk), head, resolveKeep, resolveDownload, &server, rpcproto.LocalModified},
		{"the file is the server's already", rec(&base, &server), head, resolveKeep, resolveKeep, &server, rpcproto.LocalUnchanged},
		{"deleted on both sides", rec(&base, nil), nil, resolveKeep, resolveKeep, nil, rpcproto.LocalAbsent},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorkspace(t.TempDir(), nil, Options{}.withDefaults())
			for resolution, want := range map[rpcproto.Resolution]resolveAction{
				rpcproto.ResolveMine: c.mine, rpcproto.ResolveTheirs: c.theirs,
			} {
				got, action := planResolve(c.rec, c.head, resolution)
				require.Equal(t, want, action, resolution)
				require.Equal(t, c.have, got.HaveBlob, resolution)
				require.Nil(t, got.Conflict)
				if resolution == rpcproto.ResolveMine {
					require.Equal(t, c.mineStateAfter, w.localStateLocked(&got))
				}
			}
		})
	}
}
