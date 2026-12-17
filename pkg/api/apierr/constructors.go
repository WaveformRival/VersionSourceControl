package apierr

import (
	"fmt"
	"time"

	"avcs/pkg/api"
	"avcs/pkg/core/hash"
	"avcs/pkg/core/paths"
)

// Details of the errors that carry structured data. The server builds them
// with the constructors below; clients decode them with Error.DecodeDetails.

// ValidationDetails are the details of VALIDATION_FAILED.
type ValidationDetails struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// InvalidPathDetails are the details of INVALID_PATH.
type InvalidPathDetails struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// HashMismatchDetails are the details of HASH_MISMATCH.
type HashMismatchDetails struct {
	Hash hash.Hash `json:"hash"`
}

// ChunkMissingDetails are the details of CHUNK_MISSING.
type ChunkMissingDetails struct {
	Chunks api.List[hash.Hash] `json:"chunks"`
}

// BlobMissingDetails are the details of BLOB_MISSING.
type BlobMissingDetails struct {
	Blobs api.List[hash.Hash] `json:"blobs"`
}

// ForbiddenDetails are the details of FORBIDDEN.
type ForbiddenDetails struct {
	RequiredRole api.Role `json:"required_role"`
}

// KindDetails are the details of NOT_FOUND and ALREADY_EXISTS: the kind of
// the object ("repo", "branch", ...).
type KindDetails struct {
	Kind string `json:"kind"`
}

// OutOfDateDetails are the details of OUT_OF_DATE.
type OutOfDateDetails struct {
	Conflicts api.List[api.Conflict] `json:"conflicts"`
}

// LockedByOtherDetails are the details of LOCKED_BY_OTHER.
type LockedByOtherDetails struct {
	Locks api.List[api.Lock] `json:"locks"`
}

// NotAtHeadDetails are the details of NOT_AT_HEAD.
type NotAtHeadDetails struct {
	Items api.List[api.NotAtHeadItem] `json:"items"`
}

// PathCaseConflictDetails are the details of PATH_CASE_CONFLICT.
type PathCaseConflictDetails struct {
	Path         string `json:"path"`
	ExistingPath string `json:"existing_path"`
}

// JobRunningDetails are the details of JOB_RUNNING.
type JobRunningDetails struct {
	Job api.Job `json:"job"`
}

// FileTooLargeDetails are the details of FILE_TOO_LARGE.
type FileTooLargeDetails struct {
	LimitMB int64 `json:"limit_mb"`
}

// PayloadTooLargeDetails are the details of PAYLOAD_TOO_LARGE.
type PayloadTooLargeDetails struct {
	LimitBytes int64 `json:"limit_bytes"`
}

// ClientTooOldDetails are the details of CLIENT_TOO_OLD.
type ClientTooOldDetails struct {
	MinClientVersion string `json:"min_client_version"`
}

// InternalDetails are the details of INTERNAL.
type InternalDetails struct {
	RequestID string `json:"request_id"`
}

// NewValidationFailed reports an invalid field of the request.
func NewValidationFailed(field, reason string) *Error {
	return New(ValidationFailed, map[string]any{"field": field, "reason": reason})
}

// invalidPathTexts maps the paths.Reason* identifiers to Russian texts for the user.
var invalidPathTexts = map[string]string{
	paths.ReasonInvalidUTF8:      "путь содержит недопустимые символы (не UTF-8)",
	paths.ReasonEmpty:            "путь пустой",
	paths.ReasonTooLong:          "путь длиннее 1024 байт",
	paths.ReasonLeadingSlash:     "путь не должен начинаться с «/»",
	paths.ReasonTrailingSlash:    "путь не должен заканчиваться на «/»",
	paths.ReasonDoubleSlash:      "в пути есть пустой сегмент («//»)",
	paths.ReasonDotSegment:       "сегменты «.» и «..» недопустимы",
	paths.ReasonSegmentTooLong:   "имя файла или папки длиннее 255 символов",
	paths.ReasonTrailingDotSpace: "имя не должно заканчиваться точкой или пробелом",
	paths.ReasonForbiddenChar:    "имя содержит символ, недопустимый в Windows",
	paths.ReasonReservedName:     "имя зарезервировано в Windows (CON, NUL, COM1 и т. п.)",
	paths.ReasonWorkspaceDir:     "папка .avcs служебная и не входит в репозиторий",
}

// InvalidPathText returns the Russian explanation of a paths.Reason*
// identifier, or "" for an unknown one.
func InvalidPathText(reason string) string {
	return invalidPathTexts[reason]
}

// NewInvalidPath reports a path that violates 02 §2.1. reason is one of the
// paths.Reason* identifiers; the message names the path and the reason.
func NewInvalidPath(path, reason string) *Error {
	e := New(InvalidPath, map[string]any{"path": path, "reason": reason})
	if text := InvalidPathText(reason); text != "" {
		e.Message = fmt.Sprintf("Недопустимый путь «%s»: %s", path, text)
	}
	return e
}

// FromInvalidPathError converts the error of paths.Validate into an API error.
func FromInvalidPathError(e *paths.InvalidPathError) *Error {
	return NewInvalidPath(e.Path, e.Reason)
}

// NewHashMismatch reports data whose hash is not the expected one.
func NewHashMismatch(h hash.Hash) *Error {
	return New(HashMismatch, map[string]any{"hash": h})
}

// NewChunkMissing lists the chunks that the server does not have.
func NewChunkMissing(chunks []hash.Hash) *Error {
	return New(ChunkMissing, map[string]any{"chunks": api.List[hash.Hash](chunks)})
}

// NewBlobMissing lists the blobs that the server does not have.
func NewBlobMissing(blobs []hash.Hash) *Error {
	return New(BlobMissing, map[string]any{"blobs": api.List[hash.Hash](blobs)})
}

// NewUnauthenticated reports a missing or wrong token, login or password.
func NewUnauthenticated() *Error { return New(Unauthenticated, nil) }

// NewTokenExpired reports an expired or revoked token.
func NewTokenExpired() *Error { return New(TokenExpired, nil) }

// NewAccountDisabled reports a disabled user.
func NewAccountDisabled() *Error { return New(AccountDisabled, nil) }

// NewPasswordChangeRequired reports that the user must change the password first.
func NewPasswordChangeRequired() *Error { return New(PasswordChangeRequired, nil) }

// NewForbidden reports that the user lacks the required role.
func NewForbidden(required api.Role) *Error {
	return New(Forbidden, map[string]any{"required_role": required})
}

// NewBranchProtected reports a commit to a protected branch without the maintainer role.
func NewBranchProtected() *Error { return New(BranchProtected, nil) }

// NewNotFound reports a missing or inaccessible object of the given kind.
func NewNotFound(kind string) *Error {
	return New(NotFound, map[string]any{"kind": kind})
}

// NewAlreadyExists reports a name that is already taken by an object of the given kind.
func NewAlreadyExists(kind string) *Error {
	return New(AlreadyExists, map[string]any{"kind": kind})
}

// NewOutOfDate reports the conflicts of a commit.
func NewOutOfDate(conflicts []api.Conflict) *Error {
	return New(OutOfDate, map[string]any{"conflicts": api.List[api.Conflict](conflicts)})
}

// NewLockedByOther reports paths that are locked by other users. For a
// single lock the message names the owner.
func NewLockedByOther(locks []api.Lock) *Error {
	e := New(LockedByOther, map[string]any{"locks": api.List[api.Lock](locks)})
	switch {
	case len(locks) == 1:
		e.Message = "Файл заблокирован пользователем " + locks[0].Owner.DisplayName
	case len(locks) > 1:
		e.Message = fmt.Sprintf("Файлы заблокированы другими пользователями (%d)", len(locks))
	}
	return e
}

// NewNotAtHead reports files that cannot be locked because the client does
// not have their latest version.
func NewNotAtHead(items []api.NotAtHeadItem) *Error {
	return New(NotAtHead, map[string]any{"items": api.List[api.NotAtHeadItem](items)})
}

// NewPathCaseConflict reports a path that differs only in case from an existing one.
func NewPathCaseConflict(path, existingPath string) *Error {
	return New(PathCaseConflict, map[string]any{"path": path, "existing_path": existingPath})
}

// NewRepoArchived reports a write to an archived repository.
func NewRepoArchived() *Error { return New(RepoArchived, nil) }

// NewJobRunning reports that a maintenance job is already running.
func NewJobRunning(job api.Job) *Error {
	return New(JobRunning, map[string]any{"job": job})
}

// NewFileTooLarge reports a blob over the limit of max_file_size_mb.
func NewFileTooLarge(limitMB int64) *Error {
	return New(FileTooLarge, map[string]any{"limit_mb": limitMB})
}

// NewPayloadTooLarge reports a request body over the limit.
func NewPayloadTooLarge(limitBytes int64) *Error {
	return New(PayloadTooLarge, map[string]any{"limit_bytes": limitBytes})
}

// NewClientTooOld reports a client older than the minimum supported version.
func NewClientTooOld(minClientVersion string) *Error {
	return New(ClientTooOld, map[string]any{"min_client_version": minClientVersion})
}

// NewRateLimited reports too many attempts; retryAfter goes to the Retry-After header.
func NewRateLimited(retryAfter time.Duration) *Error {
	e := New(RateLimited, nil)
	e.RetryAfter = retryAfter
	return e
}

// NewInternal reports an unexpected failure. The cause is only written to the
// log; the client gets the request id to find it.
func NewInternal(requestID string) *Error {
	return New(Internal, map[string]any{"request_id": requestID})
}

// NewUnavailable reports that the server is shutting down, or that a
// maintenance job removed what the request wrote: the request is repeated.
func NewUnavailable() *Error { return New(Unavailable, nil) }
