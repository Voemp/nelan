package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"nelan/internal/network/routing"
)

const (
	DefaultListenAddress              = "127.0.0.1"
	DefaultSOCKSPort                  = 1080
	DefaultHealthCheckIntervalSeconds = 60
	MinHealthCheckIntervalSeconds     = 15
	MaxHealthCheckIntervalSeconds     = 3600

	DefaultUpdateCheckIntervalSeconds = 24 * 60 * 60
	MinUpdateCheckIntervalSeconds     = 60 * 60
	MaxUpdateCheckIntervalSeconds     = 7 * 24 * 60 * 60

	ProtocolATrust      = "atrust"
	ProtocolEasyConnect = "easyconnect"
)

type Settings struct {
	ListenAddress              string `json:"listen_address,omitempty"`
	SOCKSPort                  int    `json:"socks_port,omitempty"`
	SOCKSEnabled               *bool  `json:"socks_enabled,omitempty"`
	HealthCheckIntervalSeconds int    `json:"health_check_interval_seconds,omitempty"`
	AutoReconnect              *bool  `json:"auto_reconnect,omitempty"`
	NotifyOnDisconnect         *bool  `json:"notify_on_disconnect,omitempty"`
	UpdateCheckIntervalSeconds int    `json:"update_check_interval_seconds,omitempty"`
	NotifyOnUpdate             *bool  `json:"notify_on_update,omitempty"`
	TrayUpdateBadge            *bool  `json:"tray_update_badge,omitempty"`
	AutoDownloadUpdates        *bool  `json:"auto_download_updates,omitempty"`
}

func BoolPtr(v bool) *bool { return &v }

func DefaultSettings() Settings {
	return Settings{
		ListenAddress:              DefaultListenAddress,
		SOCKSPort:                  DefaultSOCKSPort,
		SOCKSEnabled:               BoolPtr(true),
		HealthCheckIntervalSeconds: DefaultHealthCheckIntervalSeconds,
		AutoReconnect:              BoolPtr(true),
		NotifyOnDisconnect:         BoolPtr(true),
		UpdateCheckIntervalSeconds: DefaultUpdateCheckIntervalSeconds,
		NotifyOnUpdate:             BoolPtr(false),
		TrayUpdateBadge:            BoolPtr(true),
		AutoDownloadUpdates:        BoolPtr(false),
	}
}

func NormalizeSettings(s Settings) Settings {
	s.ListenAddress = strings.TrimSpace(s.ListenAddress)
	if s.ListenAddress == "" {
		s.ListenAddress = DefaultListenAddress
	}
	if s.SOCKSPort < 1 || s.SOCKSPort > 65535 {
		s.SOCKSPort = DefaultSOCKSPort
	}
	s.SOCKSEnabled = BoolPtr(s.IsSOCKSEnabled())
	if s.HealthCheckIntervalSeconds < MinHealthCheckIntervalSeconds || s.HealthCheckIntervalSeconds > MaxHealthCheckIntervalSeconds {
		s.HealthCheckIntervalSeconds = DefaultHealthCheckIntervalSeconds
	}
	s.AutoReconnect = BoolPtr(s.IsAutoReconnect())
	s.NotifyOnDisconnect = BoolPtr(s.IsNotifyOnDisconnect())
	if s.UpdateCheckIntervalSeconds < MinUpdateCheckIntervalSeconds || s.UpdateCheckIntervalSeconds > MaxUpdateCheckIntervalSeconds {
		s.UpdateCheckIntervalSeconds = DefaultUpdateCheckIntervalSeconds
	}
	s.NotifyOnUpdate = BoolPtr(s.IsNotifyOnUpdate())
	s.TrayUpdateBadge = BoolPtr(s.IsTrayUpdateBadge())
	s.AutoDownloadUpdates = BoolPtr(s.IsAutoDownloadUpdates())
	return s
}

func (s Settings) IsSOCKSEnabled() bool {
	return s.SOCKSEnabled == nil || *s.SOCKSEnabled
}

func (s Settings) IsAutoReconnect() bool {
	return s.AutoReconnect == nil || *s.AutoReconnect
}

func (s Settings) IsNotifyOnDisconnect() bool {
	return s.NotifyOnDisconnect == nil || *s.NotifyOnDisconnect
}

func (s Settings) IsNotifyOnUpdate() bool {
	return s.NotifyOnUpdate != nil && *s.NotifyOnUpdate
}

func (s Settings) IsTrayUpdateBadge() bool {
	return s.TrayUpdateBadge == nil || *s.TrayUpdateBadge
}

func (s Settings) IsAutoDownloadUpdates() bool {
	return s.AutoDownloadUpdates != nil && *s.AutoDownloadUpdates
}

type AuthOption struct {
	AuthType    string `json:"auth_type"`
	AuthName    string `json:"auth_name,omitempty"`
	LoginDomain string `json:"login_domain,omitempty"`
	Supported   bool   `json:"supported,omitempty"`
}

// GatewayAuth caches the non-sensitive authentication sources advertised by a
// profile's gateway for display in the editor. Login still fetches the live
// configuration from the gateway.
type GatewayAuth struct {
	DefaultDomain string       `json:"default_domain,omitempty"`
	Options       []AuthOption `json:"options,omitempty"`
}

type SSHJump struct {
	Enabled  bool     `json:"enabled,omitempty"`
	Host     string   `json:"host,omitempty"`
	Port     int      `json:"port,omitempty"`
	Username string   `json:"username,omitempty"`
	KeyPath  string   `json:"key_path,omitempty"`
	HostKey  string   `json:"host_key,omitempty"`
	Targets  []string `json:"targets,omitempty"`
}

type Profile struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Protocol    string          `json:"protocol,omitempty"`
	Gateway     string          `json:"gateway"`
	Method      string          `json:"method"`
	Username    string          `json:"username,omitempty"`
	Domain      string          `json:"domain,omitempty"`
	GatewayAuth *GatewayAuth    `json:"gateway_auth,omitempty"`
	Phone       string          `json:"phone,omitempty"`
	HID         string          `json:"hid,omitempty"`
	HIDMAC      string          `json:"hid_mac,omitempty"`
	HIDHostname string          `json:"hid_hostname,omitempty"`
	HIDRegister bool            `json:"hid_register,omitempty"`
	Remember    bool            `json:"remember,omitempty"`
	AutoLogin   bool            `json:"auto_login,omitempty"`
	Disabled    map[string]bool `json:"disabled,omitempty"`
	// SSHJump adds an optional SSH jump-host layer for selected TCP targets.
	// Credentials are stored separately in the system secret store.
	SSHJump SSHJump `json:"ssh_jump,omitempty"`
	// SOCKSEnabled enables a dedicated loopback SOCKS5 listener for this
	// profile. It is disabled by default; SOCKSPort 0 means auto-assigned.
	SOCKSEnabled bool `json:"socks_enabled,omitempty"`
	SOCKSPort    int  `json:"socks_port,omitempty"`
}

func (p Profile) NormalizedProtocol() string {
	if strings.EqualFold(strings.TrimSpace(p.Protocol), ProtocolEasyConnect) {
		return ProtocolEasyConnect
	}
	return ProtocolATrust
}

type Choice struct {
	Target    routing.Target `json:"target"`
	ProfileID string         `json:"profile_id"`
}

// NetworkMode is independent of SOCKS listeners. An empty value means the
// user did not opt into changing system settings after the next login.
type NetworkMode string

const (
	ModeForget NetworkMode = ""
	ModeOff    NetworkMode = "off"
	ModeProxy  NetworkMode = "proxy"
	ModeTUN    NetworkMode = "tun"
)

type Config struct {
	// Nil preserves the pre-plugin behavior of installations with profiles.
	SecurityAccess *bool       `json:"security_access,omitempty"`
	Appearance     Appearance  `json:"appearance,omitzero"`
	CorePaused     bool        `json:"core_paused,omitempty"`
	MonochromeTray bool        `json:"monochrome_tray,omitempty"`
	SilentStartup  bool        `json:"silent_startup,omitempty"`
	LastMode       NetworkMode `json:"last_network_mode,omitempty"`
	Version        int         `json:"version"`
	Profiles       []Profile   `json:"profiles"`
	Choices        []Choice    `json:"choices,omitempty"`
	Settings       Settings    `json:"settings,omitempty"`
}

// Appearance never contains proxy settings, inline secrets or editor contents.
type Appearance struct {
	Theme     string `json:"theme,omitempty"`
	Sidebar   int    `json:"sidebar,omitempty"`
	Collapsed bool   `json:"collapsed,omitempty"`
}

func (c Config) AccessEnabled() bool {
	if c.SecurityAccess != nil {
		return *c.SecurityAccess
	}
	return len(c.Profiles) > 0
}

// ValidateProfileID checks the key used for sessions, listeners and credentials.
// MyGo secret keys are limited to 256 bytes, including the longest suffix.
func ValidateProfileID(id string) error {
	if strings.TrimSpace(id) == "" || strings.ContainsRune(id, 0) || !utf8.ValidString(id) || len(id) > 256-len(".password") {
		return errors.New("接入点 ID 无效")
	}
	return nil
}

func validateProfileIDs(profiles []Profile) error {
	seen := make(map[string]int, len(profiles))
	for i, p := range profiles {
		if err := ValidateProfileID(p.ID); err != nil {
			return fmt.Errorf("配置中第 %d 个%w", i+1, err)
		}
		if previous, ok := seen[p.ID]; ok {
			return fmt.Errorf("配置中第 %d 和第 %d 个接入点 ID 重复", previous+1, i+1)
		}
		seen[p.ID] = i
	}
	return nil
}

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{Version: 1, Settings: DefaultSettings()}, nil
	}
	if err != nil {
		return Config{}, err
	}
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return Config{}, err
	}
	if config.Version != 1 {
		return Config{}, fmt.Errorf("不支持的配置版本 %d", config.Version)
	}
	if err := validateProfileIDs(config.Profiles); err != nil {
		return Config{}, err
	}
	config.Settings = NormalizeSettings(config.Settings)
	switch config.LastMode {
	case ModeOff, ModeProxy, ModeTUN:
	default:
		config.LastMode = ModeForget
	}
	return config, nil
}

func Save(path string, config Config) error {
	if err := validateProfileIDs(config.Profiles); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".nelan-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(config); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
