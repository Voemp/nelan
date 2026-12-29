package iosvpn

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"testing"
	"time"
)

func TestCallPreservesRequestAndBusinessFailure(t *testing.T) {
	const request = `{"op":"review","yaml":"# 中文 e\u0301\r\nmode: rule\n"}`
	const failure = `{"ok":false,"code":"review_unavailable","error":"需确认后校验"}`
	response, err := call(t.Context(), request, func(_ context.Context, method string, args, out any) error {
		m := args.(map[string]string)
		if method != "call" || m["id"] == "" || m["request"] != request {
			t.Fatal("unexpected native invocation")
		}
		return json.Unmarshal([]byte(failure), out)
	})
	if err != nil || response != failure {
		t.Fatalf("got %q, %v", response, err)
	}
}

func TestCallRejectsInvalidInputAndReply(t *testing.T) {
	for _, request := range []string{"", "{", "{\"op\":\"\xff\"}"} {
		if _, err := call(t.Context(), request, nil); err == nil {
			t.Fatal("invalid request accepted")
		}
	}
	for _, result := range []string{"null", "{}", `{"ok":1}`} {
		if _, err := call(t.Context(), `{"op":"snapshot"}`, func(_ context.Context, _ string, _, out any) error {
			return json.Unmarshal([]byte(result), out)
		}); err == nil {
			t.Fatal("missing or invalid success flag accepted")
		}
	}
	if runtime.GOOS != "ios" {
		if _, err := Call(t.Context(), `{"op":"start"}`); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatal("unexpectedly available on another platform")
		}
	}
}

func TestCallCancelsOnlyTheOutstandingRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var id string
	cancelled := make(chan string, 1)
	_, err := call(ctx, `{"op":"start"}`, func(ctx context.Context, method string, args, out any) error {
		m := args.(map[string]string)
		if method == "cancel" {
			if ctx.Err() == nil && len(m) == 1 && out == nil {
				cancelled <- m["id"]
			}
			return nil
		}
		id = m["id"]
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case got := <-cancelled:
		if got == "" || got != id {
			t.Fatal("cancellation did not match request")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no native cancellation")
	}
	if _, err := call(ctx, `{"op":"start"}`, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-cancelled request reached the bridge")
	}
}
