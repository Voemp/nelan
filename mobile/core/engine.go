package core

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

var (
	service struct {
		sync.Mutex
		active  *session
		protect func(int) bool
		failure error
	}
	stopped = errors.New("移动内核未启动")
)

// SetProtect supplies the synchronous Android VpnService.protect callback.
// Only install or remove it with the session stopped.
func SetProtect(fn func(int) bool) {
	service.Lock()
	defer service.Unlock()
	if service.active == nil {
		service.protect = fn
	}
}

type session struct {
	mode string
	// A YAML digest alone cannot identify a live choice. A restart, an
	// intervening edit or two opposite selections can restore the digest.
	selectionID string
	config      *configuration
	mixed       *mixedListener
	packets     *packetLink
	gate        *ingress
	guard       *socketGuard
	blocked     atomic.Uint64
}

// Call serializes control operations for the one process-wide instance.
// The caller owns the approved UTF-8 source and its revision. No plaintext
// profile, controller secret or recovery journal is written by this module.
func Call(req Request) Response {
	service.Lock()
	defer service.Unlock()
	var err error
	switch req.Op {
	case "review":
		var candidate *reviewed
		candidate, err = review(req.YAML)
		if err == nil {
			return candidate.preview()
		}
	case "start", "recover":
		if service.active != nil {
			err = errors.New("已有运行中的移动内核")
			break
		}
		service.active, err = start(req)
		if err == nil {
			service.failure = nil
		}
	case "reload":
		if service.active == nil {
			err = stopped
			break
		}
		err = service.active.reload(req)
	case "select":
		s := service.active
		if s == nil {
			err = stopped
			break
		}
		if req.Base != "" && req.Base != s.config.preview.Revision {
			err = errRevision
			break
		}
		if req.SelectionID != "" && req.SelectionID != s.selectionID {
			err = errors.New("代理选择已变化，请刷新后重新选择")
			break
		}
		choice := s.config.choices[req.Group]
		if choice == nil {
			err = errors.New("仅可切换已配置的手动策略组")
			break
		}
		err = choice.choose(req.Node)
		if err == nil {
			s.selectionID = rand.Text()
		}
	case "stop":
		if s := service.active; s != nil {
			s.stop()
			service.active = nil
		}
		service.failure = nil
	case "snapshot":
		err = service.failure
	default:
		err = errors.New("未知的移动内核操作")
	}
	out := emptyResponse()
	if s := service.active; s != nil && req.Op != "review" {
		out = s.config.snapshot()
		out.Mode = s.mode
		out.SelectionID = s.selectionID
		out.BlockedSockets = s.blocked.Load()
	}
	if err != nil {
		out.OK = false
		out.Error = err.Error()
	}
	return out
}

func approved(req Request, mode string) (*reviewed, error) {
	r, err := review(req.YAML)
	if err != nil {
		return nil, err
	}
	if req.Revision != r.doc.Version {
		return nil, errRevision
	}
	if mode == "loopback" {
		if r.doc.MixedPort == 0 {
			return nil, errors.New("本机代理模式需要设置 mixed-port")
		}
	} else if !r.raw.DNS.Enable {
		return nil, errDNS
	}
	return r, nil
}

func privateHome(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) == path {
		return errors.New("需要应用专用目录的绝对路径")
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return errors.New("无法创建内核专用目录")
	}
	entry, err := os.Lstat(path)
	if err != nil || !entry.IsDir() || entry.Mode()&os.ModeSymlink != 0 {
		return errors.New("内核专用目录不可用")
	}
	C.SetHomeDir(path)
	return nil
}

func start(req Request) (*session, error) {
	switch req.Mode {
	case "packet", "loopback":
		if req.FD != 0 || runtime.GOOS == "android" {
			return nil, errors.New("Android 必须使用授权描述符模式，其余平台不得传入描述符")
		}
	case "android":
		if req.FD < 3 || service.protect == nil {
			return nil, errors.New("Android 需要授权 TUN 和 VpnService.protect 回调")
		}
	default:
		return nil, errors.New("未知的移动接入模式")
	}
	r, err := approved(req, req.Mode)
	if err != nil {
		return nil, err
	}
	if err := privateHome(req.Home); err != nil {
		return nil, err
	}
	mixed, err := bindMixed(r.doc.MixedPort)
	if err != nil {
		return nil, err
	}
	cfg, err := compile(r, nil)
	if err != nil {
		mixed.close()
		return nil, err
	}
	s := &session{mode: req.Mode, selectionID: rand.Text(), config: cfg, mixed: mixed}
	if req.Mode != "loopback" {
		var device io.ReadWriteCloser
		if req.Mode == "android" {
			device, err = borrowTUN(req.FD)
		}
		if err == nil {
			s.packets, err = newPacketLink(device)
		}
		if err != nil {
			mixed.close()
			cfg.close()
			return nil, err
		}
	}
	statistic.DefaultManager.ResetStatistic()
	s.resume()
	if s.mode == "packet" {
		packetFlow.Store(s.packets)
	}
	if s.mode == "android" {
		s.packets.pump(s.deviceFailed)
	}
	cfg.startChecks()
	return s, nil
}

func (s *session) deviceFailed() {
	service.Lock()
	defer service.Unlock()
	if service.active == s {
		s.stop()
		service.active = nil
		service.failure = errors.New("系统 VPN 数据通道已关闭，请重新获取授权")
	}
}

func (s *session) resume() {
	s.guard = &socketGuard{port: s.config.preview.MixedPort, blocked: &s.blocked, protect: service.protect}
	s.gate = newIngress()
	s.config.activate()
	egress.Store(s.guard)
	s.config.dials.Store(s.gate)
	if s.packets != nil {
		s.packets.gate.Store(s.gate)
	}
	if s.mixed != nil {
		s.mixed.gate.Store(s.gate)
	}
}

func (s *session) pause() {
	if s.packets != nil {
		s.packets.gate.Store(nil)
	}
	s.config.dials.Store(nil)
	s.guard.revoke()
	tunnel.OnSuspend()
	if s.mixed != nil {
		s.mixed.gate.Store(nil)
	}
	s.gate.drain()
	clearConfiguration()
}

func (s *session) stop() {
	packetFlow.Store(nil)
	s.pause()
	s.packets.close()
	s.mixed.close()
	s.config.close()
}

func (s *session) reload(req Request) error {
	if req.Base != s.config.preview.Revision {
		return errRevision
	}
	if req.Mode != "" || req.FD != 0 || req.Home != "" {
		return errors.New("切换系统 VPN 资源前请先停止内核")
	}
	candidate, err := approved(req, s.mode)
	if err != nil {
		return err
	}
	if req.Base == req.Revision {
		return nil
	}
	next := s.mixed
	if candidate.doc.MixedPort != s.config.preview.MixedPort {
		next, err = bindMixed(candidate.doc.MixedPort)
		if err != nil {
			return err
		}
	}
	// ParseRawConfig changes process-global settings transiently. Quiesce
	// before entering it. Keep the original listeners and compiled policy
	// available until the replacement has passed all checks.
	s.pause()
	cfg, err := compile(candidate, s.config)
	if err != nil {
		if next != s.mixed {
			next.close()
		}
		s.resume()
		return err
	}
	if next != s.mixed {
		s.mixed.close()
	}
	s.config.close()
	s.mixed, s.config = next, cfg
	s.selectionID = rand.Text()
	s.resume()
	s.config.startChecks()
	return nil
}
