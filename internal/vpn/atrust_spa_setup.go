package vpn

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mythologyli/zju-connect/client/atrust"
	"github.com/mythologyli/zju-connect/client/atrust/auth"
)

func (s *atrustPwdSession) spaManifest(ctx context.Context) (json.RawMessage, error) {
	manifest, err := s.fetchSPAManifest(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		err = validateSPAManifest(manifest)
	}
	if err == nil {
		return manifest, nil
	}
	// Match SetupContext's fallback when the controller is temporarily down.
	if validateSPAManifest(s.serverVersionInfo) == nil {
		return s.serverVersionInfo, nil
	}
	return nil, fmt.Errorf("获取 aTrust 网关信息失败：%w", err)
}

func validateSPAManifest(data []byte) error {
	// Unmarshalling JSON null into the upstream struct otherwise succeeds.
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return errors.New("网关信息格式无效")
	}
	_, err := auth.ParseServerVersionInfo(data)
	return err
}

// Use the login transport for SPA, but keep this public request separate from
// the authenticated cookie jar. A manifest response must not replace the SID.
func (s *atrustPwdSession) fetchSPAManifest(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/public/manifest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", auth.UserAgent)
	public := &http.Client{
		Transport: s.httpClient.Transport, Timeout: s.httpClient.Timeout,
		CheckRedirect: sameGatewayRedirect,
	}
	resp, err := public.Do(req)
	if err != nil {
		return nil, err
	}
	return s.readBody(resp, "aTrust server manifest")
}

// zju-connect wraps the raw dialer in crypto/tls for both node probes and the
// VIP request. Use the same SPA handshake as login and application TCP dials.
func (s *Session) setupSPATunnel(ctx context.Context, host string, raw []byte) error {
	var resources atrust.ClientResource
	if err := json.Unmarshal(raw, &resources); err != nil {
		return err
	}
	c := s.client
	c.ConnectionID = fmt.Sprintf("%X-%d", md5.Sum([]byte(c.DeviceID)), time.Now().UnixMicro())
	if c.SignKey == "" {
		key, err := atrustNonce()
		if err != nil {
			return err
		}
		c.SignKey = key
	}
	conf := resources.Data.AppList.Data.Config.NodeGroupConf
	c.MajorNodeGroup = conf.MajorNodeGroup.ID
	c.BestNodes = make(map[string]string)
	var vipNode string
	for _, group := range conf.NodeGroupList {
		var nodes atrust.NodeGroup
		for _, info := range group.AddressInfo {
			addr := spaNodeAddress(info.Address, host)
			if addr == "" {
				continue
			}
			switch strings.ToLower(info.Type) {
			case "wan":
				nodes.WAN = append(nodes.WAN, addr)
			case "lan":
				nodes.LAN = append(nodes.LAN, addr)
			}
		}
		node := s.probeSPANodes(ctx, nodes.WAN)
		if node == "" {
			node = s.probeSPANodes(ctx, nodes.LAN)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if node != "" {
			c.BestNodes[group.ID] = node
			if vipNode == "" || group.ID == c.MajorNodeGroup {
				vipNode = node
			}
		}
	}
	if vipNode == "" {
		return errors.New("没有可用的 aTrust 隧道节点")
	}
	ip, err := s.requestSPAVIP(ctx, vipNode)
	if err != nil {
		return err
	}
	s.underlay.ExcludeIP(ip)
	s.loadSPAResources(&resources)
	return ctx.Err()
}

func spaNodeAddress(address, controller string) string {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, ":") {
		address = net.JoinHostPort(address, "441")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return ""
	}
	if host == "{{sdpcHost}}" {
		host = controller
	}
	if p, err := strconv.ParseUint(port, 10, 16); err != nil || p == 0 {
		return ""
	}
	return net.JoinHostPort(host, port)
}

// A successful local handshake can finish in the same clock tick. Duration
// alone cannot distinguish that case from an unreachable node.
type spaProbeResult struct {
	score     time.Duration
	reachable bool
}

func (p spaProbeResult) betterThan(other spaProbeResult) bool {
	return p.reachable && (!other.reachable || p.score < other.score)
}

// Keep the upstream preference for low latency and penalize missed probes.
// Limit concurrent handshakes without letting one batch exhaust the next.
func (s *Session) probeSPANodes(ctx context.Context, nodes []string) string {
	var best string
	var bestScore spaProbeResult
	for batch := range slices.Chunk(nodes, 8) {
		var probes sync.WaitGroup
		scores := make([]spaProbeResult, len(batch))
		for i, node := range batch {
			probes.Go(func() {
				scores[i] = s.spaNodeScore(ctx, node, len(nodes) == 1)
			})
		}
		probes.Wait()
		if ctx.Err() != nil {
			return ""
		}
		for i, score := range scores {
			if score.betterThan(bestScore) {
				best, bestScore = batch[i], score
			}
		}
	}
	return best
}

func (s *Session) spaNodeScore(ctx context.Context, node string, onlyNode bool) spaProbeResult {
	const attempts = 3
	const timeout = time.Second
	var total time.Duration
	var successes int
	for attempt := range attempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return spaProbeResult{}
			case <-time.After(500 * time.Millisecond):
			}
		}
		probe, cancel := context.WithTimeout(ctx, timeout)
		start := time.Now()
		conn, err := dialATrustTLS(probe, s.dialUnderlay, "tcp", node)
		elapsed := time.Since(start)
		cancel()
		if err != nil {
			continue
		}
		_ = conn.Close()
		if onlyNode {
			return spaProbeResult{score: elapsed, reachable: true}
		}
		total += elapsed
		successes++
	}
	if successes == 0 {
		return spaProbeResult{}
	}
	score := total/time.Duration(successes) + time.Duration(attempts-successes)*timeout
	return spaProbeResult{score: score, reachable: true}
}

func (s *Session) requestSPAVIP(ctx context.Context, node string) (net.IP, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := dialATrustTLS(ctx, s.dialUnderlay, "tcp", node)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	body, err := json.Marshal(struct {
		SID string `json:"sid"`
	}{s.client.SID})
	if err != nil || len(body) > 0xffff {
		return nil, errors.New("aTrust 会话信息无效")
	}
	request := binary.BigEndian.AppendUint16([]byte{0x05, 0x01, 0xd0, 0x53, 0x00}, uint16(len(body)))
	request = append(request, body...)
	request = append(request, 0x05, 0x04, 0x00, 0x01, 0, 0, 0, 0, 0, 0)
	if err := writeAll(conn, request); err != nil {
		return nil, err
	}
	if err := readATrustTunnelAuthReply(conn, 0xd0); err != nil {
		return nil, err
	}
	var reply [10]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return nil, err
	}
	if reply[0] != 0x05 || reply[1] != 0 || reply[3] != 0x01 {
		return nil, errors.New("aTrust 节点未返回有效的虚拟 IPv4 地址")
	}
	return net.IPv4(reply[4], reply[5], reply[6], reply[7]), nil
}
