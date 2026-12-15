// Package api contains the Go structures of every request, response and event
// of the AVCS server API (see docs/plan/03-server-api.md). The server and the
// agent use the same types, so the JSON field names here are the contract.
//
// Conventions of the wire format:
//   - field names are snake_case;
//   - times are UTC in RFC 3339 with nanoseconds: callers must pass UTC values;
//   - hashes are 64 lowercase hex characters, an absent hash is null (*hash.Hash);
//   - lists are never null: use List, which encodes a nil slice as [].
package api

import (
	"encoding/json"
	"time"

	"avcs/pkg/core/hash"
)

// List is a slice that is encoded as [] instead of null when it is nil. It
// is assignable from and to plain slices.
type List[T any] []T

// MarshalJSON encodes the list; a nil list becomes an empty JSON array.
func (l List[T]) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]T(l))
}

// Object is a JSON object that is encoded as {} instead of null when it is nil.
type Object map[string]any

// MarshalJSON encodes the object; a nil object becomes an empty JSON object.
func (o Object) MarshalJSON() ([]byte, error) {
	if o == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(map[string]any(o))
}

// Role is the role of a user in a repository.
type Role string

// Roles in ascending order of rights. RoleAdmin is only reported as MyRole of
// a server administrator, who implicitly has the maintainer rights everywhere.
const (
	RoleReader     Role = "reader"
	RoleWriter     Role = "writer"
	RoleMaintainer Role = "maintainer"
	RoleAdmin      Role = "admin"
)

// ChangeAction is the kind of a change of a file in a commit.
type ChangeAction string

// Change actions.
const (
	ActionAdd    ChangeAction = "add"
	ActionModify ChangeAction = "modify"
	ActionDelete ChangeAction = "delete"
)

// ConflictKind is the reason why a change cannot be applied to the head of a branch (02 §6).
type ConflictKind string

// Conflict kinds.
const (
	ConflictOutOfDate        ConflictKind = "OUT_OF_DATE"
	ConflictDeletedOnServer  ConflictKind = "DELETED_ON_SERVER"
	ConflictAlreadyExists    ConflictKind = "ALREADY_EXISTS"
	ConflictTypeConflict     ConflictKind = "TYPE_CONFLICT"
	ConflictPathCaseConflict ConflictKind = "PATH_CASE_CONFLICT"
)

// JobKind is the kind of a maintenance job.
type JobKind string

// Job kinds.
const (
	JobGC     JobKind = "gc"
	JobFsck   JobKind = "fsck"
	JobBackup JobKind = "backup"
)

// JobStatus is the state of a maintenance job.
type JobStatus string

// Job statuses.
const (
	JobRunning   JobStatus = "running"
	JobSucceeded JobStatus = "succeeded"
	JobFailed    JobStatus = "failed"
)

// UserShort is the public part of a user.
type UserShort struct {
	ID          int64  `json:"id"`
	Login       string `json:"login"`
	DisplayName string `json:"display_name"`
}

// User is the full description of a user, returned for /me and to administrators.
type User struct {
	ID                 int64     `json:"id"`
	Login              string    `json:"login"`
	DisplayName        string    `json:"display_name"`
	Email              string    `json:"email"`
	IsAdmin            bool      `json:"is_admin"`
	Disabled           bool      `json:"disabled"`
	MustChangePassword bool      `json:"must_change_password"`
	CreatedAt          time.Time `json:"created_at"`
}

// Short returns the public part of the user.
func (u User) Short() UserShort {
	return UserShort{ID: u.ID, Login: u.Login, DisplayName: u.DisplayName}
}

// RepoSettings are the settings of a repository (02 §8.1).
type RepoSettings struct {
	LockablePatterns List[string] `json:"lockable_patterns"`
	TextPatterns     List[string] `json:"text_patterns"`
	EnforceReadonly  bool         `json:"enforce_readonly"`
	MaxFileSizeMB    int64        `json:"max_file_size_mb"`
}

// RepoStats are the statistics of a repository, only returned by GET /repos/{repo}.
type RepoStats struct {
	CommitCount  int64 `json:"commit_count"`
	StorageBytes int64 `json:"storage_bytes"`
}

// Repo is a repository as seen by the current user.
type Repo struct {
	ID            int64        `json:"id"`
	Name          string       `json:"name"`
	Description   string       `json:"description"`
	DefaultBranch string       `json:"default_branch"`
	Archived      bool         `json:"archived"`
	CreatedAt     time.Time    `json:"created_at"`
	MyRole        Role         `json:"my_role"`
	Settings      RepoSettings `json:"settings"`
	Stats         *RepoStats   `json:"stats,omitempty"`
}

// Branch is a named pointer to a commit.
type Branch struct {
	Name         string    `json:"name"`
	HeadCommitID int64     `json:"head_commit_id"`
	Protected    bool      `json:"protected"`
	IsDefault    bool      `json:"is_default"`
	CreatedAt    time.Time `json:"created_at"`
	CreatedBy    UserShort `json:"created_by"`
}

// Commit is a commit of a repository. WorkspaceID is null for commit 0.
type Commit struct {
	ID          int64       `json:"id"`
	Branch      string      `json:"branch"`
	Parents     List[int64] `json:"parents"`
	Author      UserShort   `json:"author"`
	Message     string      `json:"message"`
	CreatedAt   time.Time   `json:"created_at"`
	ChangeCount int64       `json:"change_count"`
	WorkspaceID *string     `json:"workspace_id"`
	PathChange  *Change     `json:"path_change,omitempty"` // only in history filtered by path
}

// Change is one change of a file in a commit.
type Change struct {
	Path      string       `json:"path"`
	Action    ChangeAction `json:"action"`
	OldBlob   *hash.Hash   `json:"old_blob"`
	NewBlob   *hash.Hash   `json:"new_blob"`
	Size      int64        `json:"size"`
	MovedFrom *string      `json:"moved_from"`
}

// Conflict describes a change that cannot be applied to the head of a branch.
// HeadBlob, HeadCommit and HeadAuthor are null when the head has no such file.
type Conflict struct {
	Path       string       `json:"path"`
	Kind       ConflictKind `json:"kind"`
	HeadBlob   *hash.Hash   `json:"head_blob"`
	HeadCommit *int64       `json:"head_commit"`
	HeadAuthor *UserShort   `json:"head_author"`
}

// Lock is the exclusive right of a user to change a file.
type Lock struct {
	Path          string    `json:"path"`
	Owner         UserShort `json:"owner"`
	WorkspaceID   string    `json:"workspace_id"`
	WorkspaceName string    `json:"workspace_name"`
	HostName      string    `json:"host_name"`
	Branch        string    `json:"branch"`
	Comment       string    `json:"comment"`
	CreatedAt     time.Time `json:"created_at"`
}

// Workspace is a working copy registered on the server.
type Workspace struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	HostName   string    `json:"host_name"`
	RootPath   string    `json:"root_path"`
	Branch     string    `json:"branch"`
	Owner      UserShort `json:"owner"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// Job is a maintenance job (garbage collection, consistency check or backup).
type Job struct {
	ID         int64      `json:"id"`
	Kind       JobKind    `json:"kind"`
	Status     JobStatus  `json:"status"`
	StartedBy  *UserShort `json:"started_by"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Result     Object     `json:"result"`
}
