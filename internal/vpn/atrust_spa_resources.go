package vpn

import (
	"encoding/binary"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/client/atrust"

	"nelan/internal/network/routing"
)

// The upstream resource parser is private to SetupContext. Use its public
// wire types and keep the same IP-before-domain ordering as readResources.
func (s *Session) loadSPAResources(payload *atrust.ClientResource) {
	s.hosts = make(map[string][]net.IP)
	var ips, domains []resource
	for _, info := range payload.Data.AppList.Data.AppInfo {
		for _, app := range info.Apps {
			if app.AccessModel != "L3VPN" {
				continue
			}
			pretend, specified := app.AddrPretend.(bool)
			for _, addr := range app.AddressList {
				rule, ok := spaRoutingRule(app.ID, addr.Protocol, addr.Port, addr.Host)
				if !ok {
					continue
				}
				r := resource{
					Resource: rule,
					selector: client.DomainResource{
						AppID: app.ID, NodeGroupID: app.NodeGroupID, EnableTCPPrefL3: app.EnableTCPPrefL3,
					},
				}
				if rule.Domain == "" {
					ips = append(ips, r)
					continue
				}
				for _, text := range addr.IP {
					ip, err := netip.ParseAddr(text)
					if err != nil || !ip.Unmap().Is4() {
						continue
					}
					ipRule := r
					ipRule.Domain = ""
					ipRule.First, ipRule.Last = ip.Unmap(), ip.Unmap()
					s.hosts[rule.Domain] = append(s.hosts[rule.Domain], ipRule.First.AsSlice())
					ips = append(ips, ipRule)
				}
				r.selector.AddrPretend = !specified || pretend
				r.selector.Protocol = rule.Protocol
				r.selector.PortMin, r.selector.PortMax = int(rule.FirstPort), int(rule.LastPort)
				domains = append(domains, r)
			}
		}
	}
	s.resources = append(ips, domains...)
	options := payload.Data.SDPPolicy.Data.ClientOption
	dns := options.DNSOption
	if dns.FirstDNS == "" {
		dns = options.DNSOptionV2
	}
	s.resolver = s.dnsResolver([]string{dns.FirstDNS, dns.SecondDNS})
}

func spaRoutingRule(appID, protocol, port, host string) (routing.Resource, bool) {
	r := routing.Resource{AppID: appID, Protocol: protocol}
	if protocol != "tcp" && protocol != "udp" && protocol != "all" {
		return r, false
	}
	first, last, span := strings.Cut(port, "-")
	if !span {
		last = first
	}
	lo, errLo := strconv.Atoi(first)
	hi, errHi := strconv.Atoi(last)
	if errLo != nil || errHi != nil || !validRule(appID, lo, hi) {
		return r, false
	}
	r.FirstPort, r.LastPort = uint16(lo), uint16(hi)
	host = strings.TrimSpace(host)
	if strings.Contains(host, "/") {
		prefix, err := netip.ParsePrefix(host)
		if err != nil || !prefix.Addr().Is4() {
			return r, false
		}
		r.First = prefix.Masked().Addr()
		end := r.First.As4()
		binary.BigEndian.PutUint32(end[:], binary.BigEndian.Uint32(end[:])|(^uint32(0)>>prefix.Bits()))
		r.Last = netip.AddrFrom4(end)
		return r, true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		r.First, r.Last = ip.Unmap(), ip.Unmap()
		return r, r.First.Is4()
	}
	if left, right, found := strings.Cut(host, "-"); found {
		start, startErr := netip.ParseAddr(left)
		end, endErr := netip.ParseAddr(right)
		if startErr == nil && endErr == nil {
			r.First, r.Last = start.Unmap(), end.Unmap()
			return r, r.First.Is4() && r.Last.Is4() && r.First.Compare(r.Last) <= 0
		}
	}
	r.Domain = strings.ToLower(strings.TrimSuffix(host, "."))
	name := strings.TrimPrefix(r.Domain, "*.")
	return r, name != "" && !strings.ContainsAny(name, ":*")
}
