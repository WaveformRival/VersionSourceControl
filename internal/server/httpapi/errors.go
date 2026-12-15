package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"

	"avcs/pkg/api/apierr"
)

// WriteJSON writes v as JSON with the given status. The body is encoded
// first, so that an encoding failure still gives a clean error response.
func WriteJSON(w http.ResponseWriter, status int, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode the response: %w", err)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, err = w.Write(append(body, '\n'))
	return err
}

// writeErrorBody writes an API error with its status. It is used where the
// error is already known (panic, draining).
func writeErrorBody(w http.ResponseWriter, e *apierr.Error) {
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(e.RetryAfter.Seconds()))))
	}
	// A failure to write means that the client is gone; there is nobody to tell.
	_ = WriteJSON(w, e.Status(), apierr.Response{Error: e})
}

// writeError writes the error that a handler returned.
func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var maxBytes *http.MaxBytesError
	var apiErr *apierr.Error
	switch {
	case errors.As(err, &apiErr):
		writeErrorBody(w, apiErr)
		if apiErr.Status() >= 500 {
			s.logHandlerError(r, err)
		}
	case errors.As(err, &maxBytes):
		writeErrorBody(w, apierr.NewPayloadTooLarge(maxBytes.Limit))
	case r.Context().Err() != nil:
		// The client went away or the request ended: nobody reads the answer.
		s.d.Logger.Debug("request ended before the answer", "request_id", RequestID(r.Context()), "error", err.Error())
	default:
		s.logHandlerError(r, err)
		writeErrorBody(w, apierr.NewInternal(RequestID(r.Context())))
	}
}

func (s *Server) logHandlerError(r *http.Request, err error) {
	s.d.Logger.Error("handler failed", "request_id", RequestID(r.Context()),
		"method", r.Method, "path", r.URL.Path, "error", err.Error())
}

// WriteError writes err as the response of the request, like the server does
// for the error that a Handler returns. It is for code that must answer in
// the middle of a stream.
func (s *Server) WriteError(w http.ResponseWriter, r *http.Request, err error) {
	s.writeError(w, r, err)
}

// DecodeJSON reads one JSON value from the body of r into v. It returns
// *apierr.Error VALIDATION_FAILED for an empty, broken or mistyped body, and
// passes on an error of the body limit, which the server writes as 413.
func DecodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		return jsonError(err)
	}
	// Anything after the value is a mistake of the client.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return apierr.NewValidationFailed("body", "после JSON-значения есть лишние данные")
		}
		return jsonError(err)
	}
	return nil
}

func jsonError(err error) error {
	var maxBytes *http.MaxBytesError
	var syntax *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &maxBytes):
		return err
	case errors.Is(err, io.EOF):
		return apierr.NewValidationFailed("body", "тело запроса пустое")
	case errors.Is(err, io.ErrUnexpectedEOF):
		return apierr.NewValidationFailed("body", "JSON оборван")
	case errors.As(err, &syntax):
		return apierr.NewValidationFailed("body", fmt.Sprintf("неверный JSON: ошибка на позиции %d", syntax.Offset))
	case errors.As(err, &typeErr):
		field := typeErr.Field
		if field == "" {
			field = "body"
		}
		return apierr.NewValidationFailed(field, fmt.Sprintf("ожидается значение типа %s", typeErr.Type))
	case errors.Is(err, context.Canceled):
		return err
	default:
		return apierr.NewValidationFailed("body", "тело запроса не удалось разобрать")
	}
}
