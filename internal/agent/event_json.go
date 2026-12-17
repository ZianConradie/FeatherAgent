package agent

import (
	"context"
	"encoding/json"
	"errors"
)

// eventJSON avoids recursive marshaling while preserving the default field
// names of Event on the wire.
type eventJSON Event

// MarshalJSON encodes the error as text. An error interface field otherwise
// marshals as an opaque object and cannot be decoded by JSON clients, which
// would drop terminal failed/cancelled events and create event sequence gaps.
func (e Event) MarshalJSON() ([]byte, error) {
	if e.Err == nil {
		return json.Marshal(eventJSON(e))
	}
	type wireEvent struct {
		eventJSON
		Err string
	}
	return json.Marshal(wireEvent{eventJSON: eventJSON(e), Err: e.Err.Error()})
}

// UnmarshalJSON decodes the wire error text back into an error, preserving
// cancellation identity for errors.Is checks.
func (e *Event) UnmarshalJSON(data []byte) error {
	type wireEvent struct {
		eventJSON
		Err *string
	}
	var wire wireEvent
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*e = Event(wire.eventJSON)
	if wire.Err != nil {
		switch *wire.Err {
		case context.Canceled.Error():
			e.Err = context.Canceled
		case context.DeadlineExceeded.Error():
			e.Err = context.DeadlineExceeded
		default:
			e.Err = errors.New(*wire.Err)
		}
	}
	return nil
}
