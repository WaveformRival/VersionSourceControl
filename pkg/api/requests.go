package api

import "time"

// Names of the HTTP headers of the API.
const (
	// HeaderClient carries "avcs-agent/<semver> windows".
	HeaderClient = "X-AVCS-Client"
	// HeaderRequestID carries the request id; the server always sets it in the response.
	HeaderRequestID = "X-Request-ID"
	// HeaderCompression carries the compression code of a chunk body: 0 or 1.
	HeaderCompression = "X-AVCS-Compression"
	// HeaderRawSize carries the uncompressed size of a chunk.
	HeaderRawSize = "X-AVCS-Raw-Size"
	// HeaderWorkspaces carries a comma-separated list of workspace ids on the events connection.
	HeaderWorkspaces = "X-AVCS-Workspaces"
)

// APIVersion is the version of the REST API: the number in the path /api/v1.
const APIVersion = 1

// ServerInfo is the response of GET /server/info (03 §4).
type ServerInfo struct {
	Product          string    `json:"product"`
	Version          string    `json:"version"`
	APIVersion       int       `json:"api_version"`
	MinClientVersion string    `json:"min_client_version"`
	ServerID         string    `json:"server_id"`
	ServerName       string    `json:"server_name"`
	Time             time.Time `json:"time"`
}

// LoginRequest is the body of POST /auth/login.
type LoginRequest struct {
	Login      string `json:"login"`
	Password   string `json:"password"`
	DeviceName string `json:"device_name"`
}

// LoginResponse is the response of POST /auth/login.
type LoginResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	User      User      `json:"user"`
}

// ChangePasswordRequest is the body of POST /me/password.
type ChangePasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// UsersShortResponse is the response of GET /users.
type UsersShortResponse struct {
	Users List[UserShort] `json:"users"`
}

// UsersResponse is the response of GET /admin/users.
type UsersResponse struct {
	Users List[User] `json:"users"`
}

// CreateUserRequest is the body of POST /admin/users.
type CreateUserRequest struct {
	Login              string `json:"login"`
	DisplayName        string `json:"display_name"`
	Email              string `json:"email"`
	Password           string `json:"password"`
	IsAdmin            bool   `json:"is_admin"`
	MustChangePassword bool   `json:"must_change_password"`
}

// UpdateUserRequest is the body of PATCH /admin/users/{id}; absent fields stay unchanged.
type UpdateUserRequest struct {
	DisplayName *string `json:"display_name,omitempty"`
	Email       *string `json:"email,omitempty"`
	IsAdmin     *bool   `json:"is_admin,omitempty"`
	Disabled    *bool   `json:"disabled,omitempty"`
}

// SetPasswordRequest is the body of POST /admin/users/{id}/password.
type SetPasswordRequest struct {
	NewPassword        string `json:"new_password"`
	MustChangePassword bool   `json:"must_change_password"`
}

// ReposResponse is the response of GET /repos.
type ReposResponse struct {
	Repos List[Repo] `json:"repos"`
}

// CreateRepoRequest is the body of POST /repos. Absent DefaultBranch and
// Settings select the defaults.
type CreateRepoRequest struct {
	Name          string        `json:"name"`
	Description   string        `json:"description"`
	DefaultBranch string        `json:"default_branch,omitempty"`
	Settings      *RepoSettings `json:"settings,omitempty"`
}

// UpdateRepoRequest is the body of PATCH /repos/{repo}; absent fields stay unchanged.
type UpdateRepoRequest struct {
	Description   *string       `json:"description,omitempty"`
	DefaultBranch *string       `json:"default_branch,omitempty"`
	Settings      *RepoSettings `json:"settings,omitempty"`
}

// ArchiveRequest is the body of POST /repos/{repo}/archive.
type ArchiveRequest struct {
	Archived bool `json:"archived"`
}

// Member is a participant of a repository.
type Member struct {
	User UserShort `json:"user"`
	Role Role      `json:"role"`
}

// MembersResponse is the response of GET /repos/{repo}/members.
type MembersResponse struct {
	Members List[Member] `json:"members"`
}

// SetMemberRequest is the body of PUT /repos/{repo}/members/{user_id}.
type SetMemberRequest struct {
	Role Role `json:"role"`
}

// BranchesResponse is the response of GET /repos/{repo}/branches.
type BranchesResponse struct {
	Branches List[Branch] `json:"branches"`
}

// CreateBranchRequest is the body of POST /repos/{repo}/branches.
type CreateBranchRequest struct {
	Name         string `json:"name"`
	FromCommitID int64  `json:"from_commit_id"`
}

// UpdateBranchRequest is the body of PATCH /repos/{repo}/branches/{branch}.
type UpdateBranchRequest struct {
	Protected bool `json:"protected"`
}

// RegisterWorkspaceRequest is the body of POST /repos/{repo}/workspaces.
type RegisterWorkspaceRequest struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	HostName string `json:"host_name"`
	RootPath string `json:"root_path"`
	Branch   string `json:"branch"`
}

// UpdateWorkspaceRequest is the body of PATCH /repos/{repo}/workspaces/{id}.
type UpdateWorkspaceRequest struct {
	Name   *string `json:"name,omitempty"`
	Branch *string `json:"branch,omitempty"`
}

// WorkspacesResponse is the response of GET /repos/{repo}/workspaces.
type WorkspacesResponse struct {
	Workspaces List[Workspace] `json:"workspaces"`
}
