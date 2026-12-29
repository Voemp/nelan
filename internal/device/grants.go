package device

import (
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
)

type Permissions struct {
	Exit, Secure, Config, Diagnostics bool
}

// Only explicit permissions persist. Starting the app never opts into
// networking, sharing, system takeover or downloading a configuration.
type grantFile struct {
	Owner string
	Peers map[string]Permissions
}

func (g grantFile) forPeer(owner, id string) Permissions {
	if owner == "" || owner != g.Owner || id == "" || owner == id {
		return Permissions{}
	}
	p := g.Peers[id]
	p.Secure = p.Secure && p.Exit
	return p
}

const grantsName = "device-grants.json"

func loadGrants(dir string) (grantFile, error) {
	b, err := os.ReadFile(filepath.Join(dir, grantsName))
	if errors.Is(err, os.ErrNotExist) {
		return grantFile{}, nil
	}
	var g grantFile
	if err != nil || json.Unmarshal(b, &g) != nil || g.Owner == "" || g.Peers == nil {
		return grantFile{}, errors.New("设备授权文件无法读取，未启用设备服务")
	}
	return g, nil
}

func (g grantFile) save(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".device-grants-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(g)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, grantsName))
}

// SetPermissions requires a device in the current authenticated network map.
// Removing Exit always removes Secure too. Config and Diagnostics are separate.
func (s *Service) SetPermissions(id string, p Permissions) error {
	s.control.Lock()
	defer s.control.Unlock()
	s.mu.Lock()
	owner := s.state.Self.ID
	_, exists := s.state.Peer(id)
	if !s.state.Self.Online || !exists || id == owner || id == "" {
		s.mu.Unlock()
		return ErrIdentity
	}
	g := grantFile{Owner: owner, Peers: make(map[string]Permissions)}
	if s.grants.Owner == owner {
		maps.Copy(g.Peers, s.grants.Peers)
	}
	s.mu.Unlock()
	p.Secure = p.Secure && p.Exit
	if p == (Permissions{}) {
		delete(g.Peers, id)
	} else {
		g.Peers[id] = p
	}
	if err := g.save(s.opts.Dir); err != nil {
		return errors.New("保存设备授权失败，原授权仍然有效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grants = g
	s.revokeLocked()
	s.changedLocked()
	return nil
}

func (s *Service) SetSharing(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	if on && (!s.state.Self.Online || !s.state.HostReady) {
		return ErrUnavailable
	}
	s.state.Sharing = on
	s.revokeLocked()
	s.changedLocked()
	return nil
}

// InvalidateAccess closes protected connections after a provider or approved
// resource change. Ordinary connections and the explicit grants survive.
func (s *Service) InvalidateAccess() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for f := range s.flows {
		if f.secure {
			f.cancel()
		}
	}
	s.hosted = slices.DeleteFunc(s.hosted, func(r *record) bool { return r.Outcome == HostSecure })
	s.changedLocked()
}

func (s *Service) revokeLocked() {
	for f := range s.flows {
		if s.authorizeLocked(f) != nil {
			f.cancel()
		}
	}
	s.hosted = slices.DeleteFunc(s.hosted, func(r *record) bool {
		return s.authorizeLocked(&flow{owner: r.HostID, peer: r.TerminalID, op: opConnect, secure: r.Outcome == HostSecure}) != nil
	})
}

func (s *Service) authorizeLocked(f *flow) error {
	st := &s.state
	peer, ok := st.Peer(f.peer)
	if !st.Self.Online || !ok || !peer.Online || f.owner != st.Self.ID {
		return ErrIdentity
	}
	p := s.grants.forPeer(st.Self.ID, f.peer)
	switch f.op {
	case opStatus:
		return nil
	case opConfig:
		if p.Config && s.opts.Config != nil {
			return nil
		}
	case opDiagnostics:
		if p.Diagnostics && s.opts.Diagnostics != nil {
			return nil
		}
	case opConnect, opInspect:
		if !p.Exit || f.details && !p.Diagnostics {
			return ErrDenied
		}
		if !st.Sharing || !st.HostReady {
			return ErrUnavailable
		}
		if f.secure && (!p.Secure || !st.SecureReady) {
			return ErrProtected
		}
		return nil
	}
	return ErrDenied
}
