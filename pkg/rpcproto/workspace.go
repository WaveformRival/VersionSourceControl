package rpcproto

import (
	"encoding/json"
	"time"

	"avcs/pkg/api"
	"avcs/pkg/core/hash"
)

// Empty is the params or result of a method that has none: {}.
type Empty struct{}

// Connection is the state of the connection of a workspace or a server (04 §8.4, §12.1).
type Connection string

// Connection states.
const (
	ConnOnline        Connection = "online"
	ConnOffline       Connection = "offline"
	ConnAuthRequired  Connection = "auth_required"
	ConnCertUntrusted Connection = "cert_untrusted"
	ConnCertChanged   Connection = "cert_changed"
	// ConnNoAccess is only used for workspaces: the repository is not accessible any more.
	ConnNoAccess Connection = "no_access"
)

// ScanState is the state of the disk scanner of a workspace.
type ScanState string

// Scan states.
const (
	ScanIdle     ScanState = "idle"
	ScanScanning ScanState = "scanning"
)

// ProblemKind is the kind of a file that cannot be versioned (04 §4.1).
type ProblemKind string

// Problem kinds.
const (
	ProblemInvalidPath ProblemKind = "invalid_path"
	ProblemSymlink     ProblemKind = "symlink"
)

// Problem is a file of a workspace that is not tracked, with the reason.
type Problem struct {
	Path    string      `json:"path"`
	Kind    ProblemKind `json:"kind"`
	Message string      `json:"message"`
}

// BusyOp is the heavy operation that a workspace is running.
type BusyOp struct {
	OpID string `json:"op_id"`
	Kind string `json:"kind"`
}

// WorkspaceInfo describes a workspace (04 §12.1). HeadCommit is null while
// the head of the branch has never been received; LastScanAt is null before
// the first scan; BusyOp is null when no heavy operation runs.
type WorkspaceInfo struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	RootPath         string            `json:"root_path"`
	ServerURL        string            `json:"server_url"`
	Repo             string            `json:"repo"`
	Branch           string            `json:"branch"`
	UserLogin        string            `json:"user_login"`
	HeadCommit       *int64            `json:"head_commit"`
	IncomingCount    int               `json:"incoming_count"`
	ChangeCount      int               `json:"change_count"`
	ConflictCount    int               `json:"conflict_count"`
	ExcludedCount    int               `json:"excluded_count"`
	MyLocksCount     int               `json:"my_locks_count"`
	Connection       Connection        `json:"connection"`
	ScanState        ScanState         `json:"scan_state"`
	LastScanAt       *time.Time        `json:"last_scan_at"`
	EnforceReadonly  bool              `json:"enforce_readonly"`
	LockablePatterns api.List[string]  `json:"lockable_patterns"`
	Problems         api.List[Problem] `json:"problems"`
	BusyOp           *BusyOp           `json:"busy_op"`
}

// WorkspacesResult is the result of workspace.list.
type WorkspacesResult struct {
	Workspaces api.List[WorkspaceInfo] `json:"workspaces"`
}

// WorkspaceMode is how workspace.create fills the folder (04 §6.1).
type WorkspaceMode string

// Workspace modes.
const (
	ModeClone WorkspaceMode = "clone"
	ModeAdopt WorkspaceMode = "adopt"
)

// WarningNetworkDrive is a warning of workspace.create: the folder is on a network drive.
const WarningNetworkDrive = "network_drive"

// WorkspaceCreateParams are the params of workspace.create and workspace.adopt_preview
// (the preview ignores Name and OpID is optional).
type WorkspaceCreateParams struct {
	ServerURL string        `json:"server_url"`
	Repo      string        `json:"repo"`
	Branch    string        `json:"branch"`
	RootPath  string        `json:"root_path"`
	Name      string        `json:"name"`
	Mode      WorkspaceMode `json:"mode"`
	OpID      string        `json:"op_id"`
}

// WorkspaceCreateResult is the result of workspace.create: the WorkspaceInfo
// and the warnings of 04 §6.1 (omitted when there are none).
type WorkspaceCreateResult struct {
	WorkspaceInfo
	Warnings api.List[string] `json:"warnings,omitempty"`
}

// AdoptPreviewResult is the result of workspace.adopt_preview (04 §6.1).
type AdoptPreviewResult struct {
	Matching            int   `json:"matching"`
	Differing           int   `json:"differing"`
	LocalOnly           int   `json:"local_only"`
	ServerOnly          int   `json:"server_only"`
	UploadBytesEstimate int64 `json:"upload_bytes_estimate"`
}

// WorkspaceFindParams are the params of workspace.find. Path is absolute and
// may use / or \ (04 §10).
type WorkspaceFindParams struct {
	Path string `json:"path"`
}

// WorkspaceIDParams are the params of the methods that only name a workspace
// (workspace.info, changes.list, incoming.list, branches.list).
type WorkspaceIDParams struct {
	WorkspaceID string `json:"workspace_id"`
}

// WorkspaceRefreshParams are the params of workspace.refresh. Without Paths the
// whole workspace is scanned; Rehash hashes every file again (04 §4.1 step 3).
type WorkspaceRefreshParams struct {
	WorkspaceID string           `json:"workspace_id"`
	Paths       api.List[string] `json:"paths,omitempty"`
	Rehash      bool             `json:"rehash,omitempty"`
	OpID        string           `json:"op_id"`
}

// WorkspaceRemoveParams are the params of workspace.remove.
type WorkspaceRemoveParams struct {
	WorkspaceID string `json:"workspace_id"`
	DeleteFiles bool   `json:"delete_files"`
}

// HelloParams are the params of agent.hello.
type HelloParams struct {
	Client        Client `json:"client"`
	ClientVersion string `json:"client_version"`
}

// HelloResult is the result of agent.hello.
type HelloResult struct {
	AgentVersion string `json:"agent_version"`
	Protocol     int    `json:"protocol"`
	PID          int    `json:"pid"`
}

// Settings are the settings of the agent (04 §2.1).
type Settings struct {
	Autostart          bool `json:"autostart"`
	TransferParallel   int  `json:"transfer_parallelism"`
	BandwidthLimitMbps int  `json:"bandwidth_limit_mbps"`
	FullRescanMinutes  int  `json:"full_rescan_minutes"`
	Notifications      bool `json:"notifications"`
}

// DefaultSettings returns the defaults of 04 §2.1.
func DefaultSettings() Settings {
	return Settings{
		Autostart:          true,
		TransferParallel:   8,
		BandwidthLimitMbps: 0,
		FullRescanMinutes:  10,
		Notifications:      true,
	}
}

// SettingsPatch is the params of agent.settings.set: only the set fields change.
type SettingsPatch struct {
	Autostart          *bool `json:"autostart,omitempty"`
	TransferParallel   *int  `json:"transfer_parallelism,omitempty"`
	BandwidthLimitMbps *int  `json:"bandwidth_limit_mbps,omitempty"`
	FullRescanMinutes  *int  `json:"full_rescan_minutes,omitempty"`
	Notifications      *bool `json:"notifications,omitempty"`
}

// DiagnosticsParams are the params of agent.diagnostics.
type DiagnosticsParams struct {
	DestPath string `json:"dest_path"`
}

// WrittenPathResult is the result of agent.diagnostics and files.export_revision.
type WrittenPathResult struct {
	WrittenPath string `json:"written_path"`
}

// Endpoint is the content of agent-endpoint.json (04 §2).
type Endpoint struct {
	Pipe      string    `json:"pipe"`
	PID       int       `json:"pid"`
	Version   string    `json:"version"`
	Protocol  int       `json:"protocol"`
	StartedAt time.Time `json:"started_at"`
}

// ServerParams are the params of the methods that name a server (repos.list, auth.probe, auth.logout, auth.remove_server).
type ServerParams struct {
	ServerURL string `json:"server_url"`
}

// AuthServer is a server known to the agent (auth.servers). User is null
// before the first login.
type AuthServer struct {
	URL      string     `json:"url"`
	Name     string     `json:"name"`
	ServerID string     `json:"server_id"`
	Login    string     `json:"login"`
	User     *api.User  `json:"user"`
	State    Connection `json:"state"`
}

// AuthServersResult is the result of auth.servers.
type AuthServersResult struct {
	Servers api.List[AuthServer] `json:"servers"`
}

// CertInfo describes the TLS certificate of a server (auth.probe).
type CertInfo struct {
	Fingerprint string    `json:"fingerprint"`
	Subject     string    `json:"subject"`
	NotAfter    time.Time `json:"not_after"`
	Trusted     bool      `json:"trusted"`
	// PinnedFingerprint is the pinned certificate when the presented one
	// differs from it: the certificate of a known server has changed.
	PinnedFingerprint string `json:"pinned_fingerprint,omitempty"`
}

// AuthProbeResult is the result of auth.probe.
type AuthProbeResult struct {
	ServerInfo api.ServerInfo `json:"server_info"`
	Cert       CertInfo       `json:"cert"`
}

// TrustCertParams are the params of auth.trust_certificate.
type TrustCertParams struct {
	ServerURL   string `json:"server_url"`
	Fingerprint string `json:"fingerprint"`
}

// AuthLoginParams are the params of auth.login. The password is never logged.
type AuthLoginParams struct {
	ServerURL string `json:"server_url"`
	Login     string `json:"login"`
	Password  string `json:"password"`
}

// AuthLoginResult is the result of auth.login.
type AuthLoginResult struct {
	User api.User `json:"user"`
}

// AuthChangePasswordParams are the params of auth.change_password.
type AuthChangePasswordParams struct {
	ServerURL   string `json:"server_url"`
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// ServerCallParams are the params of server.call: a request to the server
// API made by the agent with its token. Path starts with /api/v1/.
type ServerCallParams struct {
	ServerURL string            `json:"server_url"`
	Method    string            `json:"method"`
	Path      string            `json:"path"`
	Query     map[string]string `json:"query,omitempty"`
	Body      json.RawMessage   `json:"body,omitempty"`
}

// ServerCallResult is the result of server.call: the HTTP status and the JSON body of the response.
type ServerCallResult struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// ReposResult is the result of repos.list.
type ReposResult struct {
	Repos api.List[api.Repo] `json:"repos"`
}

// ReposBranchesParams are the params of repos.branches.
type ReposBranchesParams struct {
	ServerURL string `json:"server_url"`
	Repo      string `json:"repo"`
}

// BranchesResult is the result of repos.branches and branches.list. Current
// is the branch of the workspace and is empty for repos.branches.
type BranchesResult struct {
	Branches api.List[api.Branch] `json:"branches"`
	Current  string               `json:"current,omitempty"`
}

// BranchesCreateParams are the params of branches.create. Without
// FromCommitID the branch starts at the head of the workspace.
type BranchesCreateParams struct {
	WorkspaceID  string `json:"workspace_id"`
	Name         string `json:"name"`
	FromCommitID *int64 `json:"from_commit_id,omitempty"`
	Switch       bool   `json:"switch"`
}

// BranchesSwitchParams are the params of branches.switch.
type BranchesSwitchParams struct {
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name"`
	OpID        string `json:"op_id"`
}

// Revision is one version of a file in its history (04 §12.2).
type Revision struct {
	CommitID    int64            `json:"commit_id"`
	AuthorLogin string           `json:"author_login"`
	AuthorName  string           `json:"author_name"`
	Message     string           `json:"message"`
	CreatedAt   time.Time        `json:"created_at"`
	Action      api.ChangeAction `json:"action"`
	Blob        *hash.Hash       `json:"blob"`
	Size        int64            `json:"size"`
	MovedFrom   *string          `json:"moved_from"`
}
