package httpapi_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

func wsReq(branch string) api.RegisterWorkspaceRequest {
	return api.RegisterWorkspaceRequest{ID: uuid.NewString(), Name: "Вилла", HostName: "PC-07", RootPath: `D:\Projects\Villa`, Branch: branch}
}

func (e *authEnv) wsList(t *testing.T, token, query string) []api.Workspace {
	t.Helper()
	r := e.call(t, "GET", repoBase+"/workspaces"+query, token, nil)
	require.Equal(t, 200, r.StatusCode, string(r.body))
	var resp api.WorkspacesResponse
	require.NoError(t, json.Unmarshal(r.body, &resp))
	return resp.Workspaces
}

func TestWorkspaces(t *testing.T) {
	e := newRepoEnv(t)
	w, rd, m, root := e.tokens["writer"], e.tokens["reader"], e.tokens["maint"], e.tokens["root"]
	reg := func(token string, req api.RegisterWorkspaceRequest) reply {
		return e.call(t, "POST", repoBase+"/workspaces", token, req)
	}
	decode := func(r reply) api.Workspace {
		var out api.Workspace
		require.NoError(t, json.Unmarshal(r.body, &out))
		return out
	}

	req := wsReq("MAIN")
	r := reg(rd, req) // a reader may register
	require.Equal(t, 201, r.StatusCode, string(r.body))
	first := decode(r)
	require.Equal(t, req.ID, first.ID)
	require.Equal(t, "main", first.Branch, "the spelling of the branch itself")
	require.Equal(t, "reader", first.Owner.Login)
	require.Equal(t, first.CreatedAt, first.LastSeenAt)

	t.Run("registration is idempotent and updates the fields", func(t *testing.T) {
		e.clk.Advance(time.Hour)
		req2 := req
		req2.Name, req2.RootPath = "Новое имя", `E:\Villa`
		r := reg(rd, req2)
		require.Equal(t, 200, r.StatusCode, string(r.body))
		got := decode(r)
		require.Equal(t, "Новое имя", got.Name)
		require.Equal(t, `E:\Villa`, got.RootPath)
		require.Equal(t, first.CreatedAt, got.CreatedAt)
		require.Equal(t, first.LastSeenAt.Add(time.Hour), got.LastSeenAt)
		require.Len(t, e.wsList(t, rd, ""), 1)
	})
	t.Run("the id of somebody else is taken", func(t *testing.T) {
		wantError(t, reg(w, req), apierr.AlreadyExists)
		wantError(t, reg(e.tokens["maint"], req), apierr.AlreadyExists)
	})
	t.Run("validation and rights", func(t *testing.T) {
		bad := wsReq("main")
		bad.ID = "not-a-uuid"
		wantError(t, reg(w, bad), apierr.ValidationFailed)
		for _, mut := range []func(*api.RegisterWorkspaceRequest){
			func(q *api.RegisterWorkspaceRequest) { q.Name = "  " },
			func(q *api.RegisterWorkspaceRequest) { q.HostName = "" },
			func(q *api.RegisterWorkspaceRequest) { q.RootPath = "" },
			func(q *api.RegisterWorkspaceRequest) { q.Branch = "nope" },
			func(q *api.RegisterWorkspaceRequest) { q.Name = string(make([]byte, 101)) },
		} {
			q := wsReq("main")
			mut(&q)
			wantError(t, reg(w, q), apierr.ValidationFailed)
		}
		wantError(t, reg(e.tokens["stranger"], wsReq("main")), apierr.NotFound)
		wantError(t, reg("", wsReq("main")), apierr.Unauthenticated)
	})
	t.Run("list: own, and all for a maintainer", func(t *testing.T) {
		require.Equal(t, 201, reg(w, wsReq("main")).StatusCode)
		require.Len(t, e.wsList(t, w, ""), 1)
		require.Len(t, e.wsList(t, rd, ""), 1)
		require.Len(t, e.wsList(t, m, ""), 0)
		require.Len(t, e.wsList(t, m, "?all=1"), 2)
		require.Len(t, e.wsList(t, root, "?all=1"), 2)
		wantError(t, e.call(t, "GET", repoBase+"/workspaces?all=1", w, nil), apierr.Forbidden)
	})
	t.Run("patch: the owner only", func(t *testing.T) {
		name, branch := "Другое", "main"
		r := e.call(t, "PATCH", repoBase+"/workspaces/"+req.ID, rd, api.UpdateWorkspaceRequest{Name: &name, Branch: &branch})
		require.Equal(t, 200, r.StatusCode, string(r.body))
		require.Equal(t, "Другое", decode(r).Name)
		wantError(t, e.call(t, "PATCH", repoBase+"/workspaces/"+req.ID, w, api.UpdateWorkspaceRequest{Name: &name}), apierr.NotFound)
		wantError(t, e.call(t, "PATCH", repoBase+"/workspaces/"+req.ID, m, api.UpdateWorkspaceRequest{Name: &name}), apierr.NotFound)
		empty, ghost := "", "ghost"
		wantError(t, e.call(t, "PATCH", repoBase+"/workspaces/"+req.ID, rd, api.UpdateWorkspaceRequest{Name: &empty}), apierr.ValidationFailed)
		wantError(t, e.call(t, "PATCH", repoBase+"/workspaces/"+req.ID, rd, api.UpdateWorkspaceRequest{Branch: &ghost}), apierr.ValidationFailed)
		wantError(t, e.call(t, "PATCH", repoBase+"/workspaces/"+uuid.NewString(), rd, api.UpdateWorkspaceRequest{Name: &name}), apierr.NotFound)
	})
	t.Run("a commit touches last_seen_at", func(t *testing.T) {
		mine := wsReq("main")
		require.Equal(t, 201, reg(w, mine).StatusCode)
		e.clk.Advance(time.Hour)
		creq := commitReq(addC("ws.txt", e.file(t, w, "ws")))
		creq.WorkspaceID = mine.ID
		require.Equal(t, 201, e.call(t, "POST", repoBase+"/commits", w, creq).StatusCode)
		for _, x := range e.wsList(t, w, "") {
			if x.ID == mine.ID {
				require.Equal(t, e.clk.Now().UTC(), x.LastSeenAt.UTC())
			}
		}
	})
	t.Run("delete: owner or admin, soft, locks stay", func(t *testing.T) {
		url := repoBase + "/workspaces/" + req.ID
		wantError(t, e.call(t, "DELETE", url, w, nil), apierr.NotFound)
		wantError(t, e.call(t, "DELETE", url, m, nil), apierr.NotFound)
		require.Equal(t, 204, e.call(t, "DELETE", url, rd, nil).StatusCode)
		wantError(t, e.call(t, "DELETE", url, rd, nil), apierr.NotFound)
		require.Len(t, e.wsList(t, rd, ""), 0)

		var deleted int
		require.NoError(t, e.db.Read(t.Context()).QueryRowContext(t.Context(),
			`SELECT COUNT(*) FROM workspaces WHERE id = ? AND deleted_at IS NOT NULL`, req.ID).Scan(&deleted))
		require.Equal(t, 1, deleted)

		// an administrator removes the workspace of somebody else
		other := wsReq("main")
		require.Equal(t, 201, reg(w, other).StatusCode)
		require.Equal(t, 204, e.call(t, "DELETE", repoBase+"/workspaces/"+other.ID, root, nil).StatusCode)

		// registering again revives it
		r := reg(rd, req)
		require.Equal(t, 200, r.StatusCode, string(r.body))
		require.Len(t, e.wsList(t, rd, ""), 1)
	})
	t.Run("archived repository still takes registrations", func(t *testing.T) {
		require.Equal(t, 200, e.call(t, "POST", repoBase+"/archive", root, api.ArchiveRequest{Archived: true}).StatusCode)
		require.Equal(t, 201, reg(w, wsReq("main")).StatusCode)
	})
}
