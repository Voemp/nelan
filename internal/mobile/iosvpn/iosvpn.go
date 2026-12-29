// Package iosvpn connects the mobile UI to the iOS Packet Tunnel extension.
package iosvpn

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"runtime"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
)

const pluginID = "nelanVPN"

// Call must run off the UI thread. A user decision or a core error is a JSON
// response with ok=false. Only transport errors and cancellation are Go errors.
func Call(ctx context.Context, request string) (string, error) {
	if runtime.GOOS != "ios" {
		return "", errors.ErrUnsupported
	}
	return call(ctx, request, mygo.Native(pluginID).Call)
}

type invokeFunc func(context.Context, string, any, any) error

func call(ctx context.Context, request string, invoke invokeFunc) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Marshal would replace invalid UTF-8 and change the reviewed document.
	var command struct{ Op string }
	if !utf8.ValidString(request) || json.Unmarshal([]byte(request), &command) != nil || command.Op == "" {
		return "", errors.New("iOS VPN 请求必须是有效的 UTF-8 JSON")
	}
	id := rand.Text()
	var response json.RawMessage
	err := invoke(ctx, "call", map[string]string{"id": id, "op": command.Op, "request": request}, &response)
	if err != nil {
		if ctx.Err() != nil {
			// MyGo cancellation only stops waiting. Also invalidate any pending
			// authorization so a late system reply cannot start a new tunnel.
			go func() {
				cancelCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = invoke(cancelCtx, "cancel", map[string]string{"id": id}, nil)
			}()
		}
		return "", err
	}
	var envelope struct{ OK *bool }
	if json.Unmarshal(response, &envelope) != nil || envelope.OK == nil {
		return "", errors.New("iOS VPN 扩展未返回有效结果")
	}
	return string(response), nil
}
