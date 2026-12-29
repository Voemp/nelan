//go:build linux && !android

package platform

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const gnomeSchema = "org.gnome.system.proxy"

func (b *desktopProxy) readGNOME(ctx context.Context) (ServiceProxy, error) {
	get := func(schema, key string) (string, error) {
		return b.run(ctx, "gsettings", "get", gnomeSchema+schema, key)
	}
	var s ServiceProxy
	// Never enumerate all keys. In particular, do not read or journal the
	// HTTP authentication user/password, or include the PAC URL in errors.
	pac, err := get("", "autoconfig-url")
	if err != nil {
		return s, err
	}
	if pac != "''" {
		return s, errors.New("GNOME 存在 PAC 自动配置，已保留原设置")
	}
	auth, err := get(".http", "use-authentication")
	if err != nil {
		return s, err
	}
	if auth != "false" {
		return s, errors.New("GNOME HTTP 代理使用认证或无法确认认证状态，已保留原设置")
	}
	// Manual mode would also activate a dormant SOCKS/FTP proxy.
	for _, protocol := range []string{".socks", ".ftp"} {
		host, err := get(protocol, "host")
		if err != nil {
			return s, err
		}
		if host != "''" {
			return s, errors.New("GNOME 已配置 SOCKS 或 FTP 代理，已保留原设置")
		}
	}
	for _, field := range []struct {
		schema string
		ep     *Endpoint
	}{{".http", &s.Web}, {".https", &s.Secure}} {
		host, err := get(field.schema, "host")
		if err != nil {
			return s, err
		}
		port, err := get(field.schema, "port")
		if err != nil {
			return s, err
		}
		if len(host) < 2 || host[0] != '\'' || host[len(host)-1] != '\'' || !validDesktopHost(host[1:len(host)-1]) {
			return s, errors.New("GNOME 代理地址格式不受支持，已保留原设置")
		}
		n, err := strconv.Atoi(port)
		if err != nil || n < 0 || n > 65535 || strconv.Itoa(n) != port {
			return s, errors.New("GNOME 代理端口无效，已保留原设置")
		}
		*field.ep = Endpoint{Server: host[1 : len(host)-1], Port: n}
	}
	mode, err := get("", "mode")
	if err != nil {
		return s, err
	}
	switch mode {
	case "'none'":
	case "'manual'":
		s.Web.Enabled, s.Secure.Enabled = true, true
	case "'auto'":
		return s, errors.New("GNOME 已启用 PAC 自动代理，已保留原设置")
	default:
		return s, errors.New("无法识别 GNOME 代理模式，已保留原设置")
	}
	s.Name = gnomeProxy
	return s, nil
}

const (
	kdeMode uint8 = 1 << iota
	kdeHTTP
	kdeHTTPS
	kdeAbsent = "@nelan:unset@"
)

func (b *desktopProxy) readKDE(ctx context.Context) (ServiceProxy, error) {
	var s ServiceProxy
	get := func(key string, mask uint8) (string, error) {
		read := func(fallback string) (string, error) {
			return b.run(ctx, "kreadconfig"+b.version, "--file", "kioslaverc", "--group", "Proxy Settings",
				"--key", key, "--default", fallback)
		}
		value, err := read(kdeAbsent)
		if err != nil {
			return "", err
		}
		if value == kdeAbsent {
			// A literal value equal to the fallback must never be mistaken
			// for an absent key, especially for a PAC script.
			const other = kdeAbsent + "?"
			if check, err := read(other); err != nil {
				return "", err
			} else if check != other {
				return "", errors.New("无法确认 KDE 代理设置，已保留原设置")
			}
			s.UnsetKeys |= mask
			return "", nil
		}
		return value, nil
	}
	for _, key := range []string{"Proxy Config Script", "socksProxy", "ftpProxy"} {
		v, err := get(key, 0)
		if err != nil {
			return s, err
		}
		if v != "" {
			return s, errors.New("KDE 已配置 PAC、SOCKS 或 FTP 代理，已保留原设置")
		}
	}
	for _, field := range []struct {
		key  string
		mask uint8
		ep   *Endpoint
	}{{"httpProxy", kdeHTTP, &s.Web}, {"httpsProxy", kdeHTTPS, &s.Secure}} {
		value, err := get(field.key, field.mask)
		if err != nil {
			return s, err
		}
		if value == "" {
			continue
		}
		// KIO stores an HTTP proxy URL followed by a space and a port.
		// Reject credentials and any format we cannot restore byte for byte.
		server, port, ok := strings.Cut(strings.TrimPrefix(value, "http://"), " ")
		server = strings.TrimSuffix(strings.TrimPrefix(server, "["), "]")
		n, err := strconv.Atoi(port)
		ep := Endpoint{Server: server, Port: n}
		if !ok || err != nil || n < 1 || n > 65535 || !validDesktopHost(server) || kdeEndpoint(ep) != value {
			return s, fmt.Errorf("KDE %s 包含不支持的代理设置，已保留原设置", field.key)
		}
		*field.ep = ep
	}
	mode, err := get("ProxyType", kdeMode)
	if err != nil {
		return s, err
	}
	switch {
	case mode == "0" || s.UnsetKeys&kdeMode != 0:
	case mode == "1":
		s.Web.Enabled, s.Secure.Enabled = true, true
	case mode == "2" || mode == "3":
		return s, errors.New("KDE 已启用 PAC 或自动发现代理，已保留原设置")
	default:
		return s, errors.New("KDE 正在使用系统环境代理或未知代理模式，已保留原设置")
	}
	s.Name = kdeProxy
	return s, nil
}

func kdeEndpoint(ep Endpoint) string {
	if ep.Server == "" {
		return ""
	}
	host := ep.Server
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return "http://" + host + " " + strconv.Itoa(ep.Port)
}

func (b *desktopProxy) kdeWrite(key, value string, unset bool) []string {
	args := []string{"kwriteconfig" + b.version, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", key}
	if unset {
		return append(args, "--delete")
	}
	return append(args, value)
}
