package workspace

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/store"
	"nelan/internal/ui/kit"
	"nelan/internal/vpn"
)

const (
	automaticDomain = "自动（网关默认）"
	manualDomain    = "手动输入"
)

type profileAuth struct {
	methodLabel  *ui.Signal[string]
	domain       *ui.Signal[string]
	domainMode   *ui.Signal[string]
	config       *ui.Signal[*vpn.GatewayAuth]
	problem      *ui.Signal[string]
	preferMethod bool // saved profile or a method explicitly chosen in the form
}

func newProfileAuth(draft *profileModalState) *profileAuth {
	profile := draft.Profile
	domain := strings.TrimSpace(profile.Domain)
	mode := automaticDomain
	var config *vpn.GatewayAuth
	if domain != "" {
		mode = manualDomain
		if saved := savedGatewayAuth(profile); saved != nil {
			if _, ok := saved.Choose(methodIDFor(methodLabelFor(profile.Method)), domain); ok {
				config = saved
			}
		}
	}
	return &profileAuth{
		methodLabel:  ui.NewSignal(methodLabelFor(profile.Method)),
		domain:       ui.NewSignal(domain),
		domainMode:   ui.NewSignal(mode),
		config:       ui.NewSignalFunc(config, nil),
		problem:      ui.NewSignal(""),
		preferMethod: !draft.IsNew,
	}
}

func savedGatewayAuth(profile store.Profile) *vpn.GatewayAuth {
	saved := profile.GatewayAuth
	if saved == nil || len(saved.Options) == 0 {
		return nil
	}
	config := &vpn.GatewayAuth{
		DefaultDomain: saved.DefaultDomain,
		Options:       make([]vpn.AuthOption, 0, len(saved.Options)),
	}
	for _, opt := range saved.Options {
		config.Options = append(config.Options, vpn.AuthOption{
			AuthType:    opt.AuthType,
			AuthName:    opt.AuthName,
			LoginDomain: opt.LoginDomain,
			Supported:   opt.Supported,
		})
	}
	return config
}

func (a *profileAuth) snapshot() *store.GatewayAuth {
	config := a.config.Peek()
	if config == nil || len(config.Options) == 0 {
		return nil
	}
	saved := &store.GatewayAuth{
		DefaultDomain: config.DefaultDomain,
		Options:       make([]store.AuthOption, 0, len(config.Options)),
	}
	for _, opt := range config.Options {
		saved.Options = append(saved.Options, store.AuthOption{
			AuthType:    opt.AuthType,
			AuthName:    opt.AuthName,
			LoginDomain: opt.LoginDomain,
			Supported:   opt.Supported,
		})
	}
	return saved
}

func (a *profileAuth) selection() [3]string {
	return [3]string{a.methodLabel.Peek(), a.domainMode.Peek(), a.domain.Peek()}
}

func (a *profileAuth) offline(err error) {
	a.clearDiscovery()
	a.problem.Set(err.Error())
}

// A new SPA code can expose different authentication sources at the same
// gateway. Keep the selected domain editable while waiting for another probe.
func (a *profileAuth) clearDiscovery() {
	if a.config.Peek() != nil {
		a.config.Set(nil)
		if a.domain.Peek() == "" {
			a.domainMode.Set(automaticDomain)
		}
	}
	if a.methodLabel.Peek() == "" {
		a.methodLabel.Set(loginMethodLabels[0])
	}
	if a.domain.Peek() != "" {
		a.domainMode.Set(manualDomain)
	}
	a.problem.Set("")
}

func (a *profileAuth) reset() {
	if a.config.Peek() != nil {
		a.methodLabel.Set(loginMethodLabels[0])
		a.preferMethod = false
	}
	a.config.Set(nil)
	a.problem.Set("")
	a.domainMode.Set(automaticDomain)
	a.domain.Set("")
}

func (a *profileAuth) apply(config vpn.GatewayAuth) {
	config.Options = slices.Clone(config.Options)
	a.config.Set(&config)
	method := methodIDFor(a.methodLabel.Peek())
	source, ok := config.Choose("", "")
	if !ok {
		a.methodLabel.Set("")
		a.domain.Set("")
		a.problem.Set("网关未提供当前版本支持的主认证方式")
		return
	}
	// Preserve a valid saved or manually selected source on re-detection.
	if domain := a.domain.Peek(); a.preferMethod || domain != "" {
		if current, found := config.Choose(method, domain); found {
			source = current
		} else if current, found := config.Choose(method, ""); found {
			source = current
		}
	}
	a.methodLabel.Set(methodLabelFor(source.AuthType))
	a.domain.Set(source.LoginDomain)
	a.problem.Set("")
}

func (a *profileAuth) unavailable() bool {
	return a.config.Get() != nil && a.methodLabel.Get() == ""
}

func (a *profileAuth) render() {
	ui.DynamicOn(a.config.Get, func(config *vpn.GatewayAuth) {
		methods := loginMethodLabels
		if config != nil {
			methods = nil
			for _, opt := range config.Options {
				label := methodLabelFor(opt.AuthType)
				if opt.Supported && !slices.Contains(methods, label) {
					methods = append(methods, label)
				}
			}
		}
		labelStyle := style.Of(style.FontSize(12.5), style.FontWeight(style.Medium), style.TextColor(kit.Tokens.TextSecondary))
		ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			ui.Text("认证方式").Style(labelStyle)
			kit.Select(a.methodLabel, methods,
				kit.WithKey("field-profile-method"), kit.WithAriaLabel("认证方式"),
				kit.WithPlaceholder("暂无可用方式"), kit.WithDisabled(len(methods) == 0), kit.WithFullWidth(),
			).OnChange(func() {
				a.preferMethod = true
				if config != nil {
					source, _ := config.Choose(methodIDFor(a.methodLabel.Peek()), "")
					a.domain.Set(source.LoginDomain)
				}
			})
		})
		ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			ui.Text("认证域").Style(labelStyle)
			if config == nil {
				kit.Select(a.domainMode, []string{automaticDomain, manualDomain},
					kit.WithKey("field-profile-domain"), kit.WithAriaLabel("认证域"), kit.WithFullWidth(),
				).OnChange(func() { a.domain.Set("") })
				ui.Show(func() bool { return a.domainMode.Get() == manualDomain }, func() {
					kit.TextField(a.domain, kit.WithPlaceholder("输入认证域标识，如 local"),
						kit.WithKey("field-profile-domain-manual"), kit.WithAriaLabel("手动认证域"), kit.WithFullWidth())
				})
				return
			}
			ui.DynamicOn(a.methodLabel.Get, func(label string) {
				method := methodIDFor(label)
				recommended, _ := config.Choose(method, "")
				var domains []string
				sources := make(map[string]vpn.AuthOption)
				for _, opt := range config.Options {
					// An empty saved domain means automatic selection, so it
					// cannot identify a separate source alongside named ones.
					if opt.Supported && opt.AuthType == method && (opt.LoginDomain != "" || recommended.LoginDomain == "") {
						domains = append(domains, opt.LoginDomain)
						sources[opt.LoginDomain] = opt
					}
				}
				kit.Select(a.domain, domains,
					kit.WithKey("field-profile-domain"), kit.WithAriaLabel("认证域"), kit.WithFullWidth(),
					kit.WithDisabled(len(domains) == 0), kit.WithPlaceholder("暂无可用认证域"),
					kit.WithSelectFormat(func(domain string) (string, string) {
						source, ok := sources[domain]
						if !ok {
							return "", ""
						}
						if source.AuthName == "" {
							if domain == "" {
								return automaticDomain, ""
							}
							return domain, ""
						}
						return source.AuthName, domain
					}),
				).OnChange(func() { a.domainMode.Set(manualDomain) })
			})
		})
	})
	ui.Text(func() string {
		if problem := a.problem.Get(); problem != "" {
			return problem
		}
		if a.config.Get() == nil {
			return "默认使用网关推荐的认证源，也可以手动输入认证域。"
		}
		return "已读取网关认证源，请选择与账号对应的认证域。"
	}).Style(kit.TextCaption, style.When(func() bool { return a.problem.Get() != "" }, style.TextColor(kit.Tokens.Danger)))
}
