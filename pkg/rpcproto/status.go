package rpcproto

import (
	"time"

	"avcs/pkg/api"
	"avcs/pkg/core/hash"
)

// LocalState is the state of a file relative to the last synchronized version (04 §5.1).
type LocalState string

// Local states.
const (
	LocalUnchanged  LocalState = "unchanged"
	LocalModified   LocalState = "modified"
	LocalAdded      LocalState = "added"
	LocalDeleted    LocalState = "deleted"
	LocalAbsent     LocalState = "absent"
	LocalExcluded   LocalState = "excluded"
	LocalIgnored    LocalState = "ignored"
	LocalConflicted LocalState = "conflicted"
)

// RemoteState is the state of a file relative to the head on the server (04 §5.2).
type RemoteState string

// Remote states.
const (
	RemoteCurrent         RemoteState = "current"
	RemoteOutdated        RemoteState = "outdated"
	RemoteDeletedOnServer RemoteState = "deleted_on_server"
	RemoteNewOnServer     RemoteState = "new_on_server"
	RemoteNone            RemoteState = "none"
	RemoteUnknown         RemoteState = "unknown"
)

// ConflictKind is the kind of a conflict found by sync (04 §6.2).
type ConflictKind string

// Conflict kinds.
const (
	ConflictBothModified     ConflictKind = "both_modified"
	ConflictModifiedVsDelete ConflictKind = "modified_vs_deleted"
	ConflictDeletedVsModify  ConflictKind = "deleted_vs_modified"
	ConflictBothAdded        ConflictKind = "both_added"
)

// ConflictInfo is stored with a file and returned in FileStatus. ServerBlob
// and ServerCommit are null when the file is deleted on the server; BaseBlob
// is null when the file was not tracked.
type ConflictInfo struct {
	Kind         ConflictKind `json:"kind"`
	ServerBlob   *hash.Hash   `json:"server_blob"`
	ServerCommit *int64       `json:"server_commit"`
	BaseBlob     *hash.Hash   `json:"base_blob"`
}

// FileLock is the lock of a file as the agent shows it. IsMine means that the
// owner is the current user of the server, whatever the workspace is.
type FileLock struct {
	OwnerLogin  string    `json:"owner_login"`
	OwnerName   string    `json:"owner_name"`
	IsMine      bool      `json:"is_mine"`
	WorkspaceID string    `json:"workspace_id"`
	HostName    string    `json:"host_name"`
	Since       time.Time `json:"since"`
}

// OFPA is the level that owns a One File Per Actor file (04 §5.4).
type OFPA struct {
	Level string `json:"level"`
}

// FileStatus is the status of a file (04 §5.3). HaveCommit and HeadCommit are
// null when the file has no such version. Lock, Conflict and OFPA are null
// when there is none.
type FileStatus struct {
	Path       string        `json:"path"`
	AbsPath    string        `json:"abs_path"`
	Local      LocalState    `json:"local"`
	Remote     RemoteState   `json:"remote"`
	Tracked    bool          `json:"tracked"`
	Lockable   bool          `json:"lockable"`
	Text       bool          `json:"text"`
	Lock       *FileLock     `json:"lock"`
	HaveCommit *int64        `json:"have_commit"`
	HeadCommit *int64        `json:"head_commit"`
	Size       int64         `json:"size"`
	Readonly   bool          `json:"readonly"`
	Conflict   *ConflictInfo `json:"conflict"`
	OFPA       *OFPA         `json:"ofpa,omitempty"`
}

// StatusParams are the params of status.get. Recursive is true when absent;
// HistoryLimit is 50 when 0.
type StatusParams struct {
	WorkspaceID     string           `json:"workspace_id"`
	Paths           api.List[string] `json:"paths"`
	Recursive       *bool            `json:"recursive,omitempty"`
	OnlyInteresting bool             `json:"only_interesting"`
	IncludeHistory  bool             `json:"include_history"`
	HistoryLimit    int              `json:"history_limit,omitempty"`
}

// Dir is a subdirectory in the answer of status.get with recursive = false.
type Dir struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// StatusResult is the result of status.get. Dirs is only set for a
// non-recursive request of one directory; History only with include_history.
type StatusResult struct {
	Files   api.List[FileStatus]          `json:"files"`
	Dirs    api.List[Dir]                 `json:"dirs,omitempty"`
	History map[string]api.List[Revision] `json:"history,omitempty"`
}

// ChangesResult is the result of changes.list.
type ChangesResult struct {
	Changes   api.List[FileStatus] `json:"changes"`
	Excluded  api.List[FileStatus] `json:"excluded"`
	Conflicts api.List[FileStatus] `json:"conflicts"`
}

// IncomingItem is a change on the server that sync would apply.
type IncomingItem struct {
	Path     string           `json:"path"`
	Action   api.ChangeAction `json:"action"`
	Size     int64            `json:"size"`
	CommitID int64            `json:"commit_id"`
	Conflict bool             `json:"conflict"`
}

// IncomingResult is the result of incoming.list. HeadCommit is null while the head is unknown.
type IncomingResult struct {
	HeadCommit *int64                 `json:"head_commit"`
	Items      api.List[IncomingItem] `json:"items"`
}

// SyncParams are the params of sync.run. Without Paths the whole workspace is
// synchronized; without ToCommit the target is the head.
type SyncParams struct {
	WorkspaceID string           `json:"workspace_id"`
	Paths       api.List[string] `json:"paths,omitempty"`
	ToCommit    *int64           `json:"to_commit,omitempty"`
	OpID        string           `json:"op_id"`
}

// SyncResult is the result of sync.run (04 §6.2).
type SyncResult struct {
	Downloaded int               `json:"downloaded"`
	Deleted    int               `json:"deleted"`
	Bytes      int64             `json:"bytes"`
	Conflicts  api.List[string]  `json:"conflicts"`
	Failed     api.List[Failure] `json:"failed"`
	HeadCommit *int64            `json:"head_commit"`
	UpToDate   bool              `json:"up_to_date"`
}

// CommitParams are the params of commit.create.
type CommitParams struct {
	WorkspaceID string           `json:"workspace_id"`
	Paths       api.List[string] `json:"paths"`
	Message     string           `json:"message"`
	KeepLocks   api.List[string] `json:"keep_locks,omitempty"`
	OpID        string           `json:"op_id"`
}

// CommitResult is the result of commit.create. Commit is null when there was
// nothing to commit and only locks were released (04 §6.3 step 3).
type CommitResult struct {
	Commit        *api.Commit      `json:"commit"`
	ReleasedLocks api.List[string] `json:"released_locks"`
	UploadedBytes int64            `json:"uploaded_bytes"`
	DedupBytes    int64            `json:"dedup_bytes"`
}

// DiscardPendingResult is the result of commit.discard_pending (04 §6.6):
// whether there was a journaled commit to forget.
type DiscardPendingResult struct {
	Discarded bool `json:"discarded"`
}

// LocksListParams are the params of locks.list.
type LocksListParams struct {
	WorkspaceID string `json:"workspace_id"`
	MineOnly    bool   `json:"mine_only,omitempty"`
	Prefix      string `json:"prefix,omitempty"`
}

// LocksAcquireParams are the params of locks.acquire.
type LocksAcquireParams struct {
	WorkspaceID string           `json:"workspace_id"`
	Paths       api.List[string] `json:"paths"`
	Comment     string           `json:"comment,omitempty"`
}

// LocksReleaseParams are the params of locks.release.
type LocksReleaseParams struct {
	WorkspaceID   string           `json:"workspace_id"`
	Paths         api.List[string] `json:"paths"`
	AllowModified bool             `json:"allow_modified"`
	ForceOthers   bool             `json:"force_others"`
}

// RevertParams are the params of changes.revert. ReleaseLocks is true when absent.
type RevertParams struct {
	WorkspaceID  string           `json:"workspace_id"`
	Paths        api.List[string] `json:"paths"`
	DeleteAdded  bool             `json:"delete_added"`
	ReleaseLocks *bool            `json:"release_locks,omitempty"`
	OpID         string           `json:"op_id"`
}

// RevertResult is the result of changes.revert.
type RevertResult struct {
	Reverted api.List[string]  `json:"reverted"`
	Failed   api.List[Failure] `json:"failed"`
}

// PathsParams are the params of changes.exclude and changes.include.
type PathsParams struct {
	WorkspaceID string           `json:"workspace_id"`
	Paths       api.List[string] `json:"paths"`
}

// Resolution is the choice made for a conflict (04 §6.5).
type Resolution string

// Resolutions.
const (
	ResolveMine   Resolution = "mine"
	ResolveTheirs Resolution = "theirs"
)

// ResolveParams are the params of conflicts.resolve.
type ResolveParams struct {
	WorkspaceID string           `json:"workspace_id"`
	Paths       api.List[string] `json:"paths"`
	Resolution  Resolution       `json:"resolution"`
	OpID        string           `json:"op_id"`
}

// ResolveResult is the result of conflicts.resolve.
type ResolveResult struct {
	Resolved api.List[string]  `json:"resolved"`
	Failed   api.List[Failure] `json:"failed"`
}

// HistoryListParams are the params of history.list. Without Branch the
// branch of the workspace is used; Limit is 50 when 0.
type HistoryListParams struct {
	WorkspaceID string `json:"workspace_id"`
	Path        string `json:"path,omitempty"`
	Branch      string `json:"branch,omitempty"`
	Before      *int64 `json:"before,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// HistoryListResult is the result of history.list: the answer of the server
// plus the commit of the version that the workspace has for the path.
type HistoryListResult struct {
	Commits    api.List[api.Commit] `json:"commits"`
	NextBefore *int64               `json:"next_before"`
	HaveCommit *int64               `json:"have_commit,omitempty"`
}

// HistoryCommitParams are the params of history.commit.
type HistoryCommitParams struct {
	WorkspaceID string `json:"workspace_id"`
	CommitID    int64  `json:"commit_id"`
	Offset      int    `json:"offset,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// HistoryCommitResult is the result of history.commit.
type HistoryCommitResult struct {
	Commit  api.Commit           `json:"commit"`
	Changes api.List[api.Change] `json:"changes"`
	Total   int64                `json:"total"`
}

// ExportRevisionParams are the params of files.export_revision. Without
// DestPath the file goes to the revisions folder of the agent.
type ExportRevisionParams struct {
	WorkspaceID string `json:"workspace_id"`
	Path        string `json:"path"`
	CommitID    int64  `json:"commit_id"`
	DestPath    string `json:"dest_path,omitempty"`
	OpID        string `json:"op_id"`
}
