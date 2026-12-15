package apierr_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
)

// spec is the table of 03 §2 written out literally: the contract.
var spec = []struct {
	code   apierr.Code
	name   string
	status int
}{
	{apierr.ValidationFailed, "VALIDATION_FAILED", 400},
	{apierr.InvalidPath, "INVALID_PATH", 400},
	{apierr.HashMismatch, "HASH_MISMATCH", 400},
	{apierr.ChunkMissing, "CHUNK_MISSING", 400},
	{apierr.BlobMissing, "BLOB_MISSING", 400},
	{apierr.Unauthenticated, "UNAUTHENTICATED", 401},
	{apierr.TokenExpired, "TOKEN_EXPIRED", 401},
	{apierr.AccountDisabled, "ACCOUNT_DISABLED", 403},
	{apierr.PasswordChangeRequired, "PASSWORD_CHANGE_REQUIRED", 403},
	{apierr.Forbidden, "FORBIDDEN", 403},
	{apierr.BranchProtected, "BRANCH_PROTECTED", 403},
	{apierr.NotFound, "NOT_FOUND", 404},
	{apierr.AlreadyExists, "ALREADY_EXISTS", 409},
	{apierr.OutOfDate, "OUT_OF_DATE", 409},
	{apierr.LockedByOther, "LOCKED_BY_OTHER", 409},
	{apierr.NotAtHead, "NOT_AT_HEAD", 409},
	{apierr.PathCaseConflict, "PATH_CASE_CONFLICT", 409},
	{apierr.RepoArchived, "REPO_ARCHIVED", 409},
	{apierr.JobRunning, "JOB_RUNNING", 409},
	{apierr.FileTooLarge, "FILE_TOO_LARGE", 413},
	{apierr.PayloadTooLarge, "PAYLOAD_TOO_LARGE", 413},
	{apierr.ClientTooOld, "CLIENT_TOO_OLD", 426},
	{apierr.RateLimited, "RATE_LIMITED", 429},
	{apierr.Internal, "INTERNAL", 500},
	{apierr.Unavailable, "UNAVAILABLE", 503},
}

func hasCyrillic(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Cyrillic, r) {
			return true
		}
	}
	return false
}

func TestEveryCodeHasStatusAndRussianMessage(t *testing.T) {
	require.Len(t, apierr.Codes(), len(spec), "the code table and the specification differ in size")
	seen := map[apierr.Code]bool{}
	for i, s := range spec {
		t.Run(s.name, func(t *testing.T) {
			require.Equal(t, s.name, string(s.code))
			require.Equal(t, s.code, apierr.Codes()[i], "order of the specification")
			require.True(t, s.code.Known())
			require.Equal(t, s.status, s.code.Status())
			require.NotEmpty(t, http.StatusText(s.code.Status()))
			msg := s.code.DefaultMessage()
			require.NotEmpty(t, msg)
			require.True(t, hasCyrillic(msg), "message must be Russian: %q", msg)
			require.False(t, seen[s.code], "duplicate code")
			seen[s.code] = true
		})
	}
}

func TestUnknownCode(t *testing.T) {
	c := apierr.Code("NO_SUCH_CODE")
	require.False(t, c.Known())
	require.Equal(t, http.StatusInternalServerError, c.Status())
	require.Equal(t, apierr.Internal.DefaultMessage(), c.DefaultMessage())
}

func TestErrorBodyShape(t *testing.T) {
	// The example of 03 §2.
	locks := []api.Lock{{
		Path:      "Content/Maps/Villa.umap",
		Owner:     api.UserShort{ID: 3, Login: "ivan", DisplayName: "Иван Петров"},
		CreatedAt: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
	}}
	e := apierr.NewLockedByOther(locks)
	require.Equal(t, "Файл заблокирован пользователем Иван Петров", e.Message)

	body, err := json.Marshal(apierr.Response{Error: e})
	require.NoError(t, err)
	var top map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &top))
	require.Len(t, top, 1)
	var inner map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(top["error"], &inner))
	require.ElementsMatch(t, []string{"code", "message", "details"}, keys(inner))
	require.JSONEq(t, `"LOCKED_BY_OTHER"`, string(inner["code"]))

	// And back.
	var back apierr.Response
	require.NoError(t, json.Unmarshal(body, &back))
	require.Equal(t, apierr.LockedByOther, back.Error.Code)
	var d apierr.LockedByOtherDetails
	require.NoError(t, back.Error.DecodeDetails(&d))
	require.Len(t, d.Locks, 1)
	require.Equal(t, "Content/Maps/Villa.umap", d.Locks[0].Path)
}

func keys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestEmptyDetailsAreAnObject(t *testing.T) {
	for _, e := range []*apierr.Error{apierr.NewUnauthenticated(), {Code: apierr.Internal, Message: "m"}} {
		body, err := json.Marshal(e)
		require.NoError(t, err)
		require.Contains(t, string(body), `"details":{}`)
	}
}

func TestRetryAfterIsNotInTheBody(t *testing.T) {
	e := apierr.NewRateLimited(15 * time.Minute)
	require.Equal(t, 15*time.Minute, e.RetryAfter)
	body, err := json.Marshal(e)
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(body)), "retry")
}

// TestDetailsMatchSpecification checks the "details" column of 03 §2 for every
// code that has one.
func TestDetailsMatchSpecification(t *testing.T) {
	h := hash.Sum([]byte("x"))
	hs := h.String()
	job := api.Job{ID: 7, Kind: api.JobGC, Status: api.JobRunning, StartedAt: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	cases := []struct {
		name string
		err  *apierr.Error
		code apierr.Code
		want string
	}{
		{"validation", apierr.NewValidationFailed("login", "too_short"), apierr.ValidationFailed, `{"field":"login","reason":"too_short"}`},
		{"invalid path", apierr.NewInvalidPath("a//b", "double_slash"), apierr.InvalidPath, `{"path":"a//b","reason":"double_slash"}`},
		{"hash mismatch", apierr.NewHashMismatch(h), apierr.HashMismatch, `{"hash":"` + hs + `"}`},
		{"chunk missing", apierr.NewChunkMissing([]hash.Hash{h}), apierr.ChunkMissing, `{"chunks":["` + hs + `"]}`},
		{"blob missing", apierr.NewBlobMissing([]hash.Hash{h}), apierr.BlobMissing, `{"blobs":["` + hs + `"]}`},
		{"blob missing nil", apierr.NewBlobMissing(nil), apierr.BlobMissing, `{"blobs":[]}`},
		{"unauthenticated", apierr.NewUnauthenticated(), apierr.Unauthenticated, `{}`},
		{"token expired", apierr.NewTokenExpired(), apierr.TokenExpired, `{}`},
		{"disabled", apierr.NewAccountDisabled(), apierr.AccountDisabled, `{}`},
		{"password", apierr.NewPasswordChangeRequired(), apierr.PasswordChangeRequired, `{}`},
		{"forbidden", apierr.NewForbidden(api.RoleWriter), apierr.Forbidden, `{"required_role":"writer"}`},
		{"protected", apierr.NewBranchProtected(), apierr.BranchProtected, `{}`},
		{"not found", apierr.NewNotFound("repo"), apierr.NotFound, `{"kind":"repo"}`},
		{"exists", apierr.NewAlreadyExists("branch"), apierr.AlreadyExists, `{"kind":"branch"}`},
		{"out of date", apierr.NewOutOfDate([]api.Conflict{{Path: "A", Kind: api.ConflictOutOfDate}}), apierr.OutOfDate,
			`{"conflicts":[{"path":"A","kind":"OUT_OF_DATE","head_blob":null,"head_commit":null,"head_author":null}]}`},
		{"locked", apierr.NewLockedByOther([]api.Lock{{
			Path: "A", Owner: api.UserShort{ID: 3, Login: "ivan", DisplayName: "Иван Петров"},
			WorkspaceID: "w", WorkspaceName: "W", HostName: "PC", Branch: "main",
			CreatedAt: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
		}}), apierr.LockedByOther,
			`{"locks":[{"path":"A","owner":{"id":3,"login":"ivan","display_name":"Иван Петров"},"workspace_id":"w",` +
				`"workspace_name":"W","host_name":"PC","branch":"main","comment":"","created_at":"2026-12-15T10:00:00Z"}]}`},
		{"not at head", apierr.NewNotAtHead([]api.NotAtHeadItem{{Path: "A"}}), apierr.NotAtHead,
			`{"items":[{"path":"A","head_blob":null,"head_commit":null}]}`},
		{"case", apierr.NewPathCaseConflict("a.txt", "A.txt"), apierr.PathCaseConflict, `{"path":"a.txt","existing_path":"A.txt"}`},
		{"archived", apierr.NewRepoArchived(), apierr.RepoArchived, `{}`},
		{"job running", apierr.NewJobRunning(job), apierr.JobRunning,
			`{"job":{"id":7,"kind":"gc","status":"running","started_by":null,"started_at":"2026-12-15T10:00:00Z","finished_at":null,"result":{}}}`},
		{"too large", apierr.NewFileTooLarge(51200), apierr.FileTooLarge, `{"limit_mb":51200}`},
		{"payload", apierr.NewPayloadTooLarge(67108864), apierr.PayloadTooLarge, `{"limit_bytes":67108864}`},
		{"too old", apierr.NewClientTooOld("1.2.0"), apierr.ClientTooOld, `{"min_client_version":"1.2.0"}`},
		{"rate limited", apierr.NewRateLimited(time.Minute), apierr.RateLimited, `{}`},
		{"internal", apierr.NewInternal("req-1"), apierr.Internal, `{"request_id":"req-1"}`},
		{"unavailable", apierr.NewUnavailable(), apierr.Unavailable, `{}`},
	}
	covered := map[apierr.Code]bool{}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.code, c.err.Code)
			require.Equal(t, c.code.DefaultMessage() != "", c.err.Message != "")
			require.True(t, hasCyrillic(c.err.Message))
			require.Equal(t, c.code.Status(), c.err.Status())
			body, err := json.Marshal(c.err)
			require.NoError(t, err)
			var got struct {
				Details json.RawMessage `json:"details"`
			}
			require.NoError(t, json.Unmarshal(body, &got))
			require.JSONEq(t, c.want, string(got.Details))
		})
		covered[c.code] = true
	}
	for _, code := range apierr.Codes() {
		require.True(t, covered[code], "no constructor test for %s", code)
	}
}

func TestDetailsDecodeBackIntoTypes(t *testing.T) {
	h := hash.Sum([]byte("x"))
	var mm apierr.HashMismatchDetails
	require.NoError(t, apierr.NewHashMismatch(h).DecodeDetails(&mm))
	require.Equal(t, h, mm.Hash)

	var cm apierr.ChunkMissingDetails
	require.NoError(t, apierr.NewChunkMissing([]hash.Hash{h, h}).DecodeDetails(&cm))
	require.Len(t, cm.Chunks, 2)

	var f apierr.ForbiddenDetails
	require.NoError(t, apierr.NewForbidden(api.RoleMaintainer).DecodeDetails(&f))
	require.Equal(t, api.RoleMaintainer, f.RequiredRole)

	var k apierr.KindDetails
	require.NoError(t, apierr.NewNotFound("branch").DecodeDetails(&k))
	require.Equal(t, "branch", k.Kind)
}

func TestEveryPathReasonHasRussianText(t *testing.T) {
	reasons := []string{
		paths.ReasonInvalidUTF8, paths.ReasonEmpty, paths.ReasonTooLong, paths.ReasonLeadingSlash,
		paths.ReasonTrailingSlash, paths.ReasonDoubleSlash, paths.ReasonDotSegment, paths.ReasonSegmentTooLong,
		paths.ReasonTrailingDotSpace, paths.ReasonForbiddenChar, paths.ReasonReservedName, paths.ReasonWorkspaceDir,
	}
	for _, r := range reasons {
		text := apierr.InvalidPathText(r)
		require.NotEmpty(t, text, r)
		require.True(t, hasCyrillic(text), r)
		e := apierr.NewInvalidPath("a/b", r)
		require.Contains(t, e.Message, text)
		require.Contains(t, e.Message, "a/b")
	}
	require.Empty(t, apierr.InvalidPathText("no_such_reason"))
	require.Equal(t, apierr.InvalidPath.DefaultMessage(), apierr.NewInvalidPath("p", "no_such_reason").Message)
}

func TestFromInvalidPathError(t *testing.T) {
	err := paths.Validate("Content//A.uasset")
	var pe *paths.InvalidPathError
	require.ErrorAs(t, err, &pe)
	e := apierr.FromInvalidPathError(pe)
	require.Equal(t, apierr.InvalidPath, e.Code)
	var d apierr.InvalidPathDetails
	require.NoError(t, e.DecodeDetails(&d))
	require.Equal(t, apierr.InvalidPathDetails{Path: "Content//A.uasset", Reason: paths.ReasonDoubleSlash}, d)
}

func TestLockedByOtherMessages(t *testing.T) {
	one := api.Lock{Owner: api.UserShort{DisplayName: "Иван Петров"}}
	require.Contains(t, apierr.NewLockedByOther([]api.Lock{one}).Message, "Иван Петров")
	require.Equal(t, apierr.LockedByOther.DefaultMessage(), apierr.NewLockedByOther(nil).Message)
	require.Contains(t, apierr.NewLockedByOther([]api.Lock{one, one}).Message, "2")
}

func TestErrorsIsAndAs(t *testing.T) {
	err := fmt.Errorf("commit: %w", apierr.NewNotFound("repo"))
	require.True(t, errors.Is(err, &apierr.Error{Code: apierr.NotFound}))
	require.False(t, errors.Is(err, &apierr.Error{Code: apierr.Forbidden}))
	require.False(t, errors.Is(err, errors.New("x")))

	e, ok := apierr.From(err)
	require.True(t, ok)
	require.Equal(t, apierr.NotFound, e.Code)
	require.Equal(t, apierr.NotFound, apierr.CodeOf(err))
	require.True(t, apierr.IsCode(err, apierr.NotFound))

	require.Empty(t, apierr.CodeOf(errors.New("plain")))
	require.Empty(t, apierr.CodeOf(nil))
	_, ok = apierr.From(nil)
	require.False(t, ok)
}

func TestErrorString(t *testing.T) {
	e := apierr.NewNotFound("repo")
	require.Equal(t, "NOT_FOUND: "+e.Message, e.Error())
}

func TestWithMessageDoesNotMutate(t *testing.T) {
	e := apierr.NewValidationFailed("f", "r")
	e2 := e.WithMessage("Другое сообщение")
	require.Equal(t, "Другое сообщение", e2.Message)
	require.Equal(t, apierr.ValidationFailed.DefaultMessage(), e.Message)
	require.Equal(t, e.Code, e2.Code)
}

func TestMessageIsNotPartOfIdentity(t *testing.T) {
	// A server of another language version may send another text; clients
	// branch on the code only.
	e := apierr.NewNotFound("repo").WithMessage("Not found")
	require.True(t, errors.Is(e, apierr.NewNotFound("branch")))
}
