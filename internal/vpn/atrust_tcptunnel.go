package vpn

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/resolve"
)

const tcpTunnelHandshakeTimeout = 18 * time.Second

var errTunnelIdentity = errors.New("aTrust 隧道签名或设备 ID 校验失败（错误码 10000030）")

type tcpTunnelConn struct {
	tlsConn net.Conn
	reader  *bufio.Reader
	readMu  sync.Mutex
	writeMu sync.Mutex
	readBuf []byte
	reuse   bool
	raw     bool

	closeWriteOnce sync.Once
	closeWriteErr  error
}

type tcpTunnelAuthResponse struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

type tcpTunnelProcess struct {
	Name             string `json:"name"`
	DigitalSignature string `json:"digital_signature"`
	Platform         string `json:"platform"`
	Fingerprint      string `json:"fingerprint"`
	Description      string `json:"description"`
	Path             string `json:"path"`
	Version          string `json:"version"`
	SecurityEnv      string `json:"security_env"`
}

type tcpTunnelAuthRequest struct {
	SID           string `json:"sid"`
	AppID         string `json:"appId"`
	URL           string `json:"url"`
	DeviceID      string `json:"deviceId"`
	ConnectionID  string `json:"connectionId"`
	ProcHash      string `json:"procHash"`
	UserName      string `json:"userName"`
	RCAppliedInfo int    `json:"rcAppliedInfo"`
	Lang          string `json:"lang"`
	DestAddr      string `json:"destAddr"`
	DestIP        string `json:"destIP,omitempty"`
	Env           struct {
		Application struct {
			Runtime struct {
				Process        tcpTunnelProcess `json:"process"`
				ProcessTrusted string           `json:"process_trusted"`
			} `json:"runtime"`
		} `json:"application"`
	} `json:"env"`
	XRequestSig string `json:"xRequestSig"`
}

func (s *Session) currentSID() string {
	if sid := s.health.currentSID(); sid != "" {
		return sid
	}
	if s.client != nil {
		return s.client.SID
	}
	return ""
}

func (s *Session) selectNodeAddr(nodeGroupID string) (string, error) {
	if s.client == nil {
		return "", errors.New("aTrust 客户端未初始化")
	}
	s.client.BestNodesRWMutex.RLock()
	nodeAddr := s.client.BestNodes[nodeGroupID]
	if nodeAddr == "" {
		nodeAddr = s.client.BestNodes[s.client.MajorNodeGroup]
	}
	s.client.BestNodesRWMutex.RUnlock()
	if nodeAddr == "" {
		return "", fmt.Errorf("no available aTrust node for group %q", nodeGroupID)
	}
	return nodeAddr, nil
}

func (s *Session) matchTCPIPResource(addr *net.TCPAddr, ignoreTCPPrefL3 bool) (client.DomainResource, bool) {
	if addr == nil || addr.IP == nil {
		return client.DomainResource{}, false
	}
	ip, ok := netip.AddrFromSlice(addr.IP)
	if !ok {
		return client.DomainResource{}, false
	}
	ip = ip.Unmap()
	port := addr.Port
	if port < 0 || port > 65535 {
		return client.DomainResource{}, false
	}
	for i := len(s.resources) - 1; i >= 0; i-- {
		r := s.resources[i]
		if r.Domain != "" || r.selector.EnableTCPPrefL3 {
			continue
		}
		if ipResourceMatches(r, ip, uint16(port)) {
			return r.selector, true
		}
	}
	if ignoreTCPPrefL3 {
		for i := len(s.resources) - 1; i >= 0; i-- {
			r := s.resources[i]
			if r.Domain != "" {
				continue
			}
			if ipResourceMatches(r, ip, uint16(port)) {
				return r.selector, true
			}
		}
	}
	return client.DomainResource{}, false
}

func ipResourceMatches(r resource, ip netip.Addr, port uint16) bool {
	if (r.Protocol != "all" && r.Protocol != "tcp") || port < r.FirstPort || port > r.LastPort {
		return false
	}
	if !r.First.IsValid() || !r.Last.IsValid() {
		return false
	}
	first, last := r.First.Unmap(), r.Last.Unmap()
	return first.BitLen() == ip.BitLen() && last.BitLen() == ip.BitLen() && first.Compare(ip) <= 0 && last.Compare(ip) >= 0
}

func (s *Session) dialTCPTunnel(ctx context.Context, selector client.DomainResource, domain string, addr *net.TCPAddr) (net.Conn, error) {
	if s.client == nil || s.dialUnderlay == nil {
		return nil, errors.New("aTrust 会话未初始化")
	}
	if addr == nil {
		return nil, errors.New("目标地址为空")
	}
	ignoreTCPPrefL3 := resolve.IgnoreTCPPrefL3(ctx)
	if selector.EnableTCPPrefL3 && !ignoreTCPPrefL3 {
		return nil, fmt.Errorf("host:%s port:%d prefers L3 tunnel: %w", addr.IP, addr.Port, client.ErrResourceNotFound)
	}
	if selector.AppID == "" {
		return nil, fmt.Errorf("host:%s port:%d is not resource: %w", addr.IP, addr.Port, client.ErrResourceNotFound)
	}
	sid := s.currentSID()
	if sid == "" {
		return nil, ErrSessionExpired
	}
	nodeAddr, err := s.selectNodeAddr(selector.NodeGroupID)
	if err != nil {
		return nil, err
	}
	conn, err := s.connectTCPTunnel(ctx, nodeAddr, sid, selector, domain, addr)
	if errors.Is(err, ErrSessionExpired) && ctx.Err() == nil {
		// A refresh can finish while the node is authenticating the old SID.
		// No user data has been sent. Retry only this handshake, at most once.
		if fresh := s.currentSID(); fresh != "" && fresh != sid {
			return s.connectTCPTunnel(ctx, nodeAddr, fresh, selector, domain, addr)
		}
	}
	return conn, err
}

func (s *Session) connectTCPTunnel(ctx context.Context, nodeAddr, sid string, selector client.DomainResource, domain string, addr *net.TCPAddr) (net.Conn, error) {
	rawConn, err := s.dialUnderlay(ctx, "tcp", nodeAddr)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to aTrust server: %w", err)
	}
	host, _, _ := net.SplitHostPort(nodeAddr)
	tlsConn, err := handshakeATrust(ctx, rawConn, host)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("failed to connect to aTrust server: %w", err)
	}
	if err := tlsConn.SetReadDeadline(tcpTunnelHandshakeDeadline(ctx, time.Now())); err != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("failed to set tcp tunnel handshake timeout: %w", err)
	}

	tunnelConn := &tcpTunnelConn{
		tlsConn: tlsConn,
		reader:  bufio.NewReader(tlsConn),
		raw:     !s.zeroRTT,
	}
	reuse, err := s.performTCPTunnelHandshake(ctx, tlsConn, tunnelConn.reader, sid, selector, domain, addr)
	clearDeadlineErr := tlsConn.SetReadDeadline(time.Time{})
	if err != nil {
		_ = tlsConn.Close()
		return nil, err
	}
	if clearDeadlineErr != nil {
		_ = tlsConn.Close()
		return nil, fmt.Errorf("failed to clear tcp tunnel handshake timeout: %w", clearDeadlineErr)
	}
	tunnelConn.reuse = s.zeroRTT && reuse
	return tunnelConn, nil
}

func (s *Session) performTCPTunnelHandshake(
	ctx context.Context,
	conn net.Conn,
	reader *bufio.Reader,
	sid string,
	selector client.DomainResource,
	domain string,
	addr *net.TCPAddr,
) (bool, error) {
	procName := "google-chrome-stable"
	procPath := "/usr/bin/google-chrome-stable"
	if addr.Port == 22 {
		procName = "ssh"
		procPath = "/usr/bin/ssh"
	}
	procHash := fmt.Sprintf("%X", sha256.Sum256([]byte(procPath)))

	realDstHost := tcpTunnelRealDstHost(addr, domain, selector.AddrPretend)
	if realDstHost == "" {
		return false, errors.New("目标地址无效")
	}
	destAddr, destIP := tcpTunnelAuthDestinations(realDstHost, addr.Port, domain, selector.AddrPretend)

	signKeyBytes, err := hex.DecodeString(s.client.SignKey)
	if err != nil {
		return false, fmt.Errorf("invalid sign key: %w", err)
	}
	authRequest := tcpTunnelAuthRequest{
		SID:          sid,
		AppID:        selector.AppID,
		URL:          "tcp://" + destAddr,
		DeviceID:     s.client.DeviceID,
		ConnectionID: s.client.ConnectionID,
		ProcHash:     procHash,
		UserName:     s.client.Username,
		Lang:         "en-US",
		DestAddr:     destAddr,
		DestIP:       destIP,
	}
	authRequest.Env.Application.Runtime.Process = tcpTunnelProcess{
		Name:             procName,
		DigitalSignature: "TrustAppClosed",
		Platform:         "Linux",
		Fingerprint:      procHash,
		Description:      "TrustAppClosed",
		Path:             procPath,
		Version:          "TrustAppClosed",
		SecurityEnv:      "normal",
	}
	authRequest.Env.Application.Runtime.ProcessTrusted = "TRUSTED"

	msgBytes, err := marshalTCPTunnelAuthRequest(authRequest, signKeyBytes)
	if err != nil {
		return false, err
	}
	if len(msgBytes) > 0xFFFF {
		return false, fmt.Errorf("tcp tunnel auth request too large: %d bytes", len(msgBytes))
	}
	var lenBytes [2]byte
	binary.BigEndian.PutUint16(lenBytes[:], uint16(len(msgBytes)))

	initMsg := make([]byte, 0, 7+len(msgBytes))
	initMsg = append(initMsg, 0x05, 0x01, 0x81, 0x53, 0x03, lenBytes[0], lenBytes[1])
	initMsg = append(initMsg, msgBytes...)

	destMsg, err := encodeTCPTunnelDestination(realDstHost, addr.Port, s.zeroRTT)
	if err != nil {
		return false, err
	}
	message := make([]byte, 0, len(initMsg)+len(destMsg))
	message = append(message, initMsg...)
	message = append(message, destMsg...)
	if err := writeAll(conn, message); err != nil {
		return false, fmt.Errorf("failed to send tcp tunnel handshake: %w", err)
	}
	reuse, err := waitForTCPConnectReply(ctx, conn, reader)
	if errors.Is(err, errTunnelIdentity) {
		if s.negotiatedSignKey {
			return false, fmt.Errorf("%w，已使用登录协商的签名密钥", err)
		}
		return false, fmt.Errorf("%w，登录时未收到完整签名参数", err)
	}
	return reuse, err
}

func tcpTunnelHandshakeDeadline(ctx context.Context, now time.Time) time.Time {
	deadline := now.Add(tcpTunnelHandshakeTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		return ctxDeadline
	}
	return deadline
}

func tcpTunnelRealDstHost(addr *net.TCPAddr, domain string, addrPretend bool) string {
	if addrPretend && domain != "" {
		return domain
	}
	if addr.IP == nil {
		return ""
	}
	return addr.IP.String()
}

func tcpTunnelAuthDestinations(realDstHost string, port int, domain string, addrPretend bool) (destAddr, destIP string) {
	destAddr = net.JoinHostPort(realDstHost, strconv.Itoa(port))
	if !addrPretend && domain != "" {
		destAddr = net.JoinHostPort(domain, strconv.Itoa(port))
		destIP = realDstHost
	}
	return destAddr, destIP
}

func marshalTCPTunnelAuthRequest(request tcpTunnelAuthRequest, signKey []byte) ([]byte, error) {
	unsigned, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal tcp tunnel auth request: %w", err)
	}
	h := hmac.New(sha256.New, signKey)
	h.Write(unsigned)
	request.XRequestSig = strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
	signed, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal signed tcp tunnel auth request: %w", err)
	}
	return signed, nil
}

func encodeTCPTunnelDestination(host string, port int, zeroRTT bool) ([]byte, error) {
	rsv := byte(0)
	if zeroRTT {
		rsv = 1
	}
	msg := []byte{0x05, 0x01, rsv}
	if ip := net.ParseIP(host); ip != nil {
		if ipv4 := ip.To4(); ipv4 != nil {
			msg = append(msg, 0x01)
			msg = append(msg, ipv4...)
		} else {
			msg = append(msg, 0x04)
			msg = append(msg, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return nil, fmt.Errorf("target hostname too long: %d bytes", len(host))
		}
		msg = append(msg, 0x03, byte(len(host)))
		msg = append(msg, host...)
	}
	return binary.BigEndian.AppendUint16(msg, uint16(port)), nil
}

func parseTCPTunnelAuthResponse(data string) error {
	var response tcpTunnelAuthResponse
	if err := json.Unmarshal([]byte(data), &response); err != nil {
		return fmt.Errorf("failed to parse tcp tunnel auth response: %w", err)
	}
	if response.Code != 0 {
		if response.Code == 10000030 {
			// Don't echo identifiers or signature material from the node.
			// Only an explicit SID rejection should trigger reauthentication.
			return errTunnelIdentity
		}
		message := sanitizeDetail(response.Message, 200)
		// Upstream zju-connect calls log.Fatalf on 10000004/75500002, terminating the
		// whole desktop app; surface ErrSessionExpired instead so nelan can recover.
		if response.Code == 10000004 || response.Code == 75500002 {
			return fmt.Errorf("%w (code %d): %s", ErrSessionExpired, response.Code, message)
		}
		return fmt.Errorf("tcp tunnel authentication failed (code %d): %s", response.Code, message)
	}
	return nil
}

func waitForTCPConnectReply(ctx context.Context, conn net.Conn, reader *bufio.Reader) (reuse bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}

	cancelDone := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		defer close(cancelDone)
		_ = conn.Close()
	})
	defer func() {
		if !stopCancel() {
			<-cancelDone
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
	}()

	serverHello := make([]byte, 2)
	if _, err := io.ReadFull(reader, serverHello); err != nil {
		return false, fmt.Errorf("failed to read tcp tunnel server hello: %w", err)
	}
	if serverHello[0] != 0x05 || serverHello[1] != 0x81 {
		return false, fmt.Errorf("unexpected tcp tunnel server hello: %02X %02X", serverHello[0], serverHello[1])
	}

	authHeader := make([]byte, 2)
	if _, err := io.ReadFull(reader, authHeader); err != nil {
		return false, fmt.Errorf("failed to read tcp tunnel auth response: %w", err)
	}
	if authHeader[0] != 0x53 || authHeader[1] != 0x00 {
		return false, fmt.Errorf("unexpected tcp tunnel auth response: %02X %02X", authHeader[0], authHeader[1])
	}

	var lengthBytes [2]byte
	if _, err := io.ReadFull(reader, lengthBytes[:]); err != nil {
		return false, fmt.Errorf("failed to read tcp tunnel protocol response: %w", err)
	}
	payload := make([]byte, binary.BigEndian.Uint16(lengthBytes[:]))
	if _, err := io.ReadFull(reader, payload); err != nil {
		return false, fmt.Errorf("failed to read tcp tunnel protocol response: %w", err)
	}
	if err := parseTCPTunnelAuthResponse(string(payload)); err != nil {
		return false, err
	}

	status, reuse, err := readSOCKS5ConnectReply(reader)
	if err != nil {
		return false, err
	}
	switch status {
	case 0x00:
		return reuse, nil
	case 0x01:
		return false, errors.New("tcp tunnel server failure")
	case 0x02:
		return false, errors.New("tcp tunnel connection not allowed")
	case 0x03:
		return false, errors.New("network is unreachable")
	case 0x04:
		return false, errors.New("host is unreachable")
	case 0x05:
		return false, errors.New("connection refused")
	case 0x06:
		return false, errors.New("tcp tunnel TTL expired")
	case 0x07:
		return false, errors.New("tcp tunnel command not supported")
	case 0x08:
		return false, errors.New("tcp tunnel address type not supported")
	default:
		return false, fmt.Errorf("tcp tunnel connect failed with status 0x%02X", status)
	}
}

func readSOCKS5ConnectReply(reader *bufio.Reader) (status byte, reuse bool, err error) {
	header := make([]byte, 4)
	if _, err := io.ReadFull(reader, header); err != nil {
		return 0, false, fmt.Errorf("failed to read tcp tunnel connect reply: %w", err)
	}
	if header[0] != 0x05 {
		return 0, false, fmt.Errorf("unexpected tcp tunnel connect version: 0x%02X", header[0])
	}
	if header[1] != 0x00 {
		return header[1], false, nil
	}
	var addressLength int
	switch header[3] {
	case 0x01:
		addressLength = net.IPv4len
	case 0x04:
		addressLength = net.IPv6len
	default:
		return 0, false, fmt.Errorf("unexpected tcp tunnel bind address type: 0x%02X", header[3])
	}
	if _, err := io.CopyN(io.Discard, reader, int64(addressLength+2)); err != nil {
		return 0, false, fmt.Errorf("failed to read tcp tunnel bind address: %w", err)
	}
	return 0, header[2] == 0x01, nil
}

func writeAll(w io.Writer, data []byte) error {
	n, err := w.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

func (c *tcpTunnelConn) Read(b []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if len(b) == 0 {
		return 0, nil
	}
	if c.raw {
		return c.reader.Read(b)
	}
	if len(c.readBuf) > 0 {
		n := copy(b, c.readBuf)
		c.readBuf = c.readBuf[n:]
		return n, nil
	}

	for {
		var header [4]byte
		if _, err := io.ReadFull(c.reader, header[:]); err != nil {
			return 0, err
		}
		switch {
		case header[0] == 0x01 && header[1] == 0x00:
			length := int(binary.BigEndian.Uint16(header[2:]))
			if length == 0 {
				continue
			}
			if length <= len(b) {
				if _, err := io.ReadFull(c.reader, b[:length]); err != nil {
					return 0, err
				}
				return length, nil
			}
			payload := make([]byte, length)
			if _, err := io.ReadFull(c.reader, payload); err != nil {
				return 0, err
			}
			n := copy(b, payload)
			c.readBuf = payload[n:]
			return n, nil
		case header[0] == 0x01 && header[1] == 0x01:
			return 0, io.EOF
		default:
			return 0, fmt.Errorf("unexpected TCP tunnel data frame header: % x", header)
		}
	}
}

func (c *tcpTunnelConn) Write(b []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if len(b) == 0 {
		return 0, nil
	}
	if c.raw {
		return c.tlsConn.Write(b)
	}

	written := 0
	for written < len(b) {
		chunkSize := min(len(b)-written, 0xFFFF)
		frame := make([]byte, 4+chunkSize)
		frame[0] = 0x01
		binary.BigEndian.PutUint16(frame[2:4], uint16(chunkSize))
		copy(frame[4:], b[written:written+chunkSize])
		if err := writeAll(c.tlsConn, frame); err != nil {
			return written, err
		}
		written += chunkSize
	}
	return written, nil
}

func (c *tcpTunnelConn) Close() error {
	writeErr := c.CloseWrite()
	closeErr := c.tlsConn.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func (c *tcpTunnelConn) CloseRead() error {
	if conn, ok := c.tlsConn.(interface{ CloseRead() error }); ok {
		return conn.CloseRead()
	}
	return nil
}

func (c *tcpTunnelConn) CloseWrite() error {
	c.closeWriteOnce.Do(func() {
		c.writeMu.Lock()
		defer c.writeMu.Unlock()
		if c.reuse {
			c.closeWriteErr = writeAll(c.tlsConn, []byte{0x01, 0x01, 0x00, 0x00})
			return
		}
		if conn, ok := c.tlsConn.(interface{ CloseWrite() error }); ok {
			c.closeWriteErr = conn.CloseWrite()
		}
	})
	return c.closeWriteErr
}

func (c *tcpTunnelConn) LocalAddr() net.Addr                { return c.tlsConn.LocalAddr() }
func (c *tcpTunnelConn) RemoteAddr() net.Addr               { return c.tlsConn.RemoteAddr() }
func (c *tcpTunnelConn) SetDeadline(t time.Time) error      { return c.tlsConn.SetDeadline(t) }
func (c *tcpTunnelConn) SetReadDeadline(t time.Time) error  { return c.tlsConn.SetReadDeadline(t) }
func (c *tcpTunnelConn) SetWriteDeadline(t time.Time) error { return c.tlsConn.SetWriteDeadline(t) }
