package api

import "avcs/pkg/core/hash"

// LocksResponse is the response of GET /repos/{repo}/locks and POST /repos/{repo}/locks.
type LocksResponse struct {
	Locks List[Lock] `json:"locks"`
}

// LockItem is a file to lock. BaseBlob is the version the client has; it is
// null when the file does not exist yet.
type LockItem struct {
	Path     string     `json:"path"`
	BaseBlob *hash.Hash `json:"base_blob"`
}

// AcquireLocksRequest is the body of POST /repos/{repo}/locks.
type AcquireLocksRequest struct {
	WorkspaceID string         `json:"workspace_id"`
	Branch      string         `json:"branch"`
	Comment     string         `json:"comment"`
	Items       List[LockItem] `json:"items"`
}

// NotAtHeadItem describes a file whose locked version is not the head (details of NOT_AT_HEAD).
type NotAtHeadItem struct {
	Path       string     `json:"path"`
	HeadBlob   *hash.Hash `json:"head_blob"`
	HeadCommit *int64     `json:"head_commit"`
}

// ReleaseLocksRequest is the body of POST /repos/{repo}/locks/release.
type ReleaseLocksRequest struct {
	Paths List[string] `json:"paths"`
	// Force also releases the locks of other users; it needs the maintainer role.
	Force bool `json:"force"`
}

// ReleaseLocksResponse is the response of POST /repos/{repo}/locks/release.
type ReleaseLocksResponse struct {
	Released List[string] `json:"released"`
	NotOwned List[string] `json:"not_owned"`
}
