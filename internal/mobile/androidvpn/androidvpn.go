// Package androidvpn connects the mobile UI to Android's foreground tunnel
// service. MyGo builds the Kotlin implementation with the Android app.
package androidvpn

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"unicode/utf8"
)

// Transport exchanges a UTF-8 JSON object with the Android service.
//
//mygo:native
type Transport interface {
	Exchange(ctx context.Context, request string) (string, error)
}

var transport = sync.OnceValues(NewTransport)

// Call waits for a reply, including any Android consent prompt. Call it off
// the UI thread. A service rejection is an ok:false JSON response. Errors
// indicate cancellation, invalid framing or an unavailable native bridge.
func Call(ctx context.Context, request string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !strings.HasPrefix(strings.TrimSpace(request), "{") || !utf8.ValidString(request) || !json.Valid([]byte(request)) {
		return "", errors.New("Android 请求必须是 UTF-8 JSON 对象")
	}
	t, err := transport()
	if err != nil {
		return "", err
	}
	return t.Exchange(ctx, request)
}
