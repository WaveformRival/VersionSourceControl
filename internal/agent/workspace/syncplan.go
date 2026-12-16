package workspace

import (
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

// syncAction is what sync does with one path (the table of 04 §6.2).
type syncAction uint8

const (
	syncNone     syncAction = iota // nothing to do, or a conflicted file that is skipped
	syncDownload                   // write the target version
	syncDelete                     // remove the file
	syncTake                       // the disk already has the target: Have := target
	syncForget                     // deleted on both sides: Have := nothing
	syncConflict                   // record a conflict, leave the file
)

type syncDecision struct {
	action   syncAction
	conflict rpcproto.ConflictKind
}

// planSync is the table of 04 §6.2. have is the received version, disk the
// content on disk (nil: no file or unknown), target the version to reach (nil:
// the file is not there).
func planSync(local rpcproto.LocalState, have, disk, target *hash.Hash) syncDecision {
	same := func(a, b *hash.Hash) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
	if local == rpcproto.LocalConflicted || same(have, target) {
		return syncDecision{}
	}
	conflict := func(k rpcproto.ConflictKind) syncDecision { return syncDecision{action: syncConflict, conflict: k} }
	switch local {
	case rpcproto.LocalUnchanged:
		switch {
		case target == nil:
			return syncDecision{action: syncDelete}
		case have != nil:
			return syncDecision{action: syncDownload}
		}
	case rpcproto.LocalModified:
		switch {
		case target == nil:
			return conflict(rpcproto.ConflictModifiedVsDelete)
		case same(disk, target):
			return syncDecision{action: syncTake}
		}
		return conflict(rpcproto.ConflictBothModified)
	case rpcproto.LocalDeleted:
		if target == nil {
			return syncDecision{action: syncForget}
		}
		return conflict(rpcproto.ConflictDeletedVsModify)
	case rpcproto.LocalAdded, rpcproto.LocalExcluded, rpcproto.LocalIgnored:
		switch {
		case target == nil:
		case same(disk, target):
			return syncDecision{action: syncTake}
		default:
			return conflict(rpcproto.ConflictBothAdded)
		}
	case rpcproto.LocalAbsent:
		if target != nil {
			return syncDecision{action: syncDownload}
		}
	}
	return syncDecision{}
}
