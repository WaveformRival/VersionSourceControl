package rpcproto_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/rpcproto"
)

func must(t *testing.T) func(*rpcproto.Message, error) *rpcproto.Message {
	return func(m *rpcproto.Message, err error) *rpcproto.Message {
		t.Helper()
		require.NoError(t, err)
		return m
	}
}

func TestMessageKinds(t *testing.T) {
	req, err := rpcproto.NewRequest("42", rpcproto.MethodStatusGet, nil)
	require.NoError(t, err)
	res, err := rpcproto.NewResult("42", rpcproto.Empty{})
	require.NoError(t, err)
	ev, err := rpcproto.NewEventMessage(rpcproto.EventConnection, nil)
	require.NoError(t, err)

	cases := []struct {
		name string
		msg  *rpcproto.Message
		want rpcproto.Kind
	}{
		{"request", req, rpcproto.KindRequest},
		{"result", res, rpcproto.KindResult},
		{"error", rpcproto.NewErrorMessage("42", rpcproto.NewError("X", "m")), rpcproto.KindError},
		{"progress", rpcproto.NewProgressMessage("42", rpcproto.Progress{Stage: "scan"}), rpcproto.KindProgress},
		{"event", ev, rpcproto.KindEvent},
		{"empty", &rpcproto.Message{}, rpcproto.KindInvalid},
		{"request without id", &rpcproto.Message{Method: "m"}, rpcproto.KindInvalid},
		{"result without id", &rpcproto.Message{Result: json.RawMessage(`{}`)}, rpcproto.KindInvalid},
		{"event with id", &rpcproto.Message{ID: "1", Event: "e"}, rpcproto.KindInvalid},
		{"request and result", &rpcproto.Message{ID: "1", Method: "m", Result: json.RawMessage(`{}`)}, rpcproto.KindInvalid},
		{"result and error", &rpcproto.Message{ID: "1", Result: json.RawMessage(`{}`), Error: rpcproto.NewError("X", "m")}, rpcproto.KindInvalid},
		{"null result is a result", &rpcproto.Message{ID: "1", Result: json.RawMessage(`null`)}, rpcproto.KindResult},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, c.msg.Kind())
		})
	}
}

// TestWireFormat checks the examples of 04 §11.3 byte for byte (as JSON).
func TestWireFormat(t *testing.T) {
	req := must(t)(rpcproto.NewRequest("42", "status.get", map[string]any{"workspace_id": "w"}))
	b, _ := json.Marshal(req)
	require.JSONEq(t, `{"id":"42","method":"status.get","params":{"workspace_id":"w"}}`, string(b))

	res := must(t)(rpcproto.NewResult("42", map[string]any{"files": []any{}}))
	b, _ = json.Marshal(res)
	require.JSONEq(t, `{"id":"42","result":{"files":[]}}`, string(b))

	e := rpcproto.NewErrorMessage("42", rpcproto.NewError("LOCKED_BY_OTHER", "Файл заблокирован"))
	b, _ = json.Marshal(e)
	require.JSONEq(t, `{"id":"42","error":{"code":"LOCKED_BY_OTHER","message":"Файл заблокирован","details":{}}}`, string(b))

	p := rpcproto.NewProgressMessage("42", rpcproto.Progress{
		OpID: "o", Stage: rpcproto.StageUpload, Message: "Отправка: Villa.umap",
		FilesDone: 3, FilesTotal: 10, BytesDone: 1048576, BytesTotal: 734003200,
	})
	b, _ = json.Marshal(p)
	require.JSONEq(t, `{"id":"42","progress":{"op_id":"o","stage":"upload","message":"Отправка: Villa.umap",
		"files_done":3,"files_total":10,"bytes_done":1048576,"bytes_total":734003200}}`, string(b))

	ev := must(t)(rpcproto.NewEventMessage("workspace_changed", rpcproto.WorkspaceChanged{WorkspaceID: "w", Reason: "scan"}))
	b, _ = json.Marshal(ev)
	require.JSONEq(t, `{"event":"workspace_changed","data":{"workspace_id":"w","paths":null,"reason":"scan"}}`, string(b))
}

func TestConnRoundTripOnNetPipe(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	ca, cb := rpcproto.NewConn(a), rpcproto.NewConn(b)

	params := rpcproto.StatusParams{WorkspaceID: "w1", Paths: api.List[string]{"Content/A.uasset"}, OnlyInteresting: true}
	req := must(t)(rpcproto.NewRequest("1", rpcproto.MethodStatusGet, params))
	progress := rpcproto.NewProgressMessage("1", rpcproto.Progress{Stage: rpcproto.StageScan, FilesDone: 1, FilesTotal: 2})
	result := must(t)(rpcproto.NewResult("1", rpcproto.StatusResult{}))
	errMsg := rpcproto.NewErrorMessage("2", rpcproto.FromAPI(apierr.NewNotFound("repo")))
	event := must(t)(rpcproto.NewEventMessage(rpcproto.EventNotification, rpcproto.Notification{Kind: "commit", Title: "t", Text: "x"}))

	go func() {
		for _, m := range []*rpcproto.Message{req, progress, result, errMsg, event} {
			if err := ca.Send(m); err != nil {
				return
			}
		}
	}()

	got, err := cb.Recv()
	require.NoError(t, err)
	require.Equal(t, rpcproto.KindRequest, got.Kind())
	var gotParams rpcproto.StatusParams
	require.NoError(t, got.DecodeParams(&gotParams))
	require.Equal(t, params, gotParams)

	got, err = cb.Recv()
	require.NoError(t, err)
	require.Equal(t, rpcproto.KindProgress, got.Kind())
	require.Equal(t, rpcproto.StageScan, got.Progress.Stage)

	got, err = cb.Recv()
	require.NoError(t, err)
	require.Equal(t, rpcproto.KindResult, got.Kind())
	var sr rpcproto.StatusResult
	require.NoError(t, got.DecodeResult(&sr))

	got, err = cb.Recv()
	require.NoError(t, err)
	require.Equal(t, rpcproto.KindError, got.Kind())
	require.Equal(t, "NOT_FOUND", got.Error.Code)
	var kd apierr.KindDetails
	require.NoError(t, got.Error.DecodeDetails(&kd))
	require.Equal(t, "repo", kd.Kind)

	got, err = cb.Recv()
	require.NoError(t, err)
	require.Equal(t, rpcproto.KindEvent, got.Kind())
	var n rpcproto.Notification
	require.NoError(t, got.DecodeData(&n))
	require.Equal(t, "commit", n.Kind)
}

func TestRecvRejectsInvalidMessagesAndStaysUsable(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	w := rpcproto.NewWriter(a)
	cb := rpcproto.NewConn(b)

	good := must(t)(rpcproto.NewRequest("1", rpcproto.MethodOpsList, nil))
	goodBytes, err := json.Marshal(good)
	require.NoError(t, err)

	go func() {
		for _, p := range [][]byte{[]byte("not json"), []byte(`{}`), []byte(`[1]`), []byte(`{"id":"1"}`), goodBytes} {
			if err := w.WriteFrame(p); err != nil {
				return
			}
		}
	}()

	for i := 0; i < 4; i++ {
		_, err := cb.Recv()
		require.ErrorIs(t, err, rpcproto.ErrInvalidMessage, "frame %d", i)
	}
	got, err := cb.Recv()
	require.NoError(t, err)
	require.Equal(t, rpcproto.MethodOpsList, got.Method)
}

func TestRecvReportsStreamEnd(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = b.Close() })
	cb := rpcproto.NewConn(b)
	go func() {
		_, _ = a.Write([]byte{9, 0, 0, 0, '{'}) // a frame cut in the middle
		_ = a.Close()
	}()
	_, err := cb.Recv()
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)

	a2, b2 := net.Pipe()
	t.Cleanup(func() { _ = b2.Close() })
	require.NoError(t, a2.Close())
	_, err = rpcproto.NewConn(b2).Recv()
	require.ErrorIs(t, err, io.EOF)
}

func TestDecodeParamsOfMissingParams(t *testing.T) {
	m := &rpcproto.Message{ID: "1", Method: rpcproto.MethodWorkspaceList}
	var v rpcproto.WorkspaceIDParams
	require.NoError(t, m.DecodeParams(&v))
	require.Empty(t, v.WorkspaceID)
	// An unknown field is ignored: a newer client can talk to an older agent.
	m.Params = json.RawMessage(`{"workspace_id":"w","future":1}`)
	require.NoError(t, m.DecodeParams(&v))
	require.Equal(t, "w", v.WorkspaceID)
	m.Params = json.RawMessage(`{"workspace_id":5}`)
	require.Error(t, m.DecodeParams(&v))
}

func TestCodesContainEveryServerAndAgentCode(t *testing.T) {
	codes := rpcproto.Codes()
	seen := map[string]bool{}
	for _, c := range codes {
		require.False(t, seen[c], "duplicate %s", c)
		seen[c] = true
	}
	for _, c := range apierr.Codes() {
		require.True(t, seen[string(c)], "server code %s", c)
	}
	// 04 §13, written out literally.
	agent := []string{
		"INVALID_PARAMS", "UNKNOWN_METHOD", "NOT_ALLOWED_FOR_CLIENT", "WORKSPACE_NOT_FOUND",
		"PATH_OUTSIDE_WORKSPACE", "WORKSPACE_BUSY", "SERVER_UNREACHABLE", "AUTH_REQUIRED",
		"CERT_UNTRUSTED", "CERT_CHANGED", "CONFLICTS_PRESENT", "LOCAL_CHANGES_PRESENT",
		"NOTHING_TO_COMMIT", "FILE_IN_USE", "FILE_CHANGED_DURING_UPLOAD", "CANCELLED", //nolint:misspell // contract spelling
		"ROOT_NOT_EMPTY", "ROOT_OVERLAPS_WORKSPACE", "PENDING_COMMIT", "INTERNAL",
	}
	for _, c := range agent {
		require.True(t, seen[c], "agent code %s", c)
	}
	require.Len(t, codes, len(apierr.Codes())+len(agent)-1, "INTERNAL is in both lists")
	require.Equal(t, "CANCELLED", rpcproto.CodeCanceled) //nolint:misspell // contract spelling
}

func TestErrorBehavior(t *testing.T) {
	e := rpcproto.NewError(rpcproto.CodeWorkspaceBusy, "Занято").WithDetails(map[string]any{"op_id": "o1", "kind": "sync.run"})
	err := fmt.Errorf("call: %w", e)

	require.True(t, errors.Is(err, &rpcproto.Error{Code: rpcproto.CodeWorkspaceBusy}))
	require.False(t, errors.Is(err, &rpcproto.Error{Code: rpcproto.CodeCanceled}))
	require.Equal(t, rpcproto.CodeWorkspaceBusy, rpcproto.CodeOf(err))
	require.True(t, rpcproto.IsCode(err, rpcproto.CodeWorkspaceBusy))
	require.Empty(t, rpcproto.CodeOf(errors.New("x")))

	var d rpcproto.BusyDetails
	require.NoError(t, e.DecodeDetails(&d))
	require.Equal(t, rpcproto.BusyDetails{OpID: "o1", Kind: "sync.run"}, d)
	require.Equal(t, "WORKSPACE_BUSY: Занято", e.Error())

	b, err := json.Marshal(rpcproto.NewError("X", "m"))
	require.NoError(t, err)
	require.JSONEq(t, `{"code":"X","message":"m","details":{}}`, string(b))
}

func TestServerErrorsPassThroughUnchanged(t *testing.T) {
	src := apierr.NewLockedByOther([]api.Lock{{Path: "A", Owner: api.UserShort{ID: 1, DisplayName: "Иван"}}})
	e := rpcproto.FromAPI(src)
	require.Equal(t, "LOCKED_BY_OTHER", e.Code)
	require.Equal(t, src.Message, e.Message)

	a, _ := json.Marshal(src)
	b, _ := json.Marshal(e)
	require.JSONEq(t, string(a), string(b), "the body is the same as the server error")
}

func TestMethods(t *testing.T) {
	// The table of 04 §12, written out literally.
	spec := []string{
		"agent.hello", "agent.shutdown", "agent.settings.get", "agent.settings.set", "agent.diagnostics",
		"auth.servers", "auth.probe", "auth.trust_certificate", "auth.login", "auth.change_password",
		"auth.logout", "auth.remove_server", "server.call", "repos.list", "repos.branches",
		"workspace.list", "workspace.adopt_preview", "workspace.create", "workspace.find", "workspace.info",
		"workspace.refresh", "workspace.remove", "status.get", "changes.list", "incoming.list",
		"sync.run", "commit.create", "commit.discard_pending", "locks.list", "locks.acquire", "locks.release", "changes.revert",
		"changes.exclude", "changes.include", "conflicts.resolve", "history.list", "history.commit",
		"files.export_revision", "branches.list", "branches.create", "branches.switch",
		"ops.cancel", "ops.list", "events.subscribe",
	}
	require.Equal(t, spec, rpcproto.Methods())

	long := map[string]bool{
		"workspace.adopt_preview": true, "workspace.create": true, "workspace.refresh": true, "sync.run": true,
		"commit.create": true, "changes.revert": true, "conflicts.resolve": true,
		"files.export_revision": true, "branches.switch": true,
	}
	for _, m := range spec {
		require.Equal(t, long[m], rpcproto.IsLong(m), m)
	}
}

func TestClientRestrictions(t *testing.T) {
	restricted := []string{
		rpcproto.MethodAgentShutdown, rpcproto.MethodServerCall, rpcproto.MethodAgentSettingsSet,
		rpcproto.MethodCommitDiscardPending,
	}
	for _, m := range restricted {
		require.True(t, rpcproto.AllowedFor(m, rpcproto.ClientDesktop), m)
		require.True(t, rpcproto.AllowedFor(m, rpcproto.ClientDev), m)
		require.False(t, rpcproto.AllowedFor(m, rpcproto.ClientUEPlugin), m)
		require.False(t, rpcproto.AllowedFor(m, ""), "no hello, no rights: %s", m)
	}
	for _, m := range rpcproto.Methods() {
		if !contains(restricted, m) {
			require.True(t, rpcproto.AllowedFor(m, rpcproto.ClientUEPlugin), m)
			require.True(t, rpcproto.AllowedFor(m, ""), m)
		}
	}
	require.True(t, rpcproto.ClientDesktop.Valid())
	require.True(t, rpcproto.ClientUEPlugin.Valid())
	require.True(t, rpcproto.ClientDev.Valid())
	require.False(t, rpcproto.Client("other").Valid())
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestDefaultSettingsMatchSpecification(t *testing.T) {
	s := rpcproto.DefaultSettings()
	require.True(t, s.Autostart)
	require.Equal(t, 8, s.TransferParallel)
	require.Equal(t, 0, s.BandwidthLimitMbps)
	require.Equal(t, 10, s.FullRescanMinutes)
	require.True(t, s.Notifications)
}
