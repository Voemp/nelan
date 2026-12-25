package app

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/crypto/ssh"

	"nelan/internal/network/routing"
	"nelan/internal/store"
	"nelan/internal/vpn"
)

const (
	sshJumpAppID     = "__nelan_ssh_jump__"
	sshJumpAppName   = "SSH 跳板"
	sshJumpKeySuffix = ".ssh"
)

// normalizeSSHJump validates and canonicalizes a stored profile SSH jump
// configuration. Target entries are normalized to CIDR, host, or host:port
// strings and deduplicated in input order.
func normalizeSSHJump(raw store.SSHJump) (store.SSHJump, error) {
	j := raw
	j.Host = strings.TrimSpace(j.Host)
	j.Username = strings.TrimSpace(j.Username)
	j.KeyPath = strings.TrimSpace(j.KeyPath)
	j.HostKey = strings.TrimSpace(j.HostKey)
	if j.Port == 0 {
		j.Port = 22
	}
	if j.Port < 1 || j.Port > 65535 {
		return store.SSHJump{}, errors.New("SSH 跳板端口必须在 1 到 65535 之间")
	}
	if j.Host != "" {
		if err := validateSSHHost(j.Host); err != nil {
			return store.SSHJump{}, err
		}
		if ip, err := netip.ParseAddr(strings.Trim(j.Host, "[]")); err == nil {
			j.Host = ip.Unmap().String()
		} else {
			j.Host = strings.TrimSuffix(strings.ToLower(j.Host), ".")
		}
	}
	if j.HostKey != "" {
		if len(j.HostKey) > len("SHA256:") && strings.EqualFold(j.HostKey[:len("SHA256:")], "SHA256:") {
			j.HostKey = "SHA256:" + j.HostKey[len("SHA256:"):]
		} else {
			return store.SSHJump{}, errors.New("SSH 跳板主机指纹格式应为 SHA256:<指纹>")
		}
	}
	var targets []string
	seen := make(map[string]bool)
	for _, rawTarget := range j.Targets {
		for _, part := range splitSSHTargets(rawTarget) {
			if _, canonical, err := parseSSHJumpTarget(part); err != nil {
				return store.SSHJump{}, err
			} else if !seen[canonical] {
				seen[canonical] = true
				targets = append(targets, canonical)
			}
		}
	}
	j.Targets = targets
	if j.Enabled {
		if j.Host == "" {
			return store.SSHJump{}, errors.New("请填写 SSH 跳板主机")
		}
		if j.Username == "" {
			return store.SSHJump{}, errors.New("请填写 SSH 跳板用户名")
		}
		if len(j.Targets) == 0 {
			return store.SSHJump{}, errors.New("请填写通过 SSH 跳板访问的目标（如 192.168.1.123:6379）")
		}
	}
	return j, nil
}

func splitSSHTargets(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case ',', '，', ';', '；', '\n', '\r', '\t':
			return true
		default:
			return false
		}
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if field = strings.TrimSpace(field); field != "" {
			out = append(out, field)
		}
	}
	return out
}

func validateSSHHost(host string) error {
	if host == "" {
		return errors.New("SSH 跳板主机不能为空")
	}
	if strings.ContainsAny(host, "/\\?#@ \t\r\n\x00") || strings.Contains(host, "://") {
		return errors.New("SSH 跳板主机只填写主机名或 IP，端口请单独填写")
	}
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if ip.Zone() != "" {
			return errors.New("SSH 跳板主机地址无效")
		}
		return nil
	}
	if strings.Contains(host, ":") {
		return errors.New("SSH 跳板主机只填写主机名或 IP，端口请单独填写")
	}
	normalized := strings.TrimSuffix(strings.ToLower(host), ".")
	if normalized == "" || len(normalized) > 253 {
		return errors.New("SSH 跳板主机名无效")
	}
	labels := strings.Split(normalized, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("SSH 跳板主机名无效")
		}
		for i := range len(label) {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return errors.New("SSH 跳板主机名无效")
			}
		}
	}
	return nil
}

func parseSSHPortRange(raw string) (uint16, uint16, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 1, 65535, nil
	}
	parse := func(value string) (uint16, error) {
		n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 16)
		if err != nil || n == 0 {
			return 0, errors.New("端口必须在 1 到 65535 之间")
		}
		return uint16(n), nil
	}
	if first, last, ok := strings.Cut(raw, "-"); ok {
		a, err := parse(first)
		if err != nil {
			return 0, 0, errors.New("SSH 跳板目标端口范围无效")
		}
		b, err := parse(last)
		if err != nil || a > b {
			return 0, 0, errors.New("SSH 跳板目标端口范围无效")
		}
		return a, b, nil
	}
	port, err := parse(raw)
	if err != nil {
		return 0, 0, errors.New("SSH 跳板目标端口必须在 1 到 65535 之间")
	}
	return port, port, nil
}

func prefixLastAddr(prefix netip.Prefix) netip.Addr {
	prefix = prefix.Masked()
	addr := prefix.Addr()
	bits := prefix.Bits()
	if addr.Is4() {
		raw := addr.As4()
		for bit := bits; bit < 32; bit++ {
			raw[bit/8] |= 1 << (7 - uint(bit%8))
		}
		return netip.AddrFrom4(raw)
	}
	raw := addr.As16()
	for bit := bits; bit < 128; bit++ {
		raw[bit/8] |= 1 << (7 - uint(bit%8))
	}
	return netip.AddrFrom16(raw)
}

// parseSSHJumpTarget converts one user target into a TCP routing resource and
// its canonical text form. Supported forms are CIDR, IP, hostname, or
// host[:port[-port]]. CIDR targets always cover every port.
func parseSSHJumpTarget(raw string) (routing.Resource, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return routing.Resource{}, "", errors.New("SSH 跳板目标不能为空")
	}
	if strings.Contains(raw, "://") || strings.ContainsAny(raw, " \t\r\n\x00") {
		return routing.Resource{}, "", fmt.Errorf("SSH 跳板目标格式无效：%s", raw)
	}
	if strings.Contains(raw, "/") {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Addr().Zone() != "" {
			return routing.Resource{}, "", fmt.Errorf("SSH 跳板 CIDR 目标无效：%s", raw)
		}
		prefix = prefix.Masked()
		first := prefix.Addr().Unmap()
		if first.Is4() && prefix.Addr().Is4() {
			prefix = netip.PrefixFrom(first, prefix.Bits())
		}
		last := prefixLastAddr(prefix)
		return routing.Resource{
			AppID:     sshJumpAppID,
			AppName:   sshJumpAppName,
			First:     first,
			Last:      last,
			FirstPort: 1,
			LastPort:  65535,
			Protocol:  "tcp",
		}, prefix.String(), nil
	}

	host := raw
	portText := ""
	if strings.HasPrefix(raw, "[") {
		if parsedHost, parsedPort, err := net.SplitHostPort(raw); err == nil {
			host, portText = parsedHost, parsedPort
		} else if strings.HasSuffix(raw, "]") {
			host = strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]")
		} else {
			return routing.Resource{}, "", fmt.Errorf("SSH 跳板目标地址无效：%s", raw)
		}
	} else if strings.Count(raw, ":") == 1 {
		parsedHost, parsedPort, err := net.SplitHostPort(raw)
		if err != nil {
			return routing.Resource{}, "", fmt.Errorf("SSH 跳板目标地址无效：%s", raw)
		}
		host, portText = parsedHost, parsedPort
	}
	firstPort, lastPort, err := parseSSHPortRange(portText)
	if err != nil {
		return routing.Resource{}, "", fmt.Errorf("%s：%s", err.Error(), raw)
	}

	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && ip.Zone() == "" {
		ip = ip.Unmap()
		canonicalHost := ip.String()
		canonical := canonicalHost
		if firstPort != 1 || lastPort != 65535 {
			portLabel := strconv.Itoa(int(firstPort))
			if firstPort != lastPort {
				portLabel += "-" + strconv.Itoa(int(lastPort))
			}
			canonical = net.JoinHostPort(canonicalHost, portLabel)
		}
		return routing.Resource{
			AppID:     sshJumpAppID,
			AppName:   sshJumpAppName,
			First:     ip,
			Last:      ip,
			FirstPort: firstPort,
			LastPort:  lastPort,
			Protocol:  "tcp",
		}, canonical, nil
	}

	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if err := validateSSHHost(host); err != nil {
		return routing.Resource{}, "", fmt.Errorf("SSH 跳板目标主机无效：%s", raw)
	}
	canonical := host
	if firstPort != 1 || lastPort != 65535 {
		portLabel := strconv.Itoa(int(firstPort))
		if firstPort != lastPort {
			portLabel += "-" + strconv.Itoa(int(lastPort))
		}
		canonical = net.JoinHostPort(host, portLabel)
	}
	return routing.Resource{
		AppID:     sshJumpAppID,
		AppName:   sshJumpAppName,
		Domain:    host,
		FirstPort: firstPort,
		LastPort:  lastPort,
		Protocol:  "tcp",
	}, canonical, nil
}

func sshJumpResources(profile store.Profile) []routing.Resource {
	j := profile.SSHJump
	if !j.Enabled {
		return nil
	}
	out := make([]routing.Resource, 0, len(j.Targets))
	for _, raw := range j.Targets {
		resource, _, err := parseSSHJumpTarget(raw)
		if err == nil {
			out = append(out, resource)
		}
	}
	return out
}

func sshJumpResource(profile store.Profile, target routing.Target) (routing.Resource, bool) {
	for _, resource := range sshJumpResources(profile) {
		if resource.Matches(target) {
			return resource, true
		}
	}
	return routing.Resource{}, false
}

func isSSHJumpResource(resource routing.Resource) bool {
	return resource.AppID == sshJumpAppID
}

// profileResourcesWithSSH places SSH jump rules ahead of gateway resources so
// an explicitly configured jump target takes precedence over a matching
// gateway rule on the same profile.
func profileResourcesWithSSH(profile store.Profile, resources []routing.Resource) []routing.Resource {
	jump := sshJumpResources(profile)
	if len(jump) == 0 {
		return resources
	}
	out := make([]routing.Resource, 0, len(jump)+len(resources))
	out = append(out, jump...)
	out = append(out, resources...)
	return out
}

type sshJumpClient struct {
	session Session
	key     string
	client  *ssh.Client
}

type sshJumpPool struct {
	mu      sync.Mutex
	clients map[string]*sshJumpClient
	closed  bool
}

func newSSHJumpPool() *sshJumpPool {
	return &sshJumpPool{clients: make(map[string]*sshJumpClient)}
}

func (p *sshJumpPool) get(profileID, key string, session Session) *sshJumpClient {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if p.clients == nil {
		p.clients = make(map[string]*sshJumpClient)
	}
	entry := p.clients[profileID]
	if entry == nil {
		return nil
	}
	if entry.key != key || entry.session != session {
		delete(p.clients, profileID)
		_ = entry.client.Close()
		return nil
	}
	return entry
}

func (p *sshJumpPool) put(profileID string, entry *sshJumpClient) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = entry.client.Close()
		return
	}
	if p.clients == nil {
		p.clients = make(map[string]*sshJumpClient)
	}
	old := p.clients[profileID]
	p.clients[profileID] = entry
	p.mu.Unlock()
	if old != nil && old != entry {
		_ = old.client.Close()
	}
}

func (p *sshJumpPool) evict(profileID string, entry *sshJumpClient) {
	p.mu.Lock()
	if p.clients[profileID] == entry {
		delete(p.clients, profileID)
	}
	p.mu.Unlock()
	_ = entry.client.Close()
}

func (p *sshJumpPool) closeProfile(profileID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	entry := p.clients[profileID]
	delete(p.clients, profileID)
	p.mu.Unlock()
	if entry != nil && entry.client != nil {
		_ = entry.client.Close()
	}
}

func (p *sshJumpPool) closeAll() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	entries := p.clients
	p.clients = make(map[string]*sshJumpClient)
	p.mu.Unlock()
	for _, entry := range entries {
		if entry != nil && entry.client != nil {
			_ = entry.client.Close()
		}
	}
}

func (s *Service) sshJumpPassword(profileID string) (string, error) {
	if s.secrets == nil {
		return "", nil
	}
	value, err := s.secrets.Get(profileID + sshJumpKeySuffix)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("无法读取已保存的 SSH 跳板密码，请解锁系统凭据库并允许 nelan 访问后重试")
	}
	return string(value), nil
}

func expandSSHKeyPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, path[2:])
		}
	}
	return path, nil
}

func sshJumpAuthMethods(j store.SSHJump, password string) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	if j.KeyPath != "" {
		keyPath, err := expandSSHKeyPath(j.KeyPath)
		if err != nil {
			return nil, errors.New("无法读取 SSH 跳板私钥文件")
		}
		data, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("无法读取 SSH 跳板私钥文件：%v", err)
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil && password != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(password))
		}
		if err != nil {
			return nil, errors.New("SSH 跳板私钥无法解析，请检查格式或口令")
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if password != "" {
		methods = append(methods, ssh.Password(password), ssh.KeyboardInteractive(func(_ string, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = password
			}
			return answers, nil
		}))
	}
	if len(methods) == 0 {
		return nil, errors.New("未配置 SSH 跳板密码或私钥文件")
	}
	return methods, nil
}

func newSSHKeyCallback(j store.SSHJump) ssh.HostKeyCallback {
	want := strings.TrimSpace(j.HostKey)
	if want == "" {
		return ssh.InsecureIgnoreHostKey()
	}
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		got := ssh.FingerprintSHA256(key)
		if got != want {
			if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
				return fmt.Errorf("SSH 跳板主机指纹不匹配：收到 %s", got)
			}
		}
		return nil
	}
}

func newSSHJumpClient(ctx context.Context, raw net.Conn, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
	if deadline, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() {
		_ = raw.Close()
	})
	conn, chans, reqs, err := ssh.NewClientConn(raw, addr, config)
	if !stop() && err == nil {
		_ = conn.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		_ = raw.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	return ssh.NewClient(conn, chans, reqs), nil
}

func sshJumpConfigKey(j store.SSHJump, password string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%t\x00%s\x00%d\x00%s\x00%s\x00%s\x00", j.Enabled, j.Host, j.Port, j.Username, j.KeyPath, j.HostKey)
	for _, target := range j.Targets {
		fmt.Fprintf(h, "%s\x00", target)
	}
	sum := sha256.Sum256([]byte(password))
	h.Write(sum[:])
	return hex.EncodeToString(h.Sum(nil))
}

// dialSSHJump connects to the configured jump host through the profile's VPN
// session, then opens a direct-tcpip channel to target. The jump host itself
// must be covered by an enabled gateway resource of the same profile.
func (s *Service) dialSSHJump(ctx context.Context, profile store.Profile, current *connection, target routing.Target) (net.Conn, error) {
	j := profile.SSHJump
	if !j.Enabled {
		return nil, errors.New("SSH 跳板未启用")
	}
	if current == nil || current.session == nil {
		return nil, errors.New("SSH 跳板所属接入点未连接")
	}
	if s.sshPool == nil {
		s.sshPool = newSSHJumpPool()
	}
	password, err := s.sshJumpPassword(profile.ID)
	if err != nil {
		return nil, err
	}
	key := sshJumpConfigKey(j, password)
	if entry := s.sshPool.get(profile.ID, key, current.session); entry != nil {
		conn, err := entry.client.DialContext(ctx, "tcp", target.Address())
		if err == nil {
			return conn, nil
		}
		s.sshPool.evict(profile.ID, entry)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}

	authMethods, err := sshJumpAuthMethods(j, password)
	if err != nil {
		return nil, err
	}
	jumpAddr := net.JoinHostPort(strings.Trim(j.Host, "[]"), strconv.Itoa(j.Port))
	jumpTarget, err := routing.ParseTarget("tcp", jumpAddr)
	if err != nil {
		return nil, fmt.Errorf("SSH 跳板主机地址无效：%s", jumpAddr)
	}
	if _, disabled, found := findMatchingResource(current.resources, profile.Disabled, jumpTarget); !found {
		return nil, fmt.Errorf("SSH 跳板主机 %s 不在接入点「%s」的资源范围内", jumpAddr, profileDisplayName(profile))
	} else if disabled {
		return nil, fmt.Errorf("SSH 跳板主机 %s 所属应用已停用", jumpAddr)
	}
	raw, err := current.session.DialContext(vpn.WithDisabledApps(ctx, profile.Disabled), "tcp", jumpTarget.Address())
	if err != nil {
		return nil, fmt.Errorf("连接 SSH 跳板主机 %s 失败：%w", jumpAddr, err)
	}

	config := &ssh.ClientConfig{
		User:            j.Username,
		Auth:            authMethods,
		HostKeyCallback: newSSHKeyCallback(j),
	}
	if j.HostKey == "" {
		config.HostKeyCallback = func(_ string, _ net.Addr, key ssh.PublicKey) error {
			s.logs.Addf(LogInfo, "SSH 跳板「%s」主机指纹：%s", profileDisplayName(profile), ssh.FingerprintSHA256(key))
			return nil
		}
	}
	client, err := newSSHJumpClient(ctx, raw, jumpAddr, config)
	if err != nil {
		if errors.Is(err, vpn.ErrSessionExpired) {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("SSH 跳板握手失败（%s）：%v", profileDisplayName(profile), err)
	}
	entry := &sshJumpClient{session: current.session, key: key, client: client}
	s.sshPool.put(profile.ID, entry)

	conn, err := client.DialContext(ctx, "tcp", target.Address())
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("SSH 跳板无法连接目标 %s：%v", target.Address(), err)
	}
	return conn, nil
}
