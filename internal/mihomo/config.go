package mihomo

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os/exec"
	"strconv"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

var (
	ErrInvalidConfig      = errors.New("Mihomo 配置校验失败，请检查 YAML、规则与外部依赖")
	ErrControllerConflict = errors.New("配置指定了额外的 external-controller，请先确认移除冲突的控制接口")
	ErrListener           = errors.New("Mihomo 监听端口或 TUN 未生效，请检查端口占用及系统权限")
)

// Only decode fields required for isolation and verification. Never marshal this
// projection back to YAML: the supplied bytes are the entire configuration.
type inbounds struct {
	Port        int    `yaml:"port" json:"port"`
	Socks       int    `yaml:"socks-port" json:"socks-port"`
	Mixed       int    `yaml:"mixed-port" json:"mixed-port"`
	Redir       int    `yaml:"redir-port" json:"redir-port"`
	TProxy      int    `yaml:"tproxy-port" json:"tproxy-port"`
	AllowLAN    bool   `yaml:"allow-lan" json:"allow-lan"`
	BindAddress string `yaml:"bind-address" json:"bind-address"`
	Tun         struct {
		Enable bool `yaml:"enable" json:"enable"`
	} `yaml:"tun" json:"tun"`
}

func inspect(raw []byte) (inbounds, error) {
	if !utf8.Valid(raw) {
		return inbounds{}, ErrInvalidConfig
	}
	var config *struct {
		Inbounds inbounds `yaml:",inline"`
		HTTP     string   `yaml:"external-controller"`
		TLS      string   `yaml:"external-controller-tls"`
		Unix     string   `yaml:"external-controller-unix"`
		Pipe     string   `yaml:"external-controller-pipe"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	if decoder.Decode(&config) != nil || config == nil || decoder.Decode(new(yaml.Node)) != io.EOF {
		return inbounds{}, ErrInvalidConfig
	}
	if config.HTTP != "" || config.TLS != "" || config.Unix != "" || config.Pipe != "" {
		return inbounds{}, ErrControllerConflict
	}
	return config.Inbounds, nil
}

// Check runs the same core as Apply in test mode, then probes the availability
// of new loopback ports without accepting any connections or changing the
// running core's configuration. Referenced resources must be approved
// by the caller before passing the configuration to Mihomo, even for -t.
func (e *Engine) Check(ctx context.Context, raw []byte) error {
	return e.configure(ctx, raw, checkOnly)
}

func (e *Engine) check(ctx context.Context, raw []byte) (inbounds, error) {
	if err := ctx.Err(); err != nil {
		return inbounds{}, err
	}
	want, err := inspect(raw)
	if err != nil {
		return inbounds{}, err
	}
	cmd, err := e.command(ctx, "-t", "-f", "-")
	if err != nil {
		return inbounds{}, err
	}
	release, err := startGuarded(cmd, raw)
	if err != nil {
		if ctx.Err() != nil {
			return inbounds{}, ctx.Err()
		}
		return inbounds{}, err
	}
	err = cmd.Wait()
	release()
	if err != nil {
		if ctx.Err() != nil {
			return inbounds{}, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return inbounds{}, ErrInvalidConfig
		}
		return inbounds{}, ErrExecutable
	}
	e.mu.Lock()
	var previous inbounds
	if e.current != nil && e.status.Running {
		previous = e.current.want
	}
	e.mu.Unlock()
	return want, want.checkPorts(ctx, previous)
}

// Only probe loopback, never a user's network interface. The core uses IPv4
// loopback regardless of bind-address when allow-lan is off.
func (b inbounds) loopback() string {
	if !b.AllowLAN {
		return "127.0.0.1"
	}
	switch b.BindAddress {
	case "", "*", "0.0.0.0", "localhost":
		return "127.0.0.1"
	case "[::]", "[::1]":
		return "::1"
	}
	if ip := net.ParseIP(b.BindAddress); ip.IsLoopback() {
		return ip.String()
	}
	return ""
}

func (b inbounds) checkPorts(ctx context.Context, old inbounds) error {
	host := b.loopback()
	if host == "" {
		return nil
	}
	if host != old.loopback() {
		old = inbounds{}
	}
	var lc net.ListenConfig
	seen := make(map[int]bool)
	for _, port := range []int{b.Port, b.Socks, b.Mixed, b.Redir, b.TProxy} {
		if port == 0 {
			continue
		}
		if port < 0 || port > 65535 || seen[port] {
			return ErrListener
		}
		seen[port] = true
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		ownedUDP := port == old.Socks || port == old.Mixed || port == old.Redir || port == old.TProxy
		if !ownedUDP && port != old.Port {
			listener, err := lc.Listen(ctx, "tcp", addr)
			if err != nil {
				return ErrListener
			}
			listener.Close()
		}
		if !ownedUDP && port != b.Port {
			packet, err := lc.ListenPacket(ctx, "udp", addr)
			if err != nil {
				return ErrListener
			}
			packet.Close()
		}
	}
	return ctx.Err()
}
