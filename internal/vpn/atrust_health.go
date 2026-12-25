package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/client/atrust/auth"
)

var (
	ErrSessionExpired = errors.New("aTrust 会话已过期")
	ErrSessionRotated = errors.New("aTrust 会话已续期")
)

type sessionHealth struct {
	spa     bool
	checkMu sync.Mutex // serialize refreshes without blocking snapshots or tunnel dials
	mu      sync.Mutex
	gateway string
	sid     string
	data    auth.ClientAuthData
	dial    client.DialContextFunc
	save    func([]byte) error

	// control is the persistent control-plane session used by Refresh. Keeping
	// it across checks preserves the CSRF token and cookie jar state that the
	// gateway may require for subsequent session maintenance requests.
	control *auth.Session
	compat  *atrustPwdSession
}

type healthContextKey struct{}

// A refresh can open multiple connections (a follow-up verification or a
// format retry). Finish closing them before the next refresh can use the
// same HTTP transport. An asynchronous close can interrupt the next GET
// after the server has rotated its SID, causing a replay with stale cookies.
type healthCheck struct {
	ctx   context.Context
	mu    sync.Mutex
	conns []net.Conn
}

func (c *healthCheck) close() {
	c.mu.Lock()
	conns := c.conns
	c.conns = nil
	c.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

// net/http may detach a dial from request cancellation. Restore the lifetime
// of this particular check, including for dials that have not connected yet.
func (h *sessionHealth) dialCheck(ctx context.Context, network, address string) (net.Conn, error) {
	check, ok := ctx.Value(healthContextKey{}).(*healthCheck)
	if !ok || h.dial == nil {
		return nil, errors.New("网关连接不可用")
	}
	conn, err := h.dial(check.ctx, network, address)
	if err != nil {
		return nil, err
	}
	check.mu.Lock()
	if err := check.ctx.Err(); err != nil {
		check.mu.Unlock()
		_ = conn.Close()
		return nil, err
	}
	check.conns = append(check.conns, conn)
	check.mu.Unlock()
	return conn, nil
}

func (h *sessionHealth) refresh(ctx context.Context, previous string, data auth.ClientAuthData) (auth.LoginResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	check := &healthCheck{ctx: ctx}
	defer func() {
		cancel()
		check.close()
	}()
	ctx = context.WithValue(ctx, healthContextKey{}, check)
	// The upstream session takes a raw dialer and cannot add the gateway's
	// SPA extension. Reuse our login transport, including its cookie jar and
	// CSRF state, instead of reinitializing it on every health check.
	if h.spa && h.compat == nil {
		h.compat = newATrustLoginSession(h.gateway, data, h.dialCheck, nil, nil)
		h.compat.httpClient.CheckRedirect = sameGatewayRedirect
		if previous != "" {
			h.compat.httpClient.Jar.SetCookies(&url.URL{Scheme: "https", Host: h.gateway}, []*http.Cookie{{Name: "sid", Value: previous, Path: "/"}})
		}
	}
	if h.compat == nil {
		if h.control == nil {
			h.control = auth.NewSessionContext(context.Background(), h.gateway, nil, h.dialCheck)
			h.control.Restore(data.DeviceID, previous, data.Cookies)
		}
		result, err := h.control.Refresh(ctx)
		// Some controllers use numeric authId/pubKeyExp or quoted flags.
		// Only retry a read-only request on that specific parsing failure.
		var mismatch *json.UnmarshalTypeError
		if !errors.As(err, &mismatch) {
			return result, err
		}
		switch mismatch.Field {
		case "code", "data.isLogin", "data.pubKeyExp", "data.antiMITMAttackData.enable", "data.antiMITMAttackData.antiMITMRequest":
		case "enable", "antiMITMRequest":
			// Upstream's nested UnmarshalJSON reports these without a path.
			if mismatch.Struct != "plain" {
				return result, err
			}
		default:
			if !strings.HasPrefix(mismatch.Field, "data.authServerInfoList.") || !strings.HasSuffix(mismatch.Field, ".authId") {
				return result, err
			}
		}
		snapshot, err := h.control.Snapshot()
		if err != nil {
			return auth.LoginResult{}, err
		}
		data.Cookies = snapshot.Cookies
		h.compat = newATrustLoginSession(h.gateway, data, h.dialCheck, nil, nil)
		h.compat.httpClient.CheckRedirect = sameGatewayRedirect
	}
	defer h.compat.httpClient.CloseIdleConnections()
	cfg, err := h.compat.fetchAuthConfig(ctx, configRefresh)
	if expiredAuthConfig(err) {
		return auth.LoginResult{}, auth.ErrSessionInvalid
	}
	if err != nil {
		return auth.LoginResult{}, err
	}
	if *cfg.IsLogin != 1 {
		return auth.LoginResult{}, auth.ErrSessionInvalid
	}
	if cfg.AntiMITM.Enable != 0 {
		// Keep the upstream controller's full verification for these gateways.
		h.compat = nil
		return auth.LoginResult{}, errors.New("网关安全校验配置格式不兼容")
	}
	h.compat.csrfToken = cfg.CSRF
	if h.compat.csrfToken == "" {
		h.compat.csrfToken = cfg.Security.CSRF
	}
	snapshot, sid := h.compat.clientAuthData(true)
	if strings.TrimSpace(sid) == "" {
		return auth.LoginResult{}, auth.ErrSessionInvalid
	}
	return auth.LoginResult{SID: sid, Cookies: snapshot.Cookies}, nil
}

func (s *Session) CheckSession(ctx context.Context) error {
	if s.ec != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.ec.isExpired() {
			return ErrSessionExpired
		}
		return nil
	}
	return s.health.check(ctx)
}

// ClientData returns the latest serialized auth.ClientAuthData snapshot for this session.
func (s *Session) ClientData() ([]byte, error) {
	if s == nil {
		return nil, nil
	}
	if s.ec != nil {
		return s.ec.clientData()
	}
	return s.health.clientData()
}

func (h *sessionHealth) clientData() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.data.DeviceID == "" && len(h.data.Cookies) == 0 && len(h.data.MACAddresses) == 0 && len(h.data.ServerVersionInfo) == 0 {
		return nil, nil
	}
	return json.Marshal(h.data)
}

func (h *sessionHealth) currentSID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sid
}

func (h *sessionHealth) check(ctx context.Context) error {
	h.checkMu.Lock()
	defer h.checkMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	h.mu.Lock()
	previous, data := h.sid, h.data
	h.mu.Unlock()

	result, err := h.refresh(ctx, previous, data)
	if errors.Is(err, auth.ErrSessionInvalid) {
		return ErrSessionExpired
	}
	if err != nil {
		return err
	}
	data.Cookies = result.Cookies
	h.mu.Lock()
	h.sid, h.data = result.SID, data
	h.mu.Unlock()

	// Saving takes the service lock. Disconnect and Close may already hold
	// that lock while taking a snapshot, so never hold mu across this call.
	var saveErr error
	if h.save != nil {
		value, err := json.Marshal(data)
		if err != nil {
			saveErr = err
		} else {
			saveErr = h.save(value)
		}
	}
	if result.SID != previous {
		if saveErr != nil {
			return errors.Join(ErrSessionRotated, saveErr)
		}
		return ErrSessionRotated
	}
	return saveErr
}
