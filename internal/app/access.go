package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"slices"

	"nelan/internal/network/routing"
	"nelan/internal/store"
	"nelan/internal/vpn"
)

// AccessScope is a point-in-time view of the gateway applications. Offline
// and disabled entries remain visible so their destinations can be blocked.
// It deliberately excludes SSH jump targets, credentials and login prompts.
type AccessScope struct {
	Profiles []AccessProfile
	Choices  []store.Choice
}

type AccessProfile struct {
	ID        string
	Key       [32]byte
	Online    bool
	Resources []routing.Resource
	Disabled  map[string]bool
}

// AccessRoute identifies the exact gateway application a tunnel would use.
// Chosen distinguishes an explicit per-target pin from an unpinned match.
type AccessRoute struct {
	ProfileID string
	Key       [32]byte
	Resource  routing.Resource
	Chosen    bool
}

// An edited profile may keep its ID while changing its gateway or account.
// Keep the identity local and opaque to the configuration generator.
func accessProfileKey(p store.Profile) [32]byte {
	raw, _ := json.Marshal([]string{p.ID, p.NormalizedProtocol(), p.Gateway, p.Method, p.Username, p.Domain, p.Phone})
	return sha256.Sum256(raw)
}

func (s *Service) AccessScope() AccessScope {
	s.mu.Lock()
	defer s.mu.Unlock()
	scope := AccessScope{Choices: slices.Clone(s.config.Choices)}
	for _, p := range s.config.Profiles {
		c := s.connections[p.ID]
		if c == nil || len(c.resources) == 0 {
			continue
		}
		scope.Profiles = append(scope.Profiles, AccessProfile{
			ID: p.ID, Key: accessProfileKey(p),
			Online:    !s.closed && c.status == Online && c.session != nil && !c.expiring,
			Resources: slices.Clone(c.resources), Disabled: maps.Clone(p.Disabled),
		})
	}
	return scope
}

// AccessRevision changes on a routing rebuild, but not on traffic updates.
// A Subscribe consumer can skip rescanning live connections on every dial.
func (s *Service) AccessRevision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0
	}
	return s.generation
}

// ProtectsAccess includes disabled, offline and conflicting targets. It never
// queries DNS. The bridge also retains guards from the last approved YAML.
func (s *Service) ProtectsAccess(target routing.Target) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.routes == nil {
		return false
	}
	_, err := s.routes.Select(target)
	return !errors.Is(err, routing.ErrUnmatched)
}

// AccessRoute is a read-only lookup for an already normalized TCP target.
func (s *Service) AccessRoute(target routing.Target) (AccessRoute, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accessRouteLocked(target)
}

// RequestAccessRoute also presents a real conflict to the existing gateway
// selector. Do not call it for a preview or for an unauthorized device.
func (s *Service) RequestAccessRoute(target routing.Target) (AccessRoute, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requestAccessRouteLocked(target)
}

func (s *Service) requestAccessRouteLocked(target routing.Target) (AccessRoute, error) {
	route, err := s.accessRouteLocked(target)
	var conflict *routing.Conflict
	if errors.As(err, &conflict) {
		s.conflict = &routing.Conflict{Target: target, Candidates: slices.Clone(conflict.Candidates)}
		s.conflictAnswers = nil
		s.signalLocked()
	}
	return route, err
}

func (s *Service) accessRouteLocked(target routing.Target) (AccessRoute, error) {
	if target.Network != "tcp" || target.Port == 0 || target.Host == "" {
		return AccessRoute{}, errors.New("安全接入仅支持有效的 TCP 目标")
	}
	id, _, err := s.selectRouteLocked(routeRequest{target: target})
	if err != nil {
		return AccessRoute{}, err
	}
	index, current := s.profileIndex(id), s.connections[id]
	if index < 0 || current == nil || current.status != Online || current.session == nil || current.expiring {
		return AccessRoute{}, routing.ErrOffline
	}
	p := s.config.Profiles[index]
	// The ordinary selectors also include synthetic SSH jump routes. Only
	// real gateway resources can be shared, in the VPN's own matching order.
	for _, r := range current.resources {
		if !p.Disabled[r.AppID] && r.Matches(target) {
			return AccessRoute{
				ProfileID: id, Key: accessProfileKey(p), Resource: r,
				Chosen: s.choiceLocked(target) == id,
			}, nil
		}
	}
	return AccessRoute{}, routing.ErrUnmatched
}

// DialAccess opens exactly the reviewed application. Pin the session under
// the same lock as selection, then verify it again after the blocking dial.
// The regular SOCKS and HTTP paths may perform an additional DNS lookup or
// use a configured SSH jump. Neither is appropriate for this entry point.
func (s *Service) DialAccess(ctx context.Context, target routing.Target, approved AccessRoute) (net.Conn, error) {
	normalized, err := routing.ParseTarget(target.Network, target.Address())
	if err != nil || normalized != target {
		return nil, errors.New("安全接入目标无效")
	}

	s.mu.Lock()
	route, err := s.requestAccessRouteLocked(target)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if route != approved {
		s.mu.Unlock()
		return nil, errRouteChanged
	}
	current := s.connections[route.ProfileID]
	session := current.session
	disabled := maps.Clone(s.config.Profiles[s.profileIndex(route.ProfileID)].Disabled)
	s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := session.DialContext(vpn.WithDisabledApps(ctx, disabled), target.Network, target.Address())
	if err != nil {
		if conn != nil {
			_ = conn.Close()
		}
		if errors.Is(err, vpn.ErrSessionExpired) {
			s.handleSessionExpired(route.ProfileID, current)
		}
		return nil, err
	}
	if conn == nil {
		return nil, net.ErrClosed
	}

	s.mu.Lock()
	next, err := s.accessRouteLocked(target)
	if err == nil && (next != approved || s.connections[route.ProfileID] != current) {
		err = errRouteChanged
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		s.mu.Unlock()
		_ = conn.Close()
		return nil, err
	}
	tracked := &flow{
		Conn: conn, service: s, request: routeRequest{target: target},
		actual: target, profileID: route.ProfileID,
	}
	s.flows[tracked] = struct{}{}
	s.activeFlows.Store(int64(len(s.flows)))
	s.totalConns.Add(1)
	s.signalLocked()
	s.mu.Unlock()
	return tracked, nil
}
