package rpcproto

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ErrInvalidMessage is returned for a frame that is not a valid message of 04 §11.3.
var ErrInvalidMessage = errors.New("rpcproto: invalid message")

// Kind is the kind of a message.
type Kind int

// Kinds of messages.
const (
	KindInvalid  Kind = iota
	KindRequest       // {id, method, params}
	KindResult        // {id, result}
	KindError         // {id, error}
	KindProgress      // {id, progress}
	KindEvent         // {event, data}
)

// Message is the envelope of every frame. Exactly one group of fields is
// set; Kind tells which.
type Message struct {
	ID       string          `json:"id,omitempty"`
	Method   string          `json:"method,omitempty"`
	Params   json.RawMessage `json:"params,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *Error          `json:"error,omitempty"`
	Progress *Progress       `json:"progress,omitempty"`
	Event    string          `json:"event,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
}

// Kind classifies the message, or returns KindInvalid when the fields do not
// form exactly one kind of message.
func (m *Message) Kind() Kind {
	var kinds []Kind
	if m.Method != "" {
		kinds = append(kinds, KindRequest)
	}
	if m.Result != nil {
		kinds = append(kinds, KindResult)
	}
	if m.Error != nil {
		kinds = append(kinds, KindError)
	}
	if m.Progress != nil {
		kinds = append(kinds, KindProgress)
	}
	if m.Event != "" {
		kinds = append(kinds, KindEvent)
	}
	if len(kinds) != 1 {
		return KindInvalid
	}
	k := kinds[0]
	if k == KindEvent {
		if m.ID != "" {
			return KindInvalid
		}
		return k
	}
	if m.ID == "" {
		return KindInvalid
	}
	return k
}

// NewRequest returns a request. params may be nil (sent as {}).
func NewRequest(id, method string, params any) (*Message, error) {
	raw, err := marshalParams(params)
	if err != nil {
		return nil, fmt.Errorf("encode params of %s: %w", method, err)
	}
	return &Message{ID: id, Method: method, Params: raw}, nil
}

// NewResult returns a successful response. result may be nil (sent as {}).
func NewResult(id string, result any) (*Message, error) {
	raw, err := marshalParams(result)
	if err != nil {
		return nil, fmt.Errorf("encode result: %w", err)
	}
	return &Message{ID: id, Result: raw}, nil
}

// NewErrorMessage returns an error response.
func NewErrorMessage(id string, e *Error) *Message {
	return &Message{ID: id, Error: e}
}

// NewProgressMessage returns a progress frame of the request id.
func NewProgressMessage(id string, p Progress) *Message {
	return &Message{ID: id, Progress: &p}
}

// NewEventMessage returns an event. data may be nil (sent as {}).
func NewEventMessage(event string, data any) (*Message, error) {
	raw, err := marshalParams(data)
	if err != nil {
		return nil, fmt.Errorf("encode data of %s: %w", event, err)
	}
	return &Message{Event: event, Data: raw}, nil
}

func marshalParams(v any) (json.RawMessage, error) {
	if v == nil {
		return json.RawMessage("{}"), nil
	}
	return json.Marshal(v)
}

// DecodeParams decodes the params of a request into v. Missing params are
// the same as {}. Unknown fields are ignored so that newer clients can talk
// to an older agent.
func (m *Message) DecodeParams(v any) error {
	return decodeRaw(m.Params, v)
}

// DecodeResult decodes the result of a response into v.
func (m *Message) DecodeResult(v any) error {
	return decodeRaw(m.Result, v)
}

// DecodeData decodes the data of an event into v.
func (m *Message) DecodeData(v any) error {
	return decodeRaw(m.Data, v)
}

func decodeRaw(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	return json.Unmarshal(raw, v)
}

// Conn sends and receives messages over a stream, one frame per message. Send
// and Recv may run in different goroutines, but two goroutines must not call
// the same one at once.
type Conn struct {
	r *Reader
	w *Writer
}

// NewConn returns a Conn over rw.
func NewConn(rw io.ReadWriter) *Conn {
	return &Conn{r: NewReader(rw), w: NewWriter(rw)}
}

// Send encodes m and writes it as one frame. It does not validate m.
func (c *Conn) Send(m *Message) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode message: %w", err)
	}
	return c.w.WriteFrame(payload)
}

// Recv reads one message. A frame that is not a valid message gives an error
// that wraps ErrInvalidMessage; the stream stays usable after it. The
// errors of Reader.Next (io.EOF, io.ErrUnexpectedEOF, ErrFrameTooLarge) are
// returned as they are.
func (c *Conn) Recv() (*Message, error) {
	payload, err := c.r.Next()
	if err != nil {
		return nil, err
	}
	var m Message
	if err := json.Unmarshal(payload, &m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMessage, err)
	}
	if m.Kind() == KindInvalid {
		return nil, fmt.Errorf("%w: the fields do not form one message", ErrInvalidMessage)
	}
	return &m, nil
}
