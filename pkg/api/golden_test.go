package api_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
)

var (
	h1 = strings.Repeat("ab", 32)
	h2 = strings.Repeat("cd", 32)
)

// golden decodes doc strictly (an unknown field is an error, so the structure
// has no missing fields), encodes it again and requires the same JSON, so the
// field names, null and empty values are exactly those of the document.
func golden[T any](t *testing.T, doc string) T {
	t.Helper()
	var v T
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(&v), "decode %s", doc)
	out, err := json.Marshal(v)
	require.NoError(t, err)
	require.JSONEq(t, doc, string(out))
	return v
}

func TestGoldenCommonObjects(t *testing.T) {
	t.Run("UserShort", func(t *testing.T) {
		golden[api.UserShort](t, `{"id":3,"login":"ivan","display_name":"Иван Петров"}`)
	})
	t.Run("User", func(t *testing.T) {
		u := golden[api.User](t, `{"id":3,"login":"ivan","display_name":"Иван Петров","email":"",
			"is_admin":false,"disabled":false,"must_change_password":false,"created_at":"2026-12-15T10:00:00Z"}`)
		require.Equal(t, api.UserShort{ID: 3, Login: "ivan", DisplayName: "Иван Петров"}, u.Short())
	})
	t.Run("Repo without stats", func(t *testing.T) {
		r := golden[api.Repo](t, `{"id":1,"name":"villa-sochi","description":"","default_branch":"main",
			"archived":false,"created_at":"2026-12-15T10:00:00Z","my_role":"writer",
			"settings":{"lockable_patterns":[],"text_patterns":[],"enforce_readonly":true,"max_file_size_mb":51200}}`)
		require.Nil(t, r.Stats)
		require.Equal(t, api.RoleWriter, r.MyRole)
	})
	t.Run("Repo with stats", func(t *testing.T) {
		r := golden[api.Repo](t, `{"id":1,"name":"villa-sochi","description":"","default_branch":"main",
			"archived":false,"created_at":"2026-12-15T10:00:00Z","my_role":"admin",
			"settings":{"lockable_patterns":["*.uasset"],"text_patterns":["*.ini"],"enforce_readonly":true,"max_file_size_mb":51200},
			"stats":{"commit_count":124,"storage_bytes":123456789}}`)
		require.NotNil(t, r.Stats)
		require.EqualValues(t, 124, r.Stats.CommitCount)
	})
	t.Run("Branch", func(t *testing.T) {
		golden[api.Branch](t, `{"name":"main","head_commit_id":124,"protected":false,"is_default":true,
			"created_at":"2026-12-15T10:00:00Z",
			"created_by":{"id":3,"login":"ivan","display_name":"Иван Петров"}}`)
	})
	t.Run("Commit", func(t *testing.T) {
		c := golden[api.Commit](t, `{"id":124,"branch":"main","parents":[123],
			"author":{"id":3,"login":"ivan","display_name":"Иван Петров"},
			"message":"Обновил материалы фасада","created_at":"2026-12-15T10:00:00Z","change_count":3,
			"workspace_id":"6f1c0000-0000-4000-8000-000000000000"}`)
		require.NotNil(t, c.WorkspaceID)
		require.Nil(t, c.PathChange)
	})
	t.Run("Commit 0 has no workspace and no parents", func(t *testing.T) {
		golden[api.Commit](t, `{"id":0,"branch":"main","parents":[],
			"author":{"id":1,"login":"admin","display_name":"Admin"},
			"message":"Repository created","created_at":"2026-12-15T10:00:00Z","change_count":0,
			"workspace_id":null}`)
	})
	t.Run("Commit with path_change", func(t *testing.T) {
		golden[api.Commit](t, `{"id":124,"branch":"main","parents":[123],
			"author":{"id":3,"login":"ivan","display_name":"Иван Петров"},
			"message":"m","created_at":"2026-12-15T10:00:00Z","change_count":1,"workspace_id":null,
			"path_change":{"path":"A.uasset","action":"add","old_blob":null,"new_blob":"`+h1+`","size":1,"moved_from":null}}`)
	})
	t.Run("Change modify", func(t *testing.T) {
		golden[api.Change](t, `{"path":"Content/Mat/M_Facade.uasset","action":"modify",
			"old_blob":"`+h1+`","new_blob":"`+h2+`","size":1048576,"moved_from":null}`)
	})
	t.Run("Change delete and move", func(t *testing.T) {
		golden[api.Change](t, `{"path":"Content/Old/Lamp.uasset","action":"delete",
			"old_blob":"`+h1+`","new_blob":null,"size":0,"moved_from":null}`)
		golden[api.Change](t, `{"path":"Content/New/Lamp.uasset","action":"add",
			"old_blob":null,"new_blob":"`+h1+`","size":1000,"moved_from":"Content/Old/Lamp.uasset"}`)
	})
	t.Run("Conflict", func(t *testing.T) {
		golden[api.Conflict](t, `{"path":"Config/DefaultEngine.ini","kind":"OUT_OF_DATE",
			"head_blob":"`+h1+`","head_commit":123,
			"head_author":{"id":3,"login":"ivan","display_name":"Иван Петров"}}`)
	})
	t.Run("Conflict without head", func(t *testing.T) {
		golden[api.Conflict](t, `{"path":"A.uasset","kind":"DELETED_ON_SERVER",
			"head_blob":null,"head_commit":null,"head_author":null}`)
	})
	t.Run("Lock", func(t *testing.T) {
		golden[api.Lock](t, `{"path":"Content/Maps/Villa.umap",
			"owner":{"id":3,"login":"ivan","display_name":"Иван Петров"},"workspace_id":"6f1c",
			"workspace_name":"Villa (PC-07)","host_name":"PC-07","branch":"main","comment":"",
			"created_at":"2026-12-15T10:00:00Z"}`)
	})
	t.Run("Workspace", func(t *testing.T) {
		w := golden[api.Workspace](t, `{"id":"6f1c","name":"Villa","host_name":"PC-07",
			"root_path":"D:\\Projects\\Villa","branch":"main",
			"owner":{"id":3,"login":"ivan","display_name":"Иван Петров"},
			"created_at":"2026-12-15T10:00:00Z","last_seen_at":"2026-12-15T10:05:00Z"}`)
		require.Equal(t, `D:\Projects\Villa`, w.RootPath)
	})
	t.Run("Job running", func(t *testing.T) {
		golden[api.Job](t, `{"id":7,"kind":"gc","status":"running",
			"started_by":{"id":3,"login":"ivan","display_name":"Иван Петров"},
			"started_at":"2026-12-15T10:00:00Z","finished_at":null,"result":{}}`)
	})
	t.Run("Job finished", func(t *testing.T) {
		j := golden[api.Job](t, `{"id":7,"kind":"fsck","status":"succeeded","started_by":null,
			"started_at":"2026-12-15T10:00:00Z","finished_at":"2026-12-15T10:01:00Z","result":{"checked":5}}`)
		require.NotNil(t, j.FinishedAt)
	})
}

func TestTimeKeepsNanosecondsInUTC(t *testing.T) {
	const doc = `{"id":3,"login":"ivan","display_name":"I","email":"","is_admin":false,"disabled":false,
		"must_change_password":false,"created_at":"2026-12-15T10:00:00.123456789Z"}`
	u := golden[api.User](t, doc)
	require.Equal(t, 123456789, u.CreatedAt.Nanosecond())
}

func TestNilCollectionsEncodeAsEmpty(t *testing.T) {
	out, err := json.Marshal(api.ReposResponse{})
	require.NoError(t, err)
	require.JSONEq(t, `{"repos":[]}`, string(out))

	out, err = json.Marshal(api.Job{})
	require.NoError(t, err)
	require.Contains(t, string(out), `"result":{}`)

	out, err = json.Marshal(api.Commit{})
	require.NoError(t, err)
	require.Contains(t, string(out), `"parents":[]`)
}

func TestGoldenServerAndAuth(t *testing.T) {
	golden[api.ServerInfo](t, `{"product":"AVCS","version":"1.0.0","api_version":1,"min_client_version":"1.0.0",
		"server_id":"uuid","server_name":"Studio VCS","time":"2026-12-15T10:00:00Z"}`)
	golden[api.LoginRequest](t, `{"login":"ivan","password":"x","device_name":"PC-07 / avcs-agent"}`)
	golden[api.LoginResponse](t, `{"token":"avcs_abc","expires_at":"2026-12-16T10:00:00Z","user":
		{"id":3,"login":"ivan","display_name":"Иван Петров","email":"","is_admin":false,"disabled":false,
		"must_change_password":false,"created_at":"2026-12-15T10:00:00Z"}}`)
	golden[api.ChangePasswordRequest](t, `{"old_password":"a","new_password":"b"}`)
	golden[api.UsersShortResponse](t, `{"users":[{"id":3,"login":"ivan","display_name":"Иван Петров"}]}`)
	golden[api.CreateUserRequest](t, `{"login":"ivan","display_name":"Иван","email":"","password":"p",
		"is_admin":false,"must_change_password":true}`)
	golden[api.SetPasswordRequest](t, `{"new_password":"p","must_change_password":false}`)
}

func TestUpdateRequestsKeepAbsentFieldsOut(t *testing.T) {
	golden[api.UpdateUserRequest](t, `{"disabled":true}`)
	golden[api.UpdateUserRequest](t, `{"display_name":"A","email":"","is_admin":false,"disabled":false}`)
	golden[api.UpdateRepoRequest](t, `{"description":""}`)
	golden[api.UpdateWorkspaceRequest](t, `{"branch":"dev"}`)
}

func TestGoldenReposAndBranches(t *testing.T) {
	golden[api.CreateRepoRequest](t, `{"name":"villa","description":""}`)
	golden[api.CreateRepoRequest](t, `{"name":"villa","description":"d","default_branch":"main",
		"settings":{"lockable_patterns":[],"text_patterns":[],"enforce_readonly":false,"max_file_size_mb":10}}`)
	golden[api.ArchiveRequest](t, `{"archived":true}`)
	golden[api.MembersResponse](t, `{"members":[{"user":{"id":3,"login":"ivan","display_name":"Иван Петров"},"role":"writer"}]}`)
	golden[api.SetMemberRequest](t, `{"role":"maintainer"}`)
	golden[api.CreateBranchRequest](t, `{"name":"dev","from_commit_id":5}`)
	golden[api.UpdateBranchRequest](t, `{"protected":true}`)
	golden[api.RegisterWorkspaceRequest](t, `{"id":"6f1c","name":"Villa","host_name":"PC-07","root_path":"D:\\P","branch":"main"}`)
}

func TestGoldenChunksAndBlobs(t *testing.T) {
	golden[api.HashesRequest](t, `{"hashes":["`+h1+`","`+h2+`"]}`)
	golden[api.MissingResponse](t, `{"missing":[]}`)
	golden[api.PutChunkResponse](t, `{"hash":"`+h1+`","created":true}`)
	golden[api.BatchUploadResponse](t, `{"created":12,"existed":3}`)
	golden[api.RegisterBlobsRequest](t, `{"blobs":[{"hash":"`+h1+`","size":3,"chunks":[{"h":"`+h2+`","s":3}]}]}`)
	golden[api.RegisterBlobsResponse](t, `{"created":["`+h1+`"],"existed":[]}`)
	golden[api.ManifestsResponse](t, `{"manifests":[{"hash":"`+h1+`","size":3,
		"chunks":[{"h":"`+h2+`","s":3,"z":2,"c":1}]}]}`)
}

func TestGoldenCommits(t *testing.T) {
	// The request example of 03 §10 without the comments.
	golden[api.CreateCommitRequest](t, `{
		"request_id":"3d1e0c0e-0000-4000-8000-000000000000","branch":"main","workspace_id":"6f1c",
		"message":"Обновил материалы фасада","release_locks":true,"keep_locks":[],
		"changes":[
		 {"path":"Content/Maps/Villa.umap","action":"modify","base_blob":"`+h1+`","new_blob":"`+h2+`","size":734003200},
		 {"path":"Content/Props/Chair.uasset","action":"add","base_blob":null,"new_blob":"`+h2+`","size":2048000},
		 {"path":"Content/Old/Lamp.uasset","action":"delete","base_blob":"`+h1+`"},
		 {"path":"Content/New/Lamp.uasset","action":"add","base_blob":null,"new_blob":"`+h2+`","size":1000,
		  "moved_from":"Content/Old/Lamp.uasset"}]}`)
	golden[api.CreateCommitResponse](t, `{"commit":{"id":124,"branch":"main","parents":[123],
		"author":{"id":3,"login":"ivan","display_name":"Иван Петров"},"message":"m",
		"created_at":"2026-12-15T10:00:00Z","change_count":3,"workspace_id":"6f1c"},
		"released_locks":["Content/Maps/Villa.umap"]}`)
	golden[api.CommitsResponse](t, `{"commits":[],"next_before":null}`)
	golden[api.CommitsResponse](t, `{"commits":[],"next_before":101}`)
	golden[api.ChangesResponse](t, `{"changes":[],"total":51234}`)
	golden[api.TreeResponse](t, `{"entries":[{"name":"Maps","type":"dir","size":123},
		{"name":"A.uasset","type":"file","blob":"`+h1+`","size":1,"commit":120}]}`)
}

func TestGoldenNDJSONLines(t *testing.T) {
	golden[api.SnapshotHeader](t, `{"commit_id":124,"root_tree":"`+h1+`"}`)
	golden[api.SnapshotEntry](t, `{"p":"Content/A.uasset","b":"`+h1+`","s":123,"c":120}`)
	golden[api.DiffHeader](t, `{"from":100,"to":124}`)
	golden[api.DiffEntry](t, `{"p":"A","a":"add","ob":null,"nb":"`+h1+`","s":123,"c":124}`)
	golden[api.DiffEntry](t, `{"p":"A","a":"modify","ob":"`+h1+`","nb":"`+h2+`","s":123,"c":124}`)
	golden[api.DiffEntry](t, `{"p":"A","a":"delete","ob":"`+h1+`","nb":null,"s":0,"c":0}`)
}

func TestGoldenLocks(t *testing.T) {
	golden[api.AcquireLocksRequest](t, `{"workspace_id":"6f1c","branch":"main","comment":"",
		"items":[{"path":"Content/Maps/Villa.umap","base_blob":"`+h1+`"},{"path":"Content/New.umap","base_blob":null}]}`)
	golden[api.LocksResponse](t, `{"locks":[]}`)
	golden[api.ReleaseLocksRequest](t, `{"paths":["A"],"force":false}`)
	golden[api.ReleaseLocksResponse](t, `{"released":["A"],"not_owned":[]}`)
	golden[api.NotAtHeadItem](t, `{"path":"A","head_blob":"`+h1+`","head_commit":3}`)
	golden[api.NotAtHeadItem](t, `{"path":"A","head_blob":null,"head_commit":null}`)
}

func TestGoldenAdmin(t *testing.T) {
	golden[api.AdminStatus](t, `{"version":"1.0.0","uptime_sec":5,"data_dir":"D:\\avcs","db_size_bytes":1,
		"objects_bytes":2,"disk_free_bytes":3,"disk_total_bytes":4,"users":2,
		"repos":[{"name":"villa","commit_count":124,"storage_bytes":9,"locks":1}],"jobs_running":[],"backup_enabled":true}`)
	golden[api.AuditResponse](t, `{"entries":[{"id":1,"user":{"id":3,"login":"ivan","display_name":"Иван Петров"},
		"action":"lock.force_release","target":"villa:A","details":{"k":"v"},"ip":"10.0.0.1",
		"created_at":"2026-12-15T10:00:00Z"},
		{"id":2,"user":null,"action":"server.start","target":"","details":{},"ip":"","created_at":"2026-12-15T10:00:00Z"}],
		"next_before":null}`)
	golden[api.CreateJobRequest](t, `{"kind":"backup"}`)
	golden[api.JobsResponse](t, `{"jobs":[]}`)
}

func TestGoldenEvents(t *testing.T) {
	golden[api.Hello](t, `{"type":"hello","last_id":98765}`)
	require.Equal(t, api.Hello{Type: "hello", LastID: 98765}, api.NewHello(98765))
	golden[api.ResyncRequired](t, `{"type":"resync_required"}`)

	var buf bytes.Buffer
	require.NoError(t, json.NewEncoder(&buf).Encode(api.NewResyncRequired()))
	require.JSONEq(t, `{"type":"resync_required"}`, buf.String())

	ev := golden[api.Event](t, `{"id":98766,"type":"commit.created","repo":"villa-sochi","at":"2026-12-15T10:00:00Z",
		"data":{"branch":"main","commit_id":124,"author":{"id":3,"login":"ivan","display_name":"Иван Петров"},
		"message":"m","change_count":3}}`)
	var cc api.CommitCreatedData
	require.NoError(t, ev.DecodeData(&cc))
	require.EqualValues(t, 124, cc.CommitID)
	require.Error(t, ev.DecodeData(new(int)))

	// A server event has no repo.
	golden[api.Event](t, `{"id":5,"type":"user.updated","at":"2026-12-15T10:00:00Z","data":{"user_id":3}}`)

	golden[api.BranchCreatedData](t, `{"branch":"dev","head_commit_id":5,"created_by":{"id":3,"login":"i","display_name":"I"}}`)
	golden[api.BranchDeletedData](t, `{"branch":"dev"}`)
	golden[api.LocksAcquiredData](t, `{"owner":{"id":3,"login":"i","display_name":"I"},"workspace_id":"w","host_name":"PC","paths":["A"]}`)
	golden[api.LocksReleasedData](t, `{"owner":{"id":3,"login":"i","display_name":"I"},"paths":["A"]}`)
	golden[api.LocksReleasedData](t, `{"owner":{"id":3,"login":"i","display_name":"I"},"paths":["A"],
		"forced_by":{"id":4,"login":"m","display_name":"M"}}`)
	golden[api.RepoUpdatedData](t, `{}`)
	golden[api.RepoAccessChangedData](t, `{"user_id":3}`)
	golden[api.UserUpdatedData](t, `{"user_id":3}`)
}
