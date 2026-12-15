package rpcproto

import (
	"time"

	"avcs/pkg/api"
)

// Stages of progress (04 §11.3).
const (
	StageRegister = "register"
	StageSnapshot = "snapshot"
	StageScan     = "scan"
	StageHash     = "hash"
	StageUpload   = "upload"
	StageCommit   = "commit"
	StageDownload = "download"
	StageApply    = "apply"
	StageDelete   = "delete"
)

// Progress is the state of a long operation. The agent sends it at most 10
// times per second.
type Progress struct {
	OpID       string `json:"op_id"`
	Stage      string `json:"stage"`
	Message    string `json:"message"`
	FilesDone  int    `json:"files_done"`
	FilesTotal int    `json:"files_total"`
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal int64  `json:"bytes_total"`
}

// OpCancelParams are the params of ops.cancel.
type OpCancelParams struct {
	OpID string `json:"op_id"`
}

// OpInfo is a running operation (ops.list). Progress is null before the first report.
type OpInfo struct {
	OpID        string    `json:"op_id"`
	Kind        string    `json:"kind"`
	WorkspaceID string    `json:"workspace_id"`
	StartedAt   time.Time `json:"started_at"`
	Progress    *Progress `json:"progress"`
}

// OpsResult is the result of ops.list.
type OpsResult struct {
	Ops api.List[OpInfo] `json:"ops"`
}

// SubscribeParams are the params of events.subscribe. Without WorkspaceIDs
// the connection gets the events of every workspace.
type SubscribeParams struct {
	WorkspaceIDs api.List[string] `json:"workspace_ids,omitempty"`
}

// Names of events (04 §11.4).
const (
	EventWorkspaceChanged = "workspace_changed"
	EventWorkspaceInfo    = "workspace_info"
	EventConnection       = "connection"
	EventOpProgress       = "op_progress"
	EventOpFinished       = "op_finished"
	EventServerEvent      = "server_event"
	EventNotification     = "notification"
)

// Reasons of WorkspaceChanged.
const (
	ReasonScan    = "scan"
	ReasonSync    = "sync"
	ReasonCommit  = "commit"
	ReasonLocks   = "locks"
	ReasonServer  = "server"
	ReasonRevert  = "revert"
	ReasonResolve = "resolve"
)

// WorkspaceChanged is the data of EventWorkspaceChanged. Paths is null when
// the whole workspace may have changed.
type WorkspaceChanged struct {
	WorkspaceID string   `json:"workspace_id"`
	Paths       []string `json:"paths"`
	Reason      string   `json:"reason"`
}

// ConnectionChanged is the data of EventConnection.
type ConnectionChanged struct {
	ServerURL string     `json:"server_url"`
	State     Connection `json:"state"`
}

// OpFinished is the data of EventOpFinished. Error is only set when OK is false.
type OpFinished struct {
	OpID        string `json:"op_id"`
	Kind        string `json:"kind"`
	WorkspaceID string `json:"workspace_id"`
	OK          bool   `json:"ok"`
	Error       *Error `json:"error,omitempty"`
}

// ServerEvent is the data of EventServerEvent: a raw event of the server WebSocket.
type ServerEvent struct {
	ServerURL string    `json:"server_url"`
	Event     api.Event `json:"event"`
}

// Kinds of notifications.
const (
	NotifyCommit        = "commit"
	NotifyLockForced    = "lock_forced"
	NotifyBranchDeleted = "branch_deleted"
	NotifySyncFailed    = "sync_failed"
)

// Notification is the data of EventNotification.
type Notification struct {
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Text        string `json:"text"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}
