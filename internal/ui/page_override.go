package workspace

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/network/routing"
	"nelan/internal/store"
	"nelan/internal/ui/kit"
)

var overrideFormatTabs = []kit.TabItem{
	{ID: string(routing.OverrideJS), Label: "JS 脚本"},
	{ID: string(routing.OverrideYAML), Label: "YAML 覆写"},
	{ID: string(routing.OverrideRuleSet), Label: "规则集"},
}

type overrideCodeLine struct {
	LineNum   int
	Text      string
	IsComment bool
}

var (
	choicePillTransition = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: kit.DurFast, Ease: kit.EaseOut},
		Opacity:   true,
		Pose:      true,
		Colors:    true,
	})

	choicePillStyle = style.Of(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Height(24),
		style.Padding(0, 9),
		style.Radius(999),
		style.BorderWidth(1),
		style.BorderColor(kit.Tokens.Border),
		style.Background(kit.Tokens.ControlBg),
		style.TextColor(kit.Tokens.TextSecondary),
		style.FontSize(11.5),
		style.FontWeight(style.Medium),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.Hover(
			style.Background(kit.Tokens.DangerSoft),
			style.BorderColor(kit.Tokens.Danger.Alpha(0.35)),
			style.TextColor(kit.Tokens.Danger),
		),
		style.Pressed(style.Scale(0.97)),
		style.Enter(style.Opacity(0), style.Scale(0.92)),
		style.Exit(style.Opacity(0), style.Scale(0.92)),
		choicePillTransition,
	)

	overrideCheckboxBoxStyle = style.Of(
		style.Width(16),
		style.Height(16),
		style.Radius(4.5),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.NoShrink(true),
		style.Background(kit.Tokens.ControlBg),
		style.BorderWidth(1.5),
		style.BorderColor(kit.Tokens.BorderStrong),
		style.GroupHover(style.BorderColor(kit.Tokens.Accent)),
		kit.PressTransition,
	)

	overrideCheckboxCheckedStyle = style.Of(
		style.Background(kit.Tokens.Accent),
		style.BorderColor(kit.Tokens.Accent),
		style.GroupHover(style.BorderColor(kit.Tokens.AccentHover)),
	)

	overrideFieldLabelStyle = style.Of(
		style.FontSize(12),
		style.FontWeight(style.Medium),
		style.TextColor(kit.Tokens.TextSecondary),
		style.SingleLine(true),
		style.NoWrap(true),
	)

	overrideOptionGroupLabelStyle = style.Of(
		style.FontSize(11.5),
		style.FontWeight(style.Medium),
		style.TextColor(kit.Tokens.TextMuted),
		style.SingleLine(true),
		style.NoShrink(true),
	)
)

func overrideScopeName(st app.State, id string) (string, string) {
	if id == "" {
		return overrideScopeAllLabel, ""
	}
	p := lookup(st, id)
	if p.ID == "" {
		return "", ""
	}
	duplicate := p.Name == overrideScopeAllLabel
	var position int
	for i, other := range st.Profiles {
		if other.ID == id {
			position = i + 1
		} else if other.Name == p.Name {
			duplicate = true
		}
	}
	if duplicate {
		return p.Name, fmt.Sprintf("#%d %s", position, strings.TrimPrefix(p.Gateway, "https://"))
	}
	return p.Name, ""
}

func (w *workspace) renderOverridePage() {
	c := ui.Current()
	pageCtx, cancelPage := context.WithCancel(w.ctx)
	ui.OnCleanup(cancelPage)

	copied := ui.NewSignal(false)
	var resetCopyTimer func()
	ui.OnCleanup(func() {
		if resetCopyTimer != nil {
			resetCopyTimer()
		}
	})

	overrideResult := ui.NewMemo(func() routing.OverrideResult {
		st := w.state.Get()

		settings := store.NormalizeSettings(w.service.Settings())
		storeProfiles := make([]store.Profile, len(st.Profiles))
		for i := range st.Profiles {
			storeProfiles[i] = st.Profiles[i].Profile
		}
		resolvedSocks := app.ResolveProfileSOCKSPorts(storeProfiles, settings.SOCKSPort)

		profiles := make([]routing.OverrideProfile, 0, len(st.Profiles))
		for i, p := range st.Profiles {
			socksPort := 0
			if i < len(resolvedSocks) {
				socksPort = resolvedSocks[i].Port
			}
			resources := make([]routing.Resource, 0, len(p.Resources)+len(p.SSHResources))
			resources = append(resources, p.Resources...)
			resources = append(resources, p.SSHResources...)
			profiles = append(profiles, routing.OverrideProfile{
				ID:           p.ID,
				Name:         p.Name,
				Gateway:      p.Gateway,
				Online:       p.Status == app.Online,
				Resources:    resources,
				Disabled:     p.Disabled,
				SOCKSEnabled: p.SOCKSEnabled,
				SOCKSPort:    socksPort,
			})
		}

		listenHost := settings.ListenAddress
		listenPort := settings.SOCKSPort
		if addr := w.socksAddr.Get(); addr != "" {
			if h, pStr, err := net.SplitHostPort(addr); err == nil {
				if h != "" {
					listenHost = h
				}
				if pNum, err := strconv.Atoi(pStr); err == nil && pNum > 0 {
					listenPort = pNum
				}
			}
		}

		return routing.GenerateOverride(profiles, routing.OverrideOptions{
			Format:          routing.OverrideFormat(w.overrideFormat.Get()),
			ProxyName:       w.overrideProxyName.Get(),
			ListenHost:      listenHost,
			ListenPort:      listenPort,
			ProfileID:       w.overrideScopeID.Get(),
			OnlyEnabled:     w.overrideOnlyEnabled.Get(),
			OnlyOnline:      w.overrideOnlyOnline.Get(),
			WholeZones:      w.overrideWholeZones.Get(),
			NoResolve:       w.overrideNoResolve.Get(),
			IncludeComments: w.overrideComments.Get(),
		})
	})

	codeLines := ui.NewMemoFunc(func() []overrideCodeLine {
		content := strings.TrimRight(overrideResult.Get().Content, "\n")
		if content == "" {
			return nil
		}
		raw := strings.Split(content, "\n")
		lines := make([]overrideCodeLine, len(raw))
		for i, line := range raw {
			trimmed := strings.TrimSpace(line)
			lines[i] = overrideCodeLine{
				LineNum:   i + 1,
				Text:      line,
				IsComment: strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//"),
			}
		}
		return lines
	}, slices.Equal)

	resolving := ui.NewSignal(false)
	var cancelTest context.CancelFunc
	resetTest := func() {
		if cancelTest != nil {
			cancelTest()
			cancelTest = nil
		}
		resolving.Set(false)
		w.overrideTestResult.Set(nil)
	}
	ui.Watch(w.overrideTestInput.Get, func(_, _ string) { resetTest() })
	runTest := func() {
		if pageCtx.Err() != nil {
			return
		}
		resetTest()
		res := w.service.TestRoute(w.overrideTestInput.Peek())
		if !res.CanResolve {
			w.overrideTestResult.Set(&res)
			return
		}
		ctx, cancel := context.WithCancel(pageCtx)
		cancelTest = cancel
		resolving.Set(true)
		go func() {
			resolved := w.service.ResolveRoute(ctx, res)
			c.Post(func() {
				if ctx.Err() != nil {
					return
				}
				cancel()
				cancelTest = nil
				resolving.Set(false)
				if w.overrideTestInput.Peek() == res.Input && w.service.RouteTestCurrent(res) {
					w.overrideTestResult.Set(&resolved)
				}
			})
		}()
	}

	isRuleSet := func() bool {
		return w.overrideFormat.Get() == string(routing.OverrideRuleSet)
	}

	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(0)).Children(func() {
		// Header + Unified Configuration Card.
		ui.Column().Style(
			style.Width(style.Fill),
			style.PaddingTop(14),
			style.PaddingX(24),
			style.PaddingBottom(8),
			style.Gap(8),
			style.NoShrink(true),
		).Children(func() {
			ui.Row().Style(
				style.Width(style.Fill),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(10),
				style.Wrap(true),
			).Children(func() {
				kit.Tabs(w.overrideFormat, func() []kit.TabItem {
					return overrideFormatTabs
				}, kit.WithKey("override-format-tabs"), kit.WithAriaLabel("覆写格式"))

				ui.Row().Style(style.Align(style.Center), style.Gap(10), style.NoShrink(true)).Children(func() {
					kit.Badge(func() string {
						return formatOverrideStatsBadge(overrideResult.Get())
					}, kit.ToneAccent, style.FontFeatures("tnum"))

					kit.Button(func() string {
						if copied.Get() {
							return "已复制"
						}
						return "复制覆写"
					},
						kit.WithVariant(kit.ButtonPrimary),
						kit.WithSize(kit.SizeMD),
						kit.WithDynamicIcon(func() *ui.SVG {
							if copied.Get() {
								return kit.IconCheck
							}
							return kit.IconCopy
						}),
						kit.WithKey("btn-copy-override"),
						kit.WithOnClick(func() {
							res := overrideResult.Peek()
							if res.Content == "" {
								return
							}
							c.Clipboard().SetText(res.Content)
							if resetCopyTimer != nil {
								resetCopyTimer()
							}
							copied.Set(true)
							resetCopyTimer = c.After(1500*time.Millisecond, func() {
								copied.Set(false)
							})
							kit.ToastSuccess(c, "已复制"+overrideFormatToastLabel(w.overrideFormat.Peek()))
						}),
					)
				})
			})

			kit.Card(func() {
				// Structured 2-column labeled inputs.
				ui.Row().Style(
					style.Width(style.Fill),
					style.Align(style.Start),
					style.Gap(12),
					style.Wrap(true),
				).Children(func() {
					ui.Column().Style(
						style.Grow(1),
						style.Basis(0),
						style.MinWidth(180),
						style.Gap(5),
						style.Reverse(true),
					).Children(func() {
						kit.SelectDynamic(w.overrideScopeID, func() []string {
							st := w.state.Get()
							opts := make([]string, 1, 1+len(st.Profiles)) // empty ID selects all profiles
							for _, p := range st.Profiles {
								opts = append(opts, p.ID)
							}
							return opts
						},
							kit.WithSelectFormat(func(id string) (string, string) {
								return overrideScopeName(w.state.Get(), id)
							}),
							kit.WithSelectSize(kit.SizeMD),
							kit.WithFullWidth(),
							kit.WithKey("select-override-scope"),
							kit.WithAriaLabel("接入点范围"),
						)
						ui.Row().Style(style.Height(18), style.Align(style.Center)).Children(func() {
							ui.Text("接入点范围").Style(overrideFieldLabelStyle)
						})
					})

					ui.Column().Style(
						style.Grow(1),
						style.Basis(0),
						style.MinWidth(180),
						style.Gap(5),
						style.Reverse(true),
					).Children(func() {
						kit.TextField(w.overrideProxyName,
							kit.WithPlaceholder("默认 nelan"),
							kit.WithKey("input-override-proxy-name"),
							kit.WithAriaLabel("代理节点名称"),
							kit.WithInputSize(kit.SizeMD),
							kit.WithFullWidth(),
							kit.WithDisabled(isRuleSet),
							kit.WithStyle(style.Disabled(style.Cursor(style.CursorDefault))),
						)
						ui.Row().Style(style.Height(18), style.Align(style.Center), style.Gap(4)).Children(func() {
							ui.Text("代理节点名称").Style(overrideFieldLabelStyle)
							ui.Show(isRuleSet, func() {
								ui.Text("（规则集不使用）").Style(
									style.FontSize(11.5),
									style.TextColor(kit.Tokens.TextMuted),
									style.SingleLine(true),
									style.NoWrap(true),
									style.NoShrink(true),
									kit.CollapseTransition,
									style.Enter(style.Collapse(true), style.Opacity(0)),
									style.Exit(style.Collapse(true), style.Opacity(0)),
								)
							})
						})
					})
				})

				ui.Divider()

				// Grouped options bar.
				ui.Row().Style(
					style.Width(style.Fill),
					style.Align(style.Center),
					style.Gap(16),
					style.Wrap(true),
				).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(12), style.NoShrink(true)).Children(func() {
						ui.Text("规则筛选").Style(overrideOptionGroupLabelStyle)
						renderOverrideCheckbox(w.overrideOnlyEnabled, "仅已启用", "toggle-override-enabled")
						renderOverrideCheckbox(w.overrideOnlyOnline, "仅在线", "toggle-override-online")
						renderOverrideCheckbox(w.overrideWholeZones, "整个域名后缀", "toggle-override-whole-zones")
					})

					ui.Row().Style(style.Align(style.Center), style.Gap(12), style.NoShrink(true)).Children(func() {
						ui.Text("输出格式").Style(overrideOptionGroupLabelStyle)
						renderOverrideCheckbox(w.overrideNoResolve, "no-resolve", "toggle-override-no-resolve")
						renderOverrideCheckbox(w.overrideComments, "分组注释", "toggle-override-comments")
					})
				})
			}, style.Padding(10, 14), style.Gap(8)).Key("override-config-card").Label("override-config-card")
		})

		// Live code preview card.
		ui.Box().Style(
			style.Width(style.Fill),
			style.Grow(1),
			style.MinHeight(160),
			style.PaddingX(24),
			style.PaddingBottom(8),
		).Children(func() {
			ui.Column().Style(
				style.Width(style.Fill),
				style.Height(style.Fill),
				style.Radius(12),
				style.Background(kit.Tokens.SubCardBg),
				style.BorderWidth(1),
				style.BorderColor(kit.Tokens.Border),
				style.Padding(0),
				style.Gap(0),
				style.Overflow(style.Clip),
			).Key("override-preview-card").Label("override-preview-card").Children(func() {
				ui.Row().Style(
					style.Width(style.Fill),
					style.Padding(6, 14),
					style.Align(style.Center),
					style.Justify(style.SpaceBetween),
					style.Gap(8),
					style.NoShrink(true),
				).Children(func() {
					ui.Text(func() string {
						if w.overrideWholeZones.Get() {
							return "同域公网网站也会转入 nelan，未匹配的请求将被拒绝"
						}
						return overrideFormatSubtitle(w.overrideFormat.Get())
					}).Style(kit.TextCaption, style.SingleLine(true))
					ui.Text(func() string {
						return fmt.Sprintf("%d 行", len(codeLines.Get()))
					}).Style(kit.TextCaption, style.FontFeatures("tnum"), style.SingleLine(true), style.NoShrink(true))
				})
				ui.Divider()

				ui.List(codeLines, func(l overrideCodeLine) int { return l.LineNum }, func(l overrideCodeLine, _ ui.ListRow) {
					textColor := kit.Tokens.TextPrimary
					if l.IsComment {
						textColor = kit.Tokens.TextMuted
					}
					ui.Row().Style(
						style.Width(style.Fill),
						style.Height(20),
						style.Align(style.Center),
						style.PaddingX(12),
						style.Gap(12),
					).Children(func() {
						ui.Text(strconv.Itoa(l.LineNum)).Style(
							style.Width(32),
							style.TextAlign(style.End),
							style.Font("monospace"),
							style.FontSize(11.5),
							style.FontFeatures("tnum"),
							style.TextColor(kit.Tokens.TextMuted),
							style.SingleLine(true),
							style.NoShrink(true),
						)
						ui.Text(l.Text).Style(
							style.Font("monospace"),
							style.FontSize(12),
							style.TextColor(textColor),
							style.SingleLine(true),
							style.Grow(1),
							style.MinWidth(0),
						)
					})
				}).
					RowHeight(20).
					RowStyle(style.Radius(0)).
					Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Padding(4, 0)).
					Key("override-preview-list").Label("覆写代码预览")
			})
		})

		// Compact inline Route Diagnostics & Saved Conflict Choices.
		ui.Box().Style(
			style.Width(style.Fill),
			style.PaddingX(24),
			style.PaddingBottom(12),
			style.NoShrink(true),
		).Children(func() {
			kit.Card(func() {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
						kit.TextField(w.overrideTestInput,
							kit.WithLeadingIcon(kit.IconSearch),
							kit.WithPlaceholder("路由测试，如 gitlab.example.com 或 10.20.0.10:22"),
							kit.WithKey("input-route-test"),
							kit.WithAriaLabel("路由测试目标"),
							kit.WithOnSubmit(runTest),
							kit.WithInputRef(&w.overrideSearchEl),
							kit.WithInputSize(kit.SizeMD),
							kit.WithFullWidth(),
						)
					})
					kit.Button("测试路由",
						kit.WithVariant(kit.ButtonSecondary),
						kit.WithSize(kit.SizeMD),
						kit.WithKey("btn-run-route-test"),
						kit.WithOnClick(runTest),
					)
				})

				ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.DynamicOn(w.overrideTestResult.Get, func(res *app.RouteTestResult) {
						if res == nil {
							ui.Text(func() string {
								if resolving.Get() {
									return "正在通过接入点解析内网域名…"
								}
								return "输入域名、URL 或 IP:端口，点击「测试路由」查看分流命中结果"
							}).Style(
								kit.TextCaption,
								style.SingleLine(true),
								style.NoWrap(true),
								style.Grow(1),
								style.MinWidth(0),
							)
							return
						}
						label, tone := routeVerdictBadge(res.Verdict)
						kit.StatusBadge(label, tone)
						ui.Text(formatRouteVerdictText(res)).Style(
							style.FontSize(12.5),
							style.TextColor(kit.Tokens.TextSecondary),
							style.SingleLine(true),
							style.NoWrap(true),
							style.Grow(1),
							style.MinWidth(0),
						)

						if res.Verdict == app.RouteDisabled && res.ProfileID != "" && res.AppID != "" {
							profileID := res.ProfileID
							appID := res.AppID
							kit.Button("立即启用",
								kit.WithVariant(kit.ButtonSoftAccent),
								kit.WithSize(kit.SizeSM),
								kit.WithKey("btn-route-enable-app"),
								kit.WithDisabled(w.busy),
								kit.WithOnClick(func() {
									w.run(func() error {
										return w.service.SetEnabled(profileID, appID, true)
									}, func() {
										kit.ToastSuccess(c, "已启用应用")
										runTest()
									})
								}),
							)
						}

						if res.Verdict == app.RouteConflict {
							target := res.Target
							ui.Row().Style(style.Align(style.Center), style.Gap(6), style.NoShrink(true)).Children(func() {
								for _, cand := range res.Candidates {
									if !cand.Online || cand.Disabled {
										continue
									}
									candID := cand.ProfileID
									candName := cand.ProfileName
									if candName == "" {
										candName = candID
									}
									kit.Button(candName,
										kit.WithVariant(kit.ButtonSoftAccent),
										kit.WithSize(kit.SizeSM),
										kit.WithKey("btn-route-choose-"+candID),
										kit.WithAriaLabel("固定归属到 "+candName),
										kit.WithDisabled(w.busy),
										kit.WithOnClick(func() {
											w.run(func() error {
												return w.service.SetChoice(target, candID)
											}, func() {
												kit.ToastSuccess(c, "已固定归属「"+candName+"」")
												runTest()
											})
										}),
									)
								}
							})
						}
					})
				})

				ui.Show(func() bool { return len(w.state.Get().Choices) > 0 }, func() {
					ui.Row().Style(
						style.Width(style.Fill),
						style.Align(style.Center),
						style.Gap(6),
						style.Wrap(true),
						style.NoShrink(true),
						kit.CollapseTransition,
						style.Enter(style.Collapse(true), style.Opacity(0)),
						style.Exit(style.Collapse(true), style.Opacity(0)),
					).Children(func() {
						ui.Text("已固定归属：").Style(kit.TextCaption, style.NoShrink(true))
						ui.For(func() []store.Choice {
							return w.state.Get().Choices
						}, func(ch store.Choice) store.Choice {
							return ch
						}, func(ch store.Choice) {
							choice := ch
							pillText := func() string {
								profileName := lookup(w.state.Get(), choice.ProfileID).Name
								if profileName == "" {
									profileName = choice.ProfileID
								}
								return fmt.Sprintf("%s → %s ×", choice.Target.Address(), profileName)
							}
							ui.ButtonBase().
								Label("移除路由归属 " + choice.Target.Address()).
								Key("choice-pill-" + choice.Target.Network + "-" + choice.Target.Address()).
								BaseStyle(choicePillStyle).
								OnClick(func() {
									w.run(func() error {
										return w.service.DeleteChoice(choice.Target)
									}, func() {
										kit.ToastInfo(c, "已移除归属「"+choice.Target.Address()+"」")
										if w.overrideTestResult.Peek() != nil {
											runTest()
										}
									})
								}).
								Children(func() {
									ui.Text(pillText).Style(style.SingleLine(true), style.NoWrap(true))
								})
						})
					})
				})
			}, style.Padding(10, 14), style.Gap(6)).Key("override-route-test-card").Label("override-route-test-card")
		})
	})
}

func renderOverrideCheckbox(sig *ui.Signal[bool], label, key string) {
	el := ui.CheckboxBase(sig).BaseStyle(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Gap(6),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
		style.Padding(2, 0),
		style.Disabled(style.Cursor(style.CursorDefault)),
	).Group().FocusRing(false)

	if label != "" {
		el.Label(label)
	}
	if key != "" {
		el.Key(key)
	}

	el.Children(func() {
		box := ui.Box().BaseStyle(overrideCheckboxBoxStyle).Style(
			style.When(sig, overrideCheckboxCheckedStyle),
		)
		focusVis := false
		box.DrawOver(func(p *ui.Painter, r ui.Rect) {
			if focusVis {
				p.FocusRing(r, 4.5)
			}
		})
		ui.Effect(func() {
			focusVis = el.FocusVisible()
			box.Repaint()
		})
		box.Children(func() {
			ui.Show(sig, func() {
				kit.Icon(kit.IconCheck, 11, kit.Tokens.AccentText).Style(
					kit.PressTransition,
					style.Enter(style.Opacity(0), style.Scale(0.85)),
					style.Exit(style.Opacity(0), style.Scale(0.85)),
				)
			})
		})
		ui.Text(label).Style(
			style.FontSize(12.5),
			style.FontWeight(style.Medium),
			style.TextColor(kit.Tokens.TextSecondary),
			style.When(sig, style.TextColor(kit.Tokens.TextPrimary)),
			style.SingleLine(true),
			style.NoWrap(true),
		)
	})
}

func formatOverrideStatsBadge(res routing.OverrideResult) string {
	if res.TotalRules == 0 {
		return "暂无规则"
	}
	parts := make([]string, 0, 3)
	if res.DomainCount > 0 {
		parts = append(parts, fmt.Sprintf("%d 域名", res.DomainCount))
	}
	if res.SuffixCount > 0 {
		parts = append(parts, fmt.Sprintf("%d 后缀", res.SuffixCount))
	}
	if res.CIDRCount > 0 {
		parts = append(parts, fmt.Sprintf("%d CIDR", res.CIDRCount))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("共 %d 条规则", res.TotalRules)
	}
	return strings.Join(parts, " · ")
}

func overrideFormatToastLabel(format string) string {
	switch routing.OverrideFormat(format) {
	case routing.OverrideJS:
		return " JS 覆写脚本"
	case routing.OverrideRuleSet:
		return " Rule-Provider 规则集"
	default:
		return " YAML 覆写配置"
	}
}

func overrideFormatSubtitle(format string) string {
	switch routing.OverrideFormat(format) {
	case routing.OverrideJS:
		return "Mihomo 覆写脚本 · main(config)"
	case routing.OverrideRuleSet:
		return "Mihomo Rule-Provider payload"
	default:
		return "Mihomo 覆写片段（含完整 proxies / rules）"
	}
}

func routeVerdictBadge(v app.RouteVerdict) (string, kit.StatusTone) {
	switch v {
	case app.RouteMatched:
		return "已命中", kit.ToneSuccess
	case app.RouteDisabled:
		return "应用已停用", kit.ToneWarning
	case app.RouteOffline:
		return "接入点离线", kit.ToneNeutral
	case app.RouteConflict:
		return "路由冲突", kit.ToneWarning
	case app.RouteUnmatched:
		return "未匹配", kit.ToneNeutral
	case app.RouteLookupFailed:
		return "解析失败", kit.ToneWarning
	default:
		return "输入无效", kit.ToneDanger
	}
}

func formatRouteVerdictText(res *app.RouteTestResult) string {
	if res.Verdict == app.RouteMatched {
		parts := make([]string, 0, 4)
		if res.ResolvedIP != "" {
			parts = append(parts, "内网 IP "+res.ResolvedIP)
		}
		if res.ProfileName != "" {
			parts = append(parts, res.ProfileName)
		}
		if res.AppName != "" {
			parts = append(parts, res.AppName)
		} else if res.AppID != "" {
			parts = append(parts, res.AppID)
		}
		if res.RuleSummary != "" {
			parts = append(parts, res.RuleSummary)
		}
		if len(parts) > 0 {
			return strings.Join(parts, " · ")
		}
	}
	return res.Message
}
