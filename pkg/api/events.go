package api

import (
	"encoding/json"
	"fmt"
	"time"
)

// Types of the service messages of the events connection (03 §14).
const (
	// MessageHello is the first message of a connection.
	MessageHello = "hello"
	// MessageResyncRequired tells the client that it must reload its whole state.
	MessageResyncRequired = "resync_required"
)

// Types of events.
const (
	EventCommitCreated     = "commit.created"
	EventBranchCreated     = "branch.created"
	EventBranchDeleted     = "branch.deleted"
	EventLocksAcquired     = "locks.acquired"
	EventLocksReleased     = "locks.released"
	EventRepoUpdated       = "repo.updated"
	EventRepoAccessChanged = "repo.access_changed"
	EventUserUpdated       = "user.updated"
)

// Hello is the first message of an events connection.
type Hello struct {
	Type   string `json:"type"`
	LastID int64  `json:"last_id"`
}

// NewHello returns the hello message that reports the id of the last event.
func NewHello(lastID int64) Hello {
	return Hello{Type: MessageHello, LastID: lastID}
}

// ResyncRequired tells the client that the requested events are gone.
type ResyncRequired struct {
	Type string `json:"type"`
}

// NewResyncRequired returns the resync_required message.
func NewResyncRequired() ResyncRequired {
	return ResyncRequired{Type: MessageResyncRequired}
}

// Event is an event of a repository or of the server. Repo is empty for
// server events. Data is decoded with DecodeData into one of the *Data types.
type Event struct {
	ID   int64           `json:"id"`
	Type string          `json:"type"`
	Repo string          `json:"repo,omitempty"`
	At   time.Time       `json:"at"`
	Data json.RawMessage `json:"data"`
}

// DecodeData decodes the data of the event into v.
func (e Event) DecodeData(v any) error {
	if err := json.Unmarshal(e.Data, v); err != nil {
		return fmt.Errorf("decode data of event %s: %w", e.Type, err)
	}
	return nil
}

// CommitCreatedData is the data of EventCommitCreated.
type CommitCreatedData struct {
	Branch      string    `json:"branch"`
	CommitID    int64     `json:"commit_id"`
	Author      UserShort `json:"author"`
	Message     string    `json:"message"`
	ChangeCount int64     `json:"change_count"`
}

// BranchCreatedData is the data of EventBranchCreated.
type BranchCreatedData struct {
	Branch       string    `json:"branch"`
	HeadCommitID int64     `json:"head_commit_id"`
	CreatedBy    UserShort `json:"created_by"`
}

// BranchDeletedData is the data of EventBranchDeleted.
type BranchDeletedData struct {
	Branch string `json:"branch"`
}

// LocksAcquiredData is the data of EventLocksAcquired.
type LocksAcquiredData struct {
	Owner       UserShort    `json:"owner"`
	WorkspaceID string       `json:"workspace_id"`
	HostName    string       `json:"host_name"`
	Paths       List[string] `json:"paths"`
}

// LocksReleasedData is the data of EventLocksReleased. ForcedBy is set when a
// maintainer released locks of other users.
type LocksReleasedData struct {
	Owner    UserShort    `json:"owner"`
	Paths    List[string] `json:"paths"`
	ForcedBy *UserShort   `json:"forced_by,omitempty"`
}

// RepoUpdatedData is the data of EventRepoUpdated: empty, the client reloads the Repo.
type RepoUpdatedData struct{}

// RepoAccessChangedData is the data of EventRepoAccessChanged.
type RepoAccessChangedData struct {
	UserID int64 `json:"user_id"`
}

// UserUpdatedData is the data of EventUserUpdated.
type UserUpdatedData struct {
	UserID int64 `json:"user_id"`
}
