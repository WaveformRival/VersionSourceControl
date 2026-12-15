package api

import "avcs/pkg/core/hash"

// CommitChange is one change in the body of POST /repos/{repo}/commits.
//
// For add, BaseBlob is null and NewBlob and Size are required. For modify,
// BaseBlob, NewBlob and Size are required. For delete only BaseBlob is
// sent. A Size of 0 (an empty file) is omitted from the JSON, so the server
// must treat a missing size as 0 and check it against the size of the blob.
type CommitChange struct {
	Path      string       `json:"path"`
	Action    ChangeAction `json:"action"`
	BaseBlob  *hash.Hash   `json:"base_blob"`
	NewBlob   *hash.Hash   `json:"new_blob,omitempty"`
	Size      int64        `json:"size,omitempty"`
	MovedFrom *string      `json:"moved_from,omitempty"`
}

// CreateCommitRequest is the body of POST /repos/{repo}/commits.
type CreateCommitRequest struct {
	// RequestID is a UUID that makes the request idempotent.
	RequestID   string `json:"request_id"`
	Branch      string `json:"branch"`
	WorkspaceID string `json:"workspace_id"`
	Message     string `json:"message"`
	// ReleaseLocks releases the author's locks on the committed paths.
	ReleaseLocks bool `json:"release_locks"`
	// KeepLocks lists committed paths whose locks stay.
	KeepLocks List[string]       `json:"keep_locks"`
	Changes   List[CommitChange] `json:"changes"`
}

// CreateCommitResponse is the response of POST /repos/{repo}/commits.
type CreateCommitResponse struct {
	Commit        Commit       `json:"commit"`
	ReleasedLocks List[string] `json:"released_locks"`
}

// CommitsResponse is the response of GET /repos/{repo}/commits. NextBefore is
// null when there are no more commits.
type CommitsResponse struct {
	Commits    List[Commit] `json:"commits"`
	NextBefore *int64       `json:"next_before"`
}

// ChangesResponse is the response of GET /repos/{repo}/commits/{id}/changes.
type ChangesResponse struct {
	Changes List[Change] `json:"changes"`
	Total   int64        `json:"total"`
}

// SnapshotHeader is the first NDJSON line of GET /repos/{repo}/snapshot.
type SnapshotHeader struct {
	CommitID int64     `json:"commit_id"`
	RootTree hash.Hash `json:"root_tree"`
}

// SnapshotEntry is a file line of GET /repos/{repo}/snapshot.
type SnapshotEntry struct {
	// Path is the path of the file.
	Path string `json:"p"`
	// Blob is the blob of the file.
	Blob hash.Hash `json:"b"`
	// Size is the size of the file.
	Size int64 `json:"s"`
	// Commit is the commit in which this version appeared at this path.
	Commit int64 `json:"c"`
}

// DiffHeader is the first NDJSON line of GET /repos/{repo}/diff.
type DiffHeader struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// DiffEntry is a file line of GET /repos/{repo}/diff.
type DiffEntry struct {
	// Path is the path of the file.
	Path string `json:"p"`
	// Action is add, modify or delete.
	Action ChangeAction `json:"a"`
	// OldBlob is null for add.
	OldBlob *hash.Hash `json:"ob"`
	// NewBlob is null for delete.
	NewBlob *hash.Hash `json:"nb"`
	// Size is the size of the new version.
	Size int64 `json:"s"`
	// Commit is the commit in which the new version appeared; 0 for delete.
	Commit int64 `json:"c"`
}

// TreeItemType is the type of an entry in a directory listing.
type TreeItemType string

// Types of directory listing entries.
const (
	TreeItemDir  TreeItemType = "dir"
	TreeItemFile TreeItemType = "file"
)

// TreeItem is an entry of GET /repos/{repo}/tree. Blob and Commit are only
// set for files.
type TreeItem struct {
	Name   string       `json:"name"`
	Type   TreeItemType `json:"type"`
	Size   int64        `json:"size"`
	Blob   *hash.Hash   `json:"blob,omitempty"`
	Commit int64        `json:"commit,omitempty"`
}

// TreeResponse is the response of GET /repos/{repo}/tree.
type TreeResponse struct {
	Entries List[TreeItem] `json:"entries"`
}
