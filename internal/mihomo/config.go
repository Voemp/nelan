package mihomo

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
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
	Port     int  `yaml:"port" json:"port"`
	Socks    int  `yaml:"socks-port" json:"socks-port"`
	Mixed    int  `yaml:"mixed-port" json:"mixed-port"`
	Redir    int  `yaml:"redir-port" json:"redir-port"`
	TProxy   int  `yaml:"tproxy-port" json:"tproxy-port"`
	AllowLAN bool `yaml:"allow-lan" json:"allow-lan"`
	Tun      struct {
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

// Check runs the same core as Apply in test mode. It does not open listeners or
// upload YAML to an existing controller. Referenced resources must be approved
// by the caller before passing the configuration to Mihomo, even for -t.
func (e *Engine) Check(ctx context.Context, raw []byte) error {
	_, err := e.check(ctx, raw)
	return err
}

func (e *Engine) check(ctx context.Context, raw []byte) (inbounds, error) {
	if err := ctx.Err(); err != nil {
		return inbounds{}, err
	}
	want, err := inspect(raw)
	if err != nil {
		return inbounds{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	cmd, err := e.command(ctx, "-t", "-f", "-")
	if err != nil {
		return inbounds{}, err
	}
	cmd.Stdin = bytes.NewReader(raw)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return inbounds{}, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return inbounds{}, ErrInvalidConfig
		}
		return inbounds{}, ErrExecutable
	}
	return want, nil
}
