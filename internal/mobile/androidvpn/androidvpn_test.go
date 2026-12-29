package androidvpn

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
)

func TestCallCanceledBeforeEnteringAndroid(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Call(ctx, `{"op":"start"}`); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestInvalidRequestsNeverEnterTransport(t *testing.T) {
	for _, input := range []string{"", "null", "[]", `"start"`, `{"yaml":"private"`, "{\"x\":\"\xff\"}"} {
		if _, err := Call(t.Context(), input); err == nil || errors.Is(err, errors.ErrUnsupported) || strings.Contains(err.Error(), "private") {
			t.Fatalf("invalid request: %v", err)
		}
	}
}

func TestUnsupportedHosts(t *testing.T) {
	if runtime.GOOS == "android" {
		t.Skip("host-only test")
	}
	if _, err := Call(t.Context(), "  {\"op\":\"snapshot\"}"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("an Android tunnel on %s must be unavailable: %v", runtime.GOOS, err)
	}
}
