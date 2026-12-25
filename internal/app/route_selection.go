package app

import (
	"errors"
	"net"
	"net/netip"
	"slices"

	"nelan/internal/network/routing"
	"nelan/internal/store"
)

// A DNS result is evidence only for the profile that supplied it. Keep the
// original name for conflict choices, including split DNS where two gateways
// give different answers for the same name. Dedicated ports ignore choices.
type routeRequest struct {
	target    routing.Target
	dedicated string
	resolved  []resolvedProfile
	owner     string // a saved domain choice scoped this lookup to one profile
}

type routeMatch struct {
	target   routing.Target
	resource routing.Resource
	disabled bool
}

func (s *Service) choiceLocked(target routing.Target) string {
	for _, choice := range s.config.Choices {
		if choice.Target == target {
			return choice.ProfileID
		}
	}
	return ""
}

// matchLocked returns the first usable address for this profile, retaining a
// disabled match for diagnostics when none are enabled. A pinned IP must not
// silently switch to a different profile after name resolution.
func (s *Service) matchLocked(request routeRequest, profile store.Profile) (routeMatch, error) {
	current := s.connections[profile.ID]
	if current == nil {
		return routeMatch{}, routing.ErrUnmatched
	}
	resources := profileResourcesWithSSH(profile, current.resources)
	match := func(target routing.Target) (routeMatch, bool) {
		r, disabled, found := findMatchingResource(resources, profile.Disabled, target)
		return routeMatch{target: target, resource: r, disabled: disabled}, found
	}
	if request.resolved == nil {
		if matched, ok := match(request.target); ok {
			return matched, nil
		}
		return routeMatch{}, routing.ErrUnmatched
	}
	if !current.scope.allows(request.target.Host, routing.InternalZone(request.target.Host)) {
		return routeMatch{}, routing.ErrUnmatched
	}
	var disabled routeMatch
	var blocked bool
	for _, answer := range request.resolved {
		if answer.profileID != profile.ID {
			continue
		}
		for _, ip := range answer.addresses {
			literal := request.target
			literal.Host = ip.String()
			if request.dedicated == "" {
				if pinned := s.choiceLocked(literal); pinned != "" && pinned != profile.ID {
					blocked = true
					continue
				}
			}
			matched, ok := match(literal)
			if !ok {
				continue
			}
			if !matched.disabled {
				return matched, nil
			}
			if !disabled.disabled {
				disabled = matched
			}
		}
	}
	if disabled.disabled {
		return disabled, nil
	}
	if blocked {
		return routeMatch{}, routing.ErrOffline
	}
	return routeMatch{}, routing.ErrUnmatched
}

func (s *Service) selectRouteLocked(request routeRequest) (string, routing.Target, error) {
	target := request.target
	if s.closed {
		return "", target, net.ErrClosed
	}
	if request.dedicated != "" {
		index := s.profileIndex(request.dedicated)
		if index < 0 || !s.config.Profiles[index].SOCKSEnabled {
			return "", target, net.ErrClosed
		}
	}
	if request.dedicated == "" && request.resolved == nil {
		if s.routes == nil {
			return "", target, routing.ErrUnmatched
		}
		id, err := s.routes.Select(target)
		return id, target, err
	}

	only := request.dedicated
	if only == "" {
		only = s.choiceLocked(target)
		if request.owner != "" && request.owner != only {
			return "", target, errRouteChanged
		}
	}
	var online []string
	var disabled, offline bool
	actual := target
	for _, profile := range s.config.Profiles {
		if only != "" && only != profile.ID {
			continue
		}
		matched, err := s.matchLocked(request, profile)
		if err != nil {
			offline = offline || errors.Is(err, routing.ErrOffline)
			continue
		}
		current := s.connections[profile.ID]
		switch {
		case matched.disabled:
			disabled = true
		case current.status != Online || current.session == nil:
			offline = true
		default:
			online = append(online, profile.ID)
			actual = matched.target
		}
	}
	switch len(online) {
	case 0:
		switch {
		case offline:
			return "", target, routing.ErrOffline
		case disabled:
			return "", target, routing.ErrDisabled
		case only != "" && request.dedicated == "":
			return "", target, routing.ErrOffline
		default:
			return "", target, routing.ErrUnmatched
		}
	case 1:
		return online[0], actual, nil
	default:
		return "", target, &routing.Conflict{Target: target, Candidates: online}
	}
}

// Only a routing miss can trigger DNS. A previously pinned DNS name is
// reported as offline by the literal snapshot until we verify its IP rule.
// Never use that exception to bypass an offline or disabled domain rule.
func (s *Service) lookupKeyLocked(request routeRequest, err error) (lookupKey, bool) {
	key := lookupKey{host: request.target.Host, profileID: request.dedicated}
	if err == nil || request.resolved != nil || request.target.Network != "tcp" {
		return key, false
	}
	if errors.Is(err, routing.ErrOffline) && request.dedicated == "" {
		key.profileID = s.choiceLocked(request.target)
		if key.profileID == "" {
			return key, false
		}
		for _, profile := range s.config.Profiles {
			if _, err := s.matchLocked(request, profile); err == nil {
				return key, false
			}
		}
	} else if !errors.Is(err, routing.ErrUnmatched) {
		return key, false
	}
	candidates, offline := s.candidatesLocked(key)
	return key, len(candidates) > 0 || offline
}

func (request routeRequest) addresses() []netip.Addr {
	var addresses []netip.Addr
	for _, answer := range request.resolved {
		for _, ip := range answer.addresses {
			if !slices.Contains(addresses, ip) {
				addresses = append(addresses, ip)
			}
		}
	}
	return addresses
}
