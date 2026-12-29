package device

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"tailscale.com/net/tsaddr"
)

const (
	protocolVersion = 1
	opStatus        = "status"
	opConnect       = "connect"
	opInspect       = "status-sessions"
	opSession       = "connect-session"
	opConfig        = "config"
	opDiagnostics   = "diagnostics"
	maxFrame        = 2048
	maxConfig       = 16 << 20
	maxDiagnostics  = 512 << 10
	maxEvidence     = 32 << 10
	handshakeLimit  = 10 * time.Second
)

// One request per authenticated connection. Identity, grant and routing
// decisions are never supplied by the requester. A successful CONNECT is
// followed immediately by raw TCP data, without a buffering decoder.
type request struct {
	Version  int
	Op       string
	Address  string
	Sessions []string `json:",omitempty"`
}

type reply struct {
	Version     int
	Code        string
	Permissions Permissions
	Sharing     bool
	Ready       bool
	SecureReady bool
	Size        int
	SessionID   string `json:",omitempty"`
	Secure      bool   `json:",omitempty"`
	Details     bool   `json:",omitempty"`
}

func (r reply) result() error {
	if r.Version != protocolVersion {
		return ErrUnavailable
	}
	switch r.Code {
	case "ok":
		return nil
	case "denied":
		return ErrDenied
	case "protected":
		return ErrProtected
	case "target":
		return ErrTarget
	default:
		return ErrUnavailable
	}
}

func reject(w io.Writer, err error) {
	code := "unavailable"
	switch {
	case errors.Is(err, ErrDenied), errors.Is(err, ErrIdentity):
		code = "denied"
	case errors.Is(err, ErrProtected):
		code = "protected"
	case errors.Is(err, ErrTarget):
		code = "target"
	}
	_ = writeFrame(w, reply{Version: protocolVersion, Code: code})
}

func writeFrame(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil || len(data) > maxFrame {
		return ErrTarget
	}
	_, err = w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(data))), data...))
	return err
}

func readFrame(r io.Reader, v any) error {
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint16(header[:])
	if size == 0 || size > maxFrame {
		return ErrUnavailable
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	return decodeJSON(data, v)
}

func decodeJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.Decode(new(any)) != io.EOF {
		return ErrUnavailable
	}
	return nil
}

func payloadLimit(op string) int {
	switch op {
	case opConfig:
		return maxConfig
	case opDiagnostics:
		return maxDiagnostics
	case opInspect:
		return maxEvidence
	default:
		return 0
	}
}

// canonicalTarget never resolves a name. Use the same canonical spelling for
// checking protected targets and dialing so aliases cannot bypass a grant.
func canonicalTarget(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || n == 0 {
		return "", ErrTarget
	}
	port = strconv.Itoa(int(n))
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsLoopback() || tsaddr.IsTailscaleIP(ip) {
			return "", ErrTarget
		}
		return net.JoinHostPort(ip.String(), port), nil
	}
	if len(host) == 0 || len(host) > 253 || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "", ErrTarget
	}
	for part := range strings.SplitSeq(host, ".") {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return "", ErrTarget
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return "", ErrTarget
			}
		}
	}
	if strings.Trim(host, ".0123456789") == "" {
		return "", ErrTarget
	}
	return net.JoinHostPort(host, port), nil
}
