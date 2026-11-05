package openai

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestTransientErrorKeepsItsCauseAndHint(t *testing.T) {
	cause := errors.New("429: slow down")
	err := fmt.Errorf("provider: %w", &TransientError{Err: cause, RetryAfter: 2 * time.Second})

	var transient *TransientError
	if !errors.As(err, &transient) {
		t.Fatalf("errors.As(%v, *TransientError) = false", err)
	}
	if transient.RetryAfter != 2*time.Second {
		t.Fatalf("RetryAfter = %v, want 2s", transient.RetryAfter)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("errors.Is(%v, cause) = false", err)
	}
	if got, want := err.Error(), "provider: 429: slow down"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestErrContextSurvivesWrapping(t *testing.T) {
	// Retry and compaction classify with errors.Is, so a provider error that
	// wraps the sentinel has to keep its identity.
	err := fmt.Errorf("provider: %w", ErrContext)
	if !errors.Is(err, ErrContext) {
		t.Fatalf("errors.Is(%v, ErrContext) = false", err)
	}
	if got, want := err.Error(), "provider: context length exceeded"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestMessageRoundTrips(t *testing.T) {
	in := Message{
		Role:    RoleAssistant,
		Text:    "reading",
		Calls:   []CallPart{{ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"a.go"}`)}},
		Results: []ResultPart{{CallID: "c1", Content: "x", IsError: true}},
		Usage:   &Usage{In: 3, Out: 4, CacheRead: 5},
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}

	var out Message
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip = %+v, want %+v", out, in)
	}
}

func TestEmptyMessageOmitsOptionalFields(t *testing.T) {
	data, err := json.Marshal(Message{Role: RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), `{"role":"user"}`; got != want {
		t.Fatalf("Message = %s, want %s", got, want)
	}
}
