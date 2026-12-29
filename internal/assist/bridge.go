package assist

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	allowed       = "allowed"
	denied        = "denied"
	invalid       = "invalid_arguments"
	mismatch      = "selection_mismatch"
	bridgeTimeout = 2 * time.Second
)

type request struct {
	Name    string
	Guard   string
	Invalid bool
}

type reply struct {
	Outcome string
	Result  json.RawMessage `json:",omitempty"`
}

// Neither endpoint accepts a path, hostname or address from a tool call.
// Hashing keeps the random credential out of directory listings. The short
// basename also fits Windows and Darwin's small AF_UNIX sun_path.
func socketPath(key string) string {
	dir := os.TempDir()
	if !filepath.IsAbs(dir) || strings.HasPrefix(filepath.ToSlash(dir), "//") {
		return ""
	}
	if runtime.GOOS == "darwin" && len(dir) > 70 {
		dir = "/tmp"
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, "nl-"+hex.EncodeToString(sum[:10]), "s")
}

func listen(p Preview) (*grant, error) {
	key := rand.Text()
	path := socketPath(key)
	if path == "" {
		return nil, os.ErrInvalid
	}
	dir := filepath.Dir(path)
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		os.Remove(dir)
		return nil, err
	}
	// Use wall time for the visible deadline, even where the monotonic
	// clock stops while a laptop sleeps. The independent timer is a backstop.
	return &grant{key: key, preview: p, listener: l, expires: time.Now().Add(GrantTTL).Round(0)}, nil
}

// Authenticate both directions. Each reader supplies a new random challenge,
// and authenticates the exact JSON bytes before decoding them. The session
// credential itself never crosses the socket.
func tag(key, direction string, nonce, data []byte) []byte {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(direction))
	m.Write(nonce)
	m.Write(data)
	return m.Sum(nil)
}

func send(peer net.Conn, key, direction string, v any) error {
	var nonce [32]byte
	if _, err := io.ReadFull(peer, nonce[:]); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// A peer may pipeline its next challenge with this frame. Consume
	// precisely the tagged bytes and leave the challenge for the next read.
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	frame = append(frame, tag(key, direction, nonce[:], data)...)
	_, err = peer.Write(append(frame, data...))
	return err
}

func receive(peer net.Conn, key, direction string, dest any, limit uint32) error {
	var nonce [32]byte
	rand.Read(nonce[:])
	if _, err := peer.Write(nonce[:]); err != nil {
		return err
	}
	var header [4 + sha256.Size]byte
	if _, err := io.ReadFull(peer, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(header[:4])
	if size > limit {
		return errors.New("local frame too large")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(peer, data); err != nil {
		return err
	}
	if !hmac.Equal(header[4:], tag(key, direction, nonce[:], data)) {
		return errors.New("invalid local session")
	}
	return json.Unmarshal(data, dest)
}

func (c *Controller) exchange(g *grant, peer net.Conn) {
	peer.SetDeadline(time.Now().Add(bridgeTimeout))
	var req request
	if receive(peer, g.key, "request", &req, 2048) != nil {
		return
	}
	resp := c.dispatch(g, req)
	send(peer, g.key, "response", resp)
}

func callDesktop(key string, req request) reply {
	unavailable := reply{Outcome: denied}
	if len(key) < 26 || len(key) > 128 {
		return unavailable
	}
	path := socketPath(key)
	if path == "" {
		return unavailable
	}
	peer, err := net.DialTimeout("unix", path, bridgeTimeout)
	if err != nil {
		return unavailable
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(bridgeTimeout))
	var resp reply
	if send(peer, key, "request", req) != nil || receive(peer, key, "response", &resp, maxResultBytes+1024) != nil {
		return unavailable
	}
	return resp
}
