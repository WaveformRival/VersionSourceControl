package rpcproto_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/core/hash"
	"avcs/pkg/rpcproto"
)

// update rewrites the golden files: go test ./pkg/rpcproto -run Golden -update
var update = flag.Bool("update", false, "rewrite the golden files in testdata/rpc")

var (
	t0     = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	hA     = hash.Sum([]byte("a"))
	hB     = hash.Sum([]byte("b"))
	ivan   = api.UserShort{ID: 3, Login: "ivan", DisplayName: "Иван Петров"}
	wsID   = "6f1c2a52-0000-4000-8000-000000000001"
	i64    = func(v int64) *int64 { return &v }
	str    = func(v string) *string { return &v }
	truePt = func() *bool { v := true; return &v }
	intPt  = func(v int) *int { return &v }
)

func sampleLock() api.Lock {
	return api.Lock{
		Path: "Content/Maps/Villa.umap", Owner: ivan, WorkspaceID: wsID, WorkspaceName: "Villa (PC-07)",
		HostName: "PC-07", Branch: "main", Comment: "", CreatedAt: t0,
	}
}

func sampleCommit() api.Commit {
	return api.Commit{
		ID: 124, Branch: "main", Parents: api.List[int64]{123}, Author: ivan,
		Message: "Обновил материалы фасада", CreatedAt: t0, ChangeCount: 3, WorkspaceID: str(wsID),
	}
}

func sampleStatus() rpcproto.FileStatus {
	return rpcproto.FileStatus{
		Path: "Content/Maps/Villa.umap", AbsPath: `D:\Projects\Villa\Content\Maps\Villa.umap`,
		Local: rpcproto.LocalModified, Remote: rpcproto.RemoteCurrent, Tracked: true, Lockable: true,
		Lock: &rpcproto.FileLock{
			OwnerLogin: "ivan", OwnerName: "Иван Петров", IsMine: false, WorkspaceID: wsID, HostName: "PC-07", Since: t0,
		},
		HaveCommit: i64(120), HeadCommit: i64(124), Size: 734003200, Readonly: true,
		Conflict: &rpcproto.ConflictInfo{
			Kind: rpcproto.ConflictBothModified, ServerBlob: &hA, ServerCommit: i64(124), BaseBlob: &hB,
		},
	}
}

func sampleInfo() rpcproto.WorkspaceInfo {
	return rpcproto.WorkspaceInfo{
		ID: wsID, Name: "Villa", RootPath: `D:\Projects\Villa`, ServerURL: "https://vcs:7443", Repo: "villa-sochi",
		Branch: "main", UserLogin: "ivan", HeadCommit: i64(124), IncomingCount: 3, ChangeCount: 5, ExcludedCount: 1,
		MyLocksCount: 2, Connection: rpcproto.ConnOnline, ScanState: rpcproto.ScanIdle, LastScanAt: &t0,
		EnforceReadonly: true, LockablePatterns: api.List[string]{"*.uasset", "*.umap"},
		Problems: api.List[rpcproto.Problem]{{Path: "Content/aux.uasset", Kind: rpcproto.ProblemInvalidPath, Message: "Недопустимый путь"}},
		BusyOp:   &rpcproto.BusyOp{OpID: "op-1", Kind: rpcproto.MethodSyncRun},
	}
}

func sampleProgress() rpcproto.Progress {
	return rpcproto.Progress{
		OpID: "op-1", Stage: rpcproto.StageUpload, Message: "Отправка: Villa.umap",
		FilesDone: 3, FilesTotal: 10, BytesDone: 1048576, BytesTotal: 734003200,
	}
}

func sampleRevision() rpcproto.Revision {
	return rpcproto.Revision{
		CommitID: 124, AuthorLogin: "ivan", AuthorName: "Иван Петров", Message: "Обновил материалы", CreatedAt: t0,
		Action: api.ActionModify, Blob: &hA, Size: 1048576, MovedFrom: nil,
	}
}

// goldenCases is the list of every DTO of the protocol. The name is the file
// name in testdata/rpc; the frontend imports these files with `satisfies <Type>`.
var goldenCases = []struct {
	name  string
	value any
}{
	// Common and agent.
	{"empty", rpcproto.Empty{}},
	{"error", rpcproto.NewError(rpcproto.CodeWorkspaceBusy, "Операция уже выполняется").
		WithDetails(map[string]any{"op_id": "op-1", "kind": "sync.run"})},
	{"hello_params", rpcproto.HelloParams{Client: rpcproto.ClientDesktop, ClientVersion: "1.0.0"}},
	{"hello_result", rpcproto.HelloResult{AgentVersion: "1.0.0", Protocol: rpcproto.Protocol, PID: 1234}},
	{"settings", rpcproto.DefaultSettings()},
	{"settings_patch", rpcproto.SettingsPatch{TransferParallel: intPt(16)}},
	{"diagnostics_params", rpcproto.DiagnosticsParams{DestPath: `D:\Temp\avcs-diag.zip`}},
	{"written_path_result", rpcproto.WrittenPathResult{WrittenPath: `D:\Temp\avcs-diag.zip`}},
	{"endpoint", rpcproto.Endpoint{Pipe: `\\.\pipe\avcs-agent-S-1-5-21-1`, PID: 1234, Version: "1.0.0", Protocol: 1, StartedAt: t0}},
	{"busy_details", rpcproto.BusyDetails{OpID: "op-1", Kind: "sync.run"}},
	{"paths_details", rpcproto.PathsDetails{Paths: api.List[string]{"Content/A.uasset"}}},
	{"pending_commit_details", rpcproto.PendingCommitDetails{
		Message: "Обновил материалы", Paths: api.List[string]{"Content/A.uasset"}, Reason: "Сервер ответил статусом 503",
	}},
	{"cert_untrusted_details", rpcproto.CertUntrustedDetails{Fingerprint: "ab12", Subject: "CN=vcs", NotAfter: t0}},
	{"cert_changed_details", rpcproto.CertChangedDetails{Expected: "ab12", Actual: "cd34"}},
	{"failure", rpcproto.Failure{Path: "Content/A.uasset", Code: rpcproto.CodeFileInUse, Message: "Файл используется"}},

	// Servers and authentication.
	{"server_params", rpcproto.ServerParams{ServerURL: "https://vcs:7443"}},
	{"auth_servers_result", rpcproto.AuthServersResult{Servers: api.List[rpcproto.AuthServer]{
		{URL: "https://vcs:7443", Name: "Studio VCS", ServerID: "uuid", Login: "ivan", State: rpcproto.ConnOnline,
			User: &api.User{ID: 3, Login: "ivan", DisplayName: "Иван Петров", CreatedAt: t0}},
		{URL: "https://new:7443", State: rpcproto.ConnAuthRequired},
	}}},
	{"auth_probe_result", rpcproto.AuthProbeResult{
		ServerInfo: api.ServerInfo{Product: "AVCS", Version: "1.0.0", APIVersion: 1, MinClientVersion: "1.0.0",
			ServerID: "uuid", ServerName: "Studio VCS", Time: t0},
		Cert: rpcproto.CertInfo{Fingerprint: "ab12", Subject: "CN=vcs", NotAfter: t0, Trusted: false, PinnedFingerprint: "cd34"},
	}},
	{"trust_cert_params", rpcproto.TrustCertParams{ServerURL: "https://vcs:7443", Fingerprint: "ab12"}},
	{"auth_login_params", rpcproto.AuthLoginParams{ServerURL: "https://vcs:7443", Login: "ivan", Password: "secret"}},
	{"auth_login_result", rpcproto.AuthLoginResult{User: api.User{ID: 3, Login: "ivan", DisplayName: "Иван Петров", CreatedAt: t0}}},
	{"auth_change_password_params", rpcproto.AuthChangePasswordParams{ServerURL: "https://vcs:7443", OldPassword: "a", NewPassword: "b"}},
	{"server_call_params", rpcproto.ServerCallParams{
		ServerURL: "https://vcs:7443", Method: "GET", Path: "/api/v1/admin/status",
		Query: map[string]string{"limit": "20"}, Body: json.RawMessage(`{"kind":"gc"}`),
	}},
	{"server_call_result", rpcproto.ServerCallResult{Status: 200, Body: json.RawMessage(`{"users":[]}`)}},
	{"repos_result", rpcproto.ReposResult{Repos: api.List[api.Repo]{{
		ID: 1, Name: "villa-sochi", DefaultBranch: "main", CreatedAt: t0, MyRole: api.RoleWriter,
		Settings: api.RepoSettings{LockablePatterns: api.List[string]{"*.uasset"}, EnforceReadonly: true, MaxFileSizeMB: 51200},
	}}}},
	{"repos_branches_params", rpcproto.ReposBranchesParams{ServerURL: "https://vcs:7443", Repo: "villa-sochi"}},
	{"branches_result", rpcproto.BranchesResult{
		Branches: api.List[api.Branch]{{Name: "main", HeadCommitID: 124, IsDefault: true, CreatedAt: t0, CreatedBy: ivan}},
		Current:  "main",
	}},

	// Workspaces.
	{"workspace_info", sampleInfo()},
	{"workspace_info_new", rpcproto.WorkspaceInfo{
		ID: wsID, Name: "Villa", RootPath: `D:\Projects\Villa`, ServerURL: "https://vcs:7443", Repo: "villa-sochi",
		Branch: "main", UserLogin: "ivan", Connection: rpcproto.ConnOffline, ScanState: rpcproto.ScanScanning,
	}},
	{"workspaces_result", rpcproto.WorkspacesResult{Workspaces: api.List[rpcproto.WorkspaceInfo]{sampleInfo()}}},
	{"workspace_create_params", rpcproto.WorkspaceCreateParams{
		ServerURL: "https://vcs:7443", Repo: "villa-sochi", Branch: "main", RootPath: `D:\Projects\Villa`,
		Name: "Villa", Mode: rpcproto.ModeClone, OpID: "op-1",
	}},
	{"workspace_create_result", rpcproto.WorkspaceCreateResult{
		WorkspaceInfo: sampleInfo(), Warnings: api.List[string]{rpcproto.WarningNetworkDrive},
	}},
	{"adopt_preview_result", rpcproto.AdoptPreviewResult{Matching: 100, Differing: 3, LocalOnly: 5, ServerOnly: 2, UploadBytesEstimate: 1048576}},
	{"workspace_find_params", rpcproto.WorkspaceFindParams{Path: "D:/Projects/Villa/Content/A.uasset"}},
	{"workspace_id_params", rpcproto.WorkspaceIDParams{WorkspaceID: wsID}},
	{"workspace_refresh_params", rpcproto.WorkspaceRefreshParams{WorkspaceID: wsID, Paths: api.List[string]{"Content"}, Rehash: true, OpID: "op-1"}},
	{"workspace_remove_params", rpcproto.WorkspaceRemoveParams{WorkspaceID: wsID, DeleteFiles: false}},

	// Status and changes.
	{"file_status", sampleStatus()},
	{"file_status_untracked", rpcproto.FileStatus{
		Path: "Content/__ExternalActors__/Maps/L1/A/BC/0123.uasset", AbsPath: `D:\Projects\Villa\Content\__ExternalActors__\Maps\L1\A\BC\0123.uasset`,
		Local: rpcproto.LocalAdded, Remote: rpcproto.RemoteNone, Lockable: true, Size: 2048,
		OFPA: &rpcproto.OFPA{Level: "/Game/Maps/L1"},
	}},
	{"status_params", rpcproto.StatusParams{
		WorkspaceID: wsID, Paths: api.List[string]{"Content/Maps"}, Recursive: truePt(), OnlyInteresting: true,
		IncludeHistory: true, HistoryLimit: 50,
	}},
	{"status_result", rpcproto.StatusResult{
		Files:   api.List[rpcproto.FileStatus]{sampleStatus()},
		Dirs:    api.List[rpcproto.Dir]{{Path: "Content/Maps", Name: "Maps"}},
		History: map[string]api.List[rpcproto.Revision]{"Content/Maps/Villa.umap": {sampleRevision()}},
	}},
	{"revision", sampleRevision()},
	{"revision_moved", rpcproto.Revision{
		CommitID: 100, AuthorLogin: "ivan", AuthorName: "Иван Петров", Message: "Перенос", CreatedAt: t0,
		Action: api.ActionAdd, Blob: &hB, Size: 1000, MovedFrom: str("Content/Old/Lamp.uasset"),
	}},
	{"changes_result", rpcproto.ChangesResult{
		Changes: api.List[rpcproto.FileStatus]{sampleStatus()}, Excluded: api.List[rpcproto.FileStatus]{},
		Conflicts: api.List[rpcproto.FileStatus]{sampleStatus()},
	}},
	{"incoming_result", rpcproto.IncomingResult{HeadCommit: i64(124), Items: api.List[rpcproto.IncomingItem]{
		{Path: "Content/A.uasset", Action: api.ActionModify, Size: 1024, CommitID: 124, Conflict: false},
	}}},
	{"sync_params", rpcproto.SyncParams{WorkspaceID: wsID, Paths: api.List[string]{"Content"}, ToCommit: i64(100), OpID: "op-1"}},
	{"sync_result", rpcproto.SyncResult{
		Downloaded: 10, Deleted: 2, Bytes: 1048576, Conflicts: api.List[string]{"Config/DefaultEngine.ini"},
		Failed:     api.List[rpcproto.Failure]{{Path: "Content/B.uasset", Code: rpcproto.CodeFileInUse, Message: "Файл используется"}},
		HeadCommit: i64(124), UpToDate: false,
	}},
	{"commit_params", rpcproto.CommitParams{
		WorkspaceID: wsID, Paths: api.List[string]{"Content"}, Message: "Обновил материалы",
		KeepLocks: api.List[string]{"Content/Maps/Villa.umap"}, OpID: "op-1",
	}},
	{"commit_result", rpcproto.CommitResult{
		Commit: ptr(sampleCommit()), ReleasedLocks: api.List[string]{"Content/Maps/Villa.umap"}, UploadedBytes: 1048576, DedupBytes: 2097152,
	}},
	{"commit_result_nothing", rpcproto.CommitResult{ReleasedLocks: api.List[string]{"Content/Maps/Villa.umap"}}},
	{"discard_pending_result", rpcproto.DiscardPendingResult{Discarded: true}},

	// Locks.
	{"locks_list_params", rpcproto.LocksListParams{WorkspaceID: wsID, MineOnly: true, Prefix: "Content/"}},
	{"locks_acquire_params", rpcproto.LocksAcquireParams{WorkspaceID: wsID, Paths: api.List[string]{"Content/Maps/Villa.umap"}, Comment: "Правки света"}},
	{"locks_release_params", rpcproto.LocksReleaseParams{WorkspaceID: wsID, Paths: api.List[string]{"Content/Maps/Villa.umap"}, AllowModified: true, ForceOthers: false}},
	{"locks_result", api.LocksResponse{Locks: api.List[api.Lock]{sampleLock()}}},
	{"locks_release_result", api.ReleaseLocksResponse{Released: api.List[string]{"A"}, NotOwned: api.List[string]{}}},

	// Reverting, conflicts, history.
	{"revert_params", rpcproto.RevertParams{WorkspaceID: wsID, Paths: api.List[string]{"Content"}, DeleteAdded: true, ReleaseLocks: truePt(), OpID: "op-1"}},
	{"revert_result", rpcproto.RevertResult{Reverted: api.List[string]{"Content/A.uasset"}, Failed: api.List[rpcproto.Failure]{}}},
	{"paths_params", rpcproto.PathsParams{WorkspaceID: wsID, Paths: api.List[string]{"Content/A.uasset"}}},
	{"resolve_params", rpcproto.ResolveParams{WorkspaceID: wsID, Paths: api.List[string]{"Config/DefaultEngine.ini"}, Resolution: rpcproto.ResolveTheirs, OpID: "op-1"}},
	{"resolve_result", rpcproto.ResolveResult{Resolved: api.List[string]{"Config/DefaultEngine.ini"}, Failed: api.List[rpcproto.Failure]{}}},
	{"history_list_params", rpcproto.HistoryListParams{WorkspaceID: wsID, Path: "Content/A.uasset", Branch: "main", Before: i64(101), Limit: 50}},
	{"history_list_result", rpcproto.HistoryListResult{Commits: api.List[api.Commit]{sampleCommit()}, NextBefore: i64(100), HaveCommit: i64(120)}},
	{"history_commit_params", rpcproto.HistoryCommitParams{WorkspaceID: wsID, CommitID: 124, Offset: 0, Limit: 1000}},
	{"history_commit_result", rpcproto.HistoryCommitResult{Commit: sampleCommit(), Changes: api.List[api.Change]{
		{Path: "Content/A.uasset", Action: api.ActionModify, OldBlob: &hA, NewBlob: &hB, Size: 1024},
	}, Total: 1}},
	{"export_revision_params", rpcproto.ExportRevisionParams{WorkspaceID: wsID, Path: "Content/A.uasset", CommitID: 120, DestPath: `D:\Temp\A.uasset`, OpID: "op-1"}},

	// Branches.
	{"branches_create_params", rpcproto.BranchesCreateParams{WorkspaceID: wsID, Name: "dev", FromCommitID: i64(124), Switch: true}},
	{"branches_switch_params", rpcproto.BranchesSwitchParams{WorkspaceID: wsID, Name: "dev", OpID: "op-1"}},
	{"branch", api.Branch{Name: "dev", HeadCommitID: 124, CreatedAt: t0, CreatedBy: ivan}},

	// Operations and events.
	{"progress", sampleProgress()},
	{"op_cancel_params", rpcproto.OpCancelParams{OpID: "op-1"}},
	{"ops_result", rpcproto.OpsResult{Ops: api.List[rpcproto.OpInfo]{
		{OpID: "op-1", Kind: rpcproto.MethodSyncRun, WorkspaceID: wsID, StartedAt: t0, Progress: ptr(sampleProgress())},
		{OpID: "op-2", Kind: rpcproto.MethodCommitCreate, WorkspaceID: wsID, StartedAt: t0},
	}}},
	{"subscribe_params", rpcproto.SubscribeParams{WorkspaceIDs: api.List[string]{wsID}}},
	{"event_workspace_changed", rpcproto.WorkspaceChanged{WorkspaceID: wsID, Paths: []string{"Content/A.uasset"}, Reason: rpcproto.ReasonCommit}},
	{"event_workspace_changed_all", rpcproto.WorkspaceChanged{WorkspaceID: wsID, Reason: rpcproto.ReasonScan}},
	{"event_connection", rpcproto.ConnectionChanged{ServerURL: "https://vcs:7443", State: rpcproto.ConnOffline}},
	{"event_op_finished", rpcproto.OpFinished{OpID: "op-1", Kind: rpcproto.MethodSyncRun, WorkspaceID: wsID, OK: true}},
	{"event_op_finished_failed", rpcproto.OpFinished{
		OpID: "op-1", Kind: rpcproto.MethodSyncRun, WorkspaceID: wsID, OK: false,
		Error: rpcproto.NewError(rpcproto.CodeCanceled, "Операция отменена"),
	}},
	{"event_server_event", rpcproto.ServerEvent{ServerURL: "https://vcs:7443", Event: api.Event{
		ID: 98766, Type: api.EventBranchDeleted, Repo: "villa-sochi", At: t0, Data: json.RawMessage(`{"branch":"dev"}`),
	}}},
	{"event_notification", rpcproto.Notification{Kind: rpcproto.NotifyCommit, Title: "Новый коммит", Text: "Иван: Обновил материалы", WorkspaceID: wsID}},
	{"event_notification_server", rpcproto.Notification{Kind: rpcproto.NotifySyncFailed, Title: "Ошибка", Text: "Не удалось"}},
}

func ptr[T any](v T) *T { return &v }

func goldenDir() string { return filepath.Join("testdata", "rpc") }

func encodeGolden(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, json.Indent(&out, raw, "", "  "))
	out.WriteByte('\n')
	return out.Bytes()
}

func TestGoldenDTOs(t *testing.T) {
	names := map[string]bool{}
	for _, c := range goldenCases {
		require.False(t, names[c.name], "duplicate case %s", c.name)
		names[c.name] = true
		t.Run(c.name, func(t *testing.T) {
			got := encodeGolden(t, c.value)
			file := filepath.Join(goldenDir(), c.name+".json")
			if *update {
				require.NoError(t, os.MkdirAll(goldenDir(), 0o750))
				require.NoError(t, os.WriteFile(file, got, 0o600))
			}
			want, err := os.ReadFile(file) //nolint:gosec // G304: a fixed test directory
			require.NoError(t, err, "run: go test ./pkg/rpcproto -run Golden -update")
			require.Equal(t, normalize(want), normalize(got), "%s differs from the golden file", file)

			// The golden JSON decodes strictly into the same type and encodes to the same JSON.
			ptr := reflect.New(reflect.TypeOf(c.value))
			dec := json.NewDecoder(bytes.NewReader(want))
			dec.DisallowUnknownFields()
			require.NoError(t, dec.Decode(ptr.Interface()))
			require.Equal(t, normalize(want), normalize(encodeGolden(t, ptr.Elem().Interface())))
		})
	}

	// No stale golden files: every file belongs to a case.
	entries, err := os.ReadDir(goldenDir())
	require.NoError(t, err)
	for _, e := range entries {
		name := e.Name()
		if name == "error_codes.json" {
			continue
		}
		require.True(t, names[name[:len(name)-len(".json")]], "file %s has no test case", name)
	}
}

// normalize makes the comparison independent of the line endings that git may convert.
func normalize(b []byte) string {
	return string(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
}

func TestGoldenErrorCodes(t *testing.T) {
	got := encodeGolden(t, rpcproto.Codes())
	file := filepath.Join(goldenDir(), "error_codes.json")
	if *update {
		require.NoError(t, os.MkdirAll(goldenDir(), 0o750))
		require.NoError(t, os.WriteFile(file, got, 0o600))
	}
	want, err := os.ReadFile(file) //nolint:gosec // G304: a fixed test directory
	require.NoError(t, err, "run: go test ./pkg/rpcproto -run Golden -update")
	require.Equal(t, normalize(want), normalize(got))

	var codes []string
	require.NoError(t, json.Unmarshal(want, &codes))
	sorted := append([]string(nil), codes...)
	sort.Strings(sorted)
	for i := 1; i < len(sorted); i++ {
		require.NotEqual(t, sorted[i-1], sorted[i], "duplicate code")
	}
	require.Contains(t, codes, "CANCELLED") //nolint:misspell // contract spelling
	require.Contains(t, codes, "LOCKED_BY_OTHER")
}

// TestGoldenCoversNullableFields pins null and [] in the golden JSON: they are part of the contract.
// The frontend types are number | null and so on, so a field must not silently turn into omitted.
func TestGoldenCoversNullableFields(t *testing.T) {
	raw := string(encodeGolden(t, rpcproto.FileStatus{}))
	for _, field := range []string{`"lock": null`, `"have_commit": null`, `"head_commit": null`, `"conflict": null`} {
		require.Contains(t, raw, field)
	}
	require.NotContains(t, raw, `"ofpa"`)

	raw = string(encodeGolden(t, rpcproto.WorkspaceInfo{}))
	for _, field := range []string{`"head_commit": null`, `"last_scan_at": null`, `"busy_op": null`, `"problems": []`, `"lockable_patterns": []`} {
		require.Contains(t, raw, field)
	}

	raw = string(encodeGolden(t, rpcproto.CommitResult{}))
	require.Contains(t, raw, `"commit": null`)
	require.Contains(t, raw, `"released_locks": []`)
}
