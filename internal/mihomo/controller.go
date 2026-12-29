package mihomo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

var ErrController = errors.New("无法完成 Mihomo 私有控制请求")

// Mihomo skips bearer authentication on its local socket and chmods the socket
// itself to 0666. Access must therefore be restricted on the containing directory.
type controller struct {
	socket string
	http   *http.Client
}

func newController() (*controller, error) {
	dir, err := os.MkdirTemp("", "nm-")
	if err != nil {
		return nil, ErrController
	}
	socket := filepath.Join(dir, "c")
	// Keep the path below sun_path on all supported desktop platforms.
	if !filepath.IsAbs(socket) || len(socket) > 103 || protectDirectory(dir) != nil {
		os.Remove(dir)
		return nil, ErrController
	}
	c := &controller{socket: socket}
	c.http = &http.Client{
		Transport:     &http.Transport{DialContext: c.dial, IdleConnTimeout: 30 * time.Second, DisableCompression: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c, nil
}

func (c *controller) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return new(net.Dialer).DialContext(ctx, "unix", c.socket)
}

func (c *controller) close() {
	c.http.CloseIdleConnections()
	os.Remove(c.socket)
	os.Remove(filepath.Dir(c.socket))
}

// Never return the URL, request, controller error body or raw JSON decode errors.
// They can contain subscription URLs, credentials, user paths and node details.
func (c *controller) request(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return ErrController
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, body)
	if err != nil {
		return ErrController
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrController
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%w (HTTP %d)", ErrController, res.StatusCode)
	}
	if output != nil {
		const limit = 16 << 20
		data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || len(data) > limit || json.Unmarshal(data, output) != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrController
		}
	}
	return nil
}

var versionPattern = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,80}$`)

func (c *controller) verify(ctx context.Context, want inbounds) error {
	var got inbounds
	if err := c.request(ctx, http.MethodGet, "/configs", nil, &got); err != nil {
		return err
	}
	// The core can return 204 even when a listener failed to bind.
	if (!want.AllowLAN || want.BindAddress == "") && got.BindAddress == "*" {
		got.BindAddress = want.BindAddress
	}
	if got != want {
		return ErrListener
	}
	// If the UDP bind fails after the TCP bind, Mihomo v1.19.36 closes
	// the mixed listener but /configs can still report its old TCP port.
	// Confirm it actually accepts a connection, without sending any data.
	if host := want.loopback(); host != "" && want.Mixed != 0 {
		dialer := net.Dialer{Timeout: 300 * time.Millisecond}
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(want.Mixed)))
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrListener
		}
		conn.Close()
	}
	return nil
}

func (c *controller) reload(ctx context.Context, raw []byte, want inbounds) error {
	payload := map[string]string{"payload": string(raw)}
	if err := c.request(ctx, http.MethodPut, "/configs?force=true", payload, nil); err != nil {
		return err
	}
	return c.verify(ctx, want)
}
