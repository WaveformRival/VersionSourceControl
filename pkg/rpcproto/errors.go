package rpcproto

import (
	"encoding/json"
	"errors"
	"time"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// Error codes that the agent adds to the server codes of 03 §2 (04 §13).
// Server codes are passed through unchanged.
const (
	CodeInvalidParams         = "INVALID_PARAMS"
	CodeUnknownMethod         = "UNKNOWN_METHOD"
	CodeNotAllowedForClient   = "NOT_ALLOWED_FOR_CLIENT"
	CodeWorkspaceNotFound     = "WORKSPACE_NOT_FOUND"
	CodePathOutsideWorkspace  = "PATH_OUTSIDE_WORKSPACE"
	CodeWorkspaceBusy         = "WORKSPACE_BUSY"
	CodeServerUnreachable     = "SERVER_UNREACHABLE"
	CodeAuthRequired          = "AUTH_REQUIRED"
	CodeCertUntrusted         = "CERT_UNTRUSTED"
	CodeCertChanged           = "CERT_CHANGED"
	CodeConflictsPresent      = "CONFLICTS_PRESENT"
	CodeLocalChangesPresent   = "LOCAL_CHANGES_PRESENT"
	CodeNothingToCommit       = "NOTHING_TO_COMMIT"
	CodeFileInUse             = "FILE_IN_USE"
	CodeFileChangedDuringSend = "FILE_CHANGED_DURING_UPLOAD"
	CodeCanceled              = "CANCELLED" //nolint:misspell // the spelling is part of the contract (04 §13)
	CodeRootNotEmpty          = "ROOT_NOT_EMPTY"
	CodeRootOverlaps          = "ROOT_OVERLAPS_WORKSPACE"
	CodePendingCommit         = "PENDING_COMMIT"
	CodeInternal              = "INTERNAL"
)

// agentCodes lists the codes of 04 §13 in the order of the specification.
var agentCodes = []string{
	CodeInvalidParams, CodeUnknownMethod, CodeNotAllowedForClient, CodeWorkspaceNotFound,
	CodePathOutsideWorkspace, CodeWorkspaceBusy, CodeServerUnreachable, CodeAuthRequired,
	CodeCertUntrusted, CodeCertChanged, CodeConflictsPresent, CodeLocalChangesPresent,
	CodeNothingToCommit, CodeFileInUse, CodeFileChangedDuringSend, CodeCanceled,
	CodeRootNotEmpty, CodeRootOverlaps, CodePendingCommit, CodeInternal,
}

// Codes returns every code that a client can receive: the server codes of
// 03 §2 followed by the agent codes of 04 §13 that are not already among them
// (INTERNAL is in both lists).
func Codes() []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range apierr.Codes() {
		out = append(out, string(c))
		seen[string(c)] = true
	}
	for _, c := range agentCodes {
		if !seen[c] {
			out = append(out, c)
			seen[c] = true
		}
	}
	return out
}

// Error is the error of a response. Its JSON is the same as the body of a
// server error, but Code is a plain string because it can be a server code
// or an agent code. Clients branch on Code only.
type Error struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

// NewError returns an error with the given code and message and no details.
func NewError(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// WithDetails returns the error with its details replaced.
func (e *Error) WithDetails(details map[string]any) *Error {
	e.Details = details
	return e
}

// FromAPI converts an error of the server API; the agent returns such errors unchanged.
func FromAPI(e *apierr.Error) *Error {
	return &Error{Code: string(e.Code), Message: e.Message, Details: e.Details}
}

// Error implements error.
func (e *Error) Error() string {
	return e.Code + ": " + e.Message
}

// Is reports whether target is an *Error with the same code, so that
// errors.Is(err, &rpcproto.Error{Code: rpcproto.CodeCanceled}) works.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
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

// DecodeDetails decodes the details into v, for example into *BusyDetails.
func (e *Error) DecodeDetails(v any) error {
	raw, err := json.Marshal(e.Details)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// CodeOf returns the code of the *Error contained in err, or "" if there is none.
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// IsCode reports whether err contains an *Error with the given code.
func IsCode(err error, code string) bool {
	return CodeOf(err) == code
}

// Details of the errors that the agent creates itself (04 §13, §8.1, §3.1).

// BusyDetails are the details of WORKSPACE_BUSY: the running heavy operation.
type BusyDetails struct {
	OpID string `json:"op_id"`
	Kind string `json:"kind"`
}

// PathsDetails are the details of the errors that the agent finds by a local
// check: NOT_AT_HEAD, OUT_OF_DATE, LOCAL_CHANGES_PRESENT, CONFLICTS_PRESENT,
// FILE_IN_USE and others that list paths.
type PathsDetails struct {
	Paths api.List[string] `json:"paths"`
}

// PendingCommitDetails are the details of PENDING_COMMIT: the journaled commit
// that the server has not confirmed, and why (04 §6.6). Message and Paths are
// empty when the record of the journal cannot be read.
type PendingCommitDetails struct {
	Message string           `json:"message"`
	Paths   api.List[string] `json:"paths"`
	Reason  string           `json:"reason"`
}

// CertUntrustedDetails are the details of CERT_UNTRUSTED.
type CertUntrustedDetails struct {
	Fingerprint string    `json:"fingerprint"`
	Subject     string    `json:"subject"`
	NotAfter    time.Time `json:"not_after"`
}

// CertChangedDetails are the details of CERT_CHANGED.
type CertChangedDetails struct {
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

// Failure is a file that an operation could not process.
type Failure struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}
