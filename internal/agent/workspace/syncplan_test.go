package workspace

import (
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

// The whole table of 04 §6.2: every local state against every relation of the
// target to what was received.
func TestSyncPlanTable(t *testing.T) {
	a, b, c := sum("a"), sum("b"), sum("c")
	none := syncDecision{}
	do := func(a syncAction) syncDecision { return syncDecision{action: a} }
	conflict := func(k rpcproto.ConflictKind) syncDecision { return syncDecision{action: syncConflict, conflict: k} }
	cases := []struct {
		name               string
		local              rpcproto.LocalState
		have, disk, target *hash.Hash
		want               syncDecision
	}{
		// target = have
		{"unchanged, same", rpcproto.LocalUnchanged, a, a, a, none},
		{"modified, same", rpcproto.LocalModified, a, c, a, none},
		{"deleted, same", rpcproto.LocalDeleted, a, nil, a, none},
		// both exist and differ
		{"unchanged, new version", rpcproto.LocalUnchanged, a, a, b, do(syncDownload)},
		{"modified, disk has the target", rpcproto.LocalModified, a, b, b, do(syncTake)},
		{"modified, new version", rpcproto.LocalModified, a, c, b, conflict(rpcproto.ConflictBothModified)},
		{"modified, content unknown", rpcproto.LocalModified, a, nil, b, conflict(rpcproto.ConflictBothModified)},
		{"deleted, new version", rpcproto.LocalDeleted, a, nil, b, conflict(rpcproto.ConflictDeletedVsModify)},
		// no target, have exists
		{"unchanged, removed", rpcproto.LocalUnchanged, a, a, nil, do(syncDelete)},
		{"modified, removed", rpcproto.LocalModified, a, c, nil, conflict(rpcproto.ConflictModifiedVsDelete)},
		{"deleted on both sides", rpcproto.LocalDeleted, a, nil, nil, do(syncForget)},
		// a target, no have
		{"added, same content", rpcproto.LocalAdded, nil, b, b, do(syncTake)},
		{"added, other content", rpcproto.LocalAdded, nil, c, b, conflict(rpcproto.ConflictBothAdded)},
		{"excluded, same content", rpcproto.LocalExcluded, nil, b, b, do(syncTake)},
		{"excluded, other content", rpcproto.LocalExcluded, nil, c, b, conflict(rpcproto.ConflictBothAdded)},
		{"ignored, other content", rpcproto.LocalIgnored, nil, c, b, conflict(rpcproto.ConflictBothAdded)},
		{"absent, new file", rpcproto.LocalAbsent, nil, nil, b, do(syncDownload)},
		// neither
		{"added only here", rpcproto.LocalAdded, nil, c, nil, none},
		{"excluded only here", rpcproto.LocalExcluded, nil, c, nil, none},
		{"absent everywhere", rpcproto.LocalAbsent, nil, nil, nil, none},
		// conflicted files are skipped
		{"conflicted, new version", rpcproto.LocalConflicted, a, c, b, none},
		{"conflicted, removed", rpcproto.LocalConflicted, a, c, nil, none},
		{"conflicted, new file", rpcproto.LocalConflicted, nil, c, b, none},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, planSync(c.local, c.have, c.disk, c.target))
		})
	}
}
