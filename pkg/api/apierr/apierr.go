// Package apierr defines the error codes of the AVCS API, their HTTP status
// codes and the Error type shared by the server and the agent (see
// docs/plan/03-server-api.md §2).
//
// Clients branch on Code only; Message is written in Russian and is meant to
// be shown to the user.
package apierr

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Code is a stable machine-readable error code.
type Code string

// Error codes. The comment of each code gives its HTTP status.
const (
	ValidationFailed       Code = "VALIDATION_FAILED"        // 400
	InvalidPath            Code = "INVALID_PATH"             // 400
	HashMismatch           Code = "HASH_MISMATCH"            // 400
	ChunkMissing           Code = "CHUNK_MISSING"            // 400
	BlobMissing            Code = "BLOB_MISSING"             // 400
	Unauthenticated        Code = "UNAUTHENTICATED"          // 401
	TokenExpired           Code = "TOKEN_EXPIRED"            // 401
	AccountDisabled        Code = "ACCOUNT_DISABLED"         // 403
	PasswordChangeRequired Code = "PASSWORD_CHANGE_REQUIRED" // 403
	Forbidden              Code = "FORBIDDEN"                // 403
	BranchProtected        Code = "BRANCH_PROTECTED"         // 403
	NotFound               Code = "NOT_FOUND"                // 404
	AlreadyExists          Code = "ALREADY_EXISTS"           // 409
	OutOfDate              Code = "OUT_OF_DATE"              // 409
	LockedByOther          Code = "LOCKED_BY_OTHER"          // 409
	NotAtHead              Code = "NOT_AT_HEAD"              // 409
	PathCaseConflict       Code = "PATH_CASE_CONFLICT"       // 409
	RepoArchived           Code = "REPO_ARCHIVED"            // 409
	JobRunning             Code = "JOB_RUNNING"              // 409
	FileTooLarge           Code = "FILE_TOO_LARGE"           // 413
	PayloadTooLarge        Code = "PAYLOAD_TOO_LARGE"        // 413
	ClientTooOld           Code = "CLIENT_TOO_OLD"           // 426
	RateLimited            Code = "RATE_LIMITED"             // 429
	Internal               Code = "INTERNAL"                 // 500
	Unavailable            Code = "UNAVAILABLE"              // 503
)

type entry struct {
	code    Code
	status  int
	message string
}

// table lists every code in the order of the specification. It is only read.
var table = []entry{
	{ValidationFailed, http.StatusBadRequest, "Некорректные данные запроса"},
	{InvalidPath, http.StatusBadRequest, "Недопустимый путь к файлу"},
	{HashMismatch, http.StatusBadRequest, "Хеш данных не совпал с ожидаемым"},
	{ChunkMissing, http.StatusBadRequest, "На сервере нет части данных файла"},
	{BlobMissing, http.StatusBadRequest, "На сервере нет содержимого файла"},
	{Unauthenticated, http.StatusUnauthorized, "Неверный логин или пароль, либо требуется вход"},
	{TokenExpired, http.StatusUnauthorized, "Сессия истекла, войдите снова"},
	{AccountDisabled, http.StatusForbidden, "Учётная запись отключена"},
	{PasswordChangeRequired, http.StatusForbidden, "Необходимо сменить пароль"},
	{Forbidden, http.StatusForbidden, "Недостаточно прав для этого действия"},
	{BranchProtected, http.StatusForbidden, "Ветка защищена: отправлять в неё изменения может только maintainer"},
	{NotFound, http.StatusNotFound, "Объект не найден или недоступен"},
	{AlreadyExists, http.StatusConflict, "Такое имя уже занято"},
	{OutOfDate, http.StatusConflict, "Файлы на сервере изменились: сначала получите последние изменения"},
	{LockedByOther, http.StatusConflict, "Файл заблокирован другим пользователем"},
	{NotAtHead, http.StatusConflict, "Это не последняя версия файла: сначала получите последние изменения"},
	{PathCaseConflict, http.StatusConflict, "Путь отличается от существующего только регистром букв"},
	{RepoArchived, http.StatusConflict, "Репозиторий в архиве: доступно только чтение"},
	{JobRunning, http.StatusConflict, "Задача обслуживания уже выполняется"},
	{FileTooLarge, http.StatusRequestEntityTooLarge, "Файл больше допустимого размера"},
	{PayloadTooLarge, http.StatusRequestEntityTooLarge, "Запрос слишком большой"},
	{ClientTooOld, http.StatusUpgradeRequired, "Версия программы устарела: обновите клиент"},
	{RateLimited, http.StatusTooManyRequests, "Слишком много попыток, повторите позже"},
	{Internal, http.StatusInternalServerError, "Внутренняя ошибка сервера"},
	{Unavailable, http.StatusServiceUnavailable, "Сервер временно недоступен, повторите попытку позже"},
}

func lookup(c Code) (entry, bool) {
	for _, e := range table {
		if e.code == c {
			return e, true
		}
	}
	return entry{}, false
}

// Codes returns every error code in the order of the specification.
func Codes() []Code {
	out := make([]Code, len(table))
	for i, e := range table {
		out[i] = e.code
	}
	return out
}

// Known reports whether c is a code of the specification.
func (c Code) Known() bool {
	_, ok := lookup(c)
	return ok
}

// Status returns the HTTP status code of c; unknown codes map to 500.
func (c Code) Status() int {
	if e, ok := lookup(c); ok {
		return e.status
	}
	return http.StatusInternalServerError
}

// DefaultMessage returns the Russian message of c that is used when the
// error has no more specific one.
func (c Code) DefaultMessage() string {
	if e, ok := lookup(c); ok {
		return e.message
	}
	e, _ := lookup(Internal) // INTERNAL is always in the table
	return e.message
}

// Error is an API error. It is the body of every error response (wrapped in
// Response) and a normal Go error on both sides of the connection.
type Error struct {
	// Code is the machine-readable code; clients branch on it only.
	Code Code `json:"code"`
	// Message is a Russian text suitable for the user.
	Message string `json:"message"`
	// Details carries code-specific data (see the Details types); it is
	// encoded as {} when empty.
	Details map[string]any `json:"details"`
	// RetryAfter is sent in the Retry-After header of RATE_LIMITED responses;
	// it is not part of the JSON body.
	RetryAfter time.Duration `json:"-"`
}

// New returns an error with the default message of code.
func New(code Code, details map[string]any) *Error {
	return &Error{Code: code, Message: code.DefaultMessage(), Details: details}
}

// Error implements error.
func (e *Error) Error() string {
	return string(e.Code) + ": " + e.Message
}

// Is reports whether target is an *Error with the same code, so that
// errors.Is(err, &apierr.Error{Code: apierr.NotFound}) works.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// Status returns the HTTP status code of the error.
func (e *Error) Status() int {
	return e.Code.Status()
}

// WithMessage returns a copy of the error with another message.
func (e *Error) WithMessage(message string) *Error {
	c := *e
	c.Message = message
	return &c
}

// DecodeDetails decodes the details into v, for example into *LockedByOtherDetails.
func (e *Error) DecodeDetails(v any) error {
	raw, err := json.Marshal(e.Details)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// MarshalJSON encodes the error; empty details become {}.
func (e *Error) MarshalJSON() ([]byte, error) {
	type plain Error // no methods: avoids recursion
	c := plain(*e)
	if c.Details == nil {
		c.Details = map[string]any{}
	}
	return json.Marshal(&c)
}

// Response is the body of an error response: {"error": {...}}.
type Response struct {
	Error *Error `json:"error"`
}

// From returns the *Error contained in err, if any.
func From(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

// CodeOf returns the code of the *Error contained in err, or "" if there is none.
func CodeOf(err error) Code {
	if e, ok := From(err); ok {
		return e.Code
	}
	return ""
}

// IsCode reports whether err contains an *Error with the given code.
func IsCode(err error, code Code) bool {
	return CodeOf(err) == code
}
