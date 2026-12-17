package api

import "time"

// AdminRepoStatus is the per-repository part of AdminStatus.
type AdminRepoStatus struct {
	Name         string `json:"name"`
	CommitCount  int64  `json:"commit_count"`
	StorageBytes int64  `json:"storage_bytes"`
	Locks        int64  `json:"locks"`
}

// AdminStatus is the response of GET /admin/status.
type AdminStatus struct {
	Version        string                `json:"version"`
	UptimeSec      int64                 `json:"uptime_sec"`
	DataDir        string                `json:"data_dir"`
	DBSizeBytes    int64                 `json:"db_size_bytes"`
	ObjectsBytes   int64                 `json:"objects_bytes"`
	DiskFreeBytes  int64                 `json:"disk_free_bytes"`
	DiskTotalBytes int64                 `json:"disk_total_bytes"`
	Users          int64                 `json:"users"`
	Repos          List[AdminRepoStatus] `json:"repos"`
	JobsRunning    List[Job]             `json:"jobs_running"`
	BackupEnabled  bool                  `json:"backup_enabled"` // backup.dest is set
}

// AuditEntry is a record of the audit log. User is null for actions without a user.
type AuditEntry struct {
	ID        int64      `json:"id"`
	User      *UserShort `json:"user"`
	Action    string     `json:"action"`
	Target    string     `json:"target"`
	Details   Object     `json:"details"`
	IP        string     `json:"ip"`
	CreatedAt time.Time  `json:"created_at"`
}

// AuditResponse is the response of GET /admin/audit. NextBefore is null on the last page.
type AuditResponse struct {
	Entries    List[AuditEntry] `json:"entries"`
	NextBefore *int64           `json:"next_before"`
}

// CreateJobRequest is the body of POST /admin/jobs.
type CreateJobRequest struct {
	Kind JobKind `json:"kind"`
}

// JobsResponse is the response of GET /admin/jobs.
type JobsResponse struct {
	Jobs List[Job] `json:"jobs"`
}
