package workspace

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/app"
	"nelan/internal/store"
	"nelan/internal/ui/kit"
	"nelan/internal/vpn"
)

func (w *workspace) renderProfileModal() {
	saving := ui.NewSignal(false)
	kit.ModalFor(w.form, 500, func(draft *profileModalState, panel ui.Element) {
		c := ui.Current()
		modalAlive := true
		ui.OnCleanup(func() { modalAlive = false })

		profile := draft.Profile
		var hasSavedPW, hasSavedSPA, hasSavedSSHPW bool
		var pwErr, spaErr, sshPWErr error
		if !draft.IsNew {
			hasSavedPW, pwErr = w.service.PasswordAvailable(profile.ID)
			var value string
			value, spaErr = w.service.ReadSavedSPA(profile.ID)
			hasSavedSPA = value != ""
			hasSavedSSHPW, sshPWErr = w.service.SSHJumpPasswordAvailable(profile.ID)
		}

		name := ui.NewSignal(profile.Name)
		protocolLabel := ui.NewSignal(protocolLabelFor(profile.NormalizedProtocol()))
		gateway := ui.NewSignal(profile.Gateway)
		auth := newProfileAuth(draft)
		username := ui.NewSignal(profile.Username)
		password := ui.NewSignal("")
		spa := ui.NewSignal("")
		clearSPA := ui.NewSignal(false)
		phone := ui.NewSignal(profile.Phone)
		hid := ui.NewSignal(profile.HID)
		hidMAC := ui.NewSignal(profile.HIDMAC)
		hidHostname := ui.NewSignal(profile.HIDHostname)
		hidRegister := ui.NewSignal(profile.HIDRegister)
		hidExpanded := ui.NewSignal(profile.HID != "" || profile.HIDMAC != "" || profile.HIDHostname != "" || profile.HIDRegister)
		defaultHIDMAC, defaultHIDHost := vpn.DetectLocalHIDDefaults()
		hidMACPlaceholder := "AA-BB-CC-DD-EE-FF"
		if defaultHIDMAC != "" {
			hidMACPlaceholder = "默认 " + defaultHIDMAC
		}
		hidHostPlaceholder := "留空使用本机名"
		if defaultHIDHost != "" {
			hidHostPlaceholder = "默认 " + defaultHIDHost
		}
		autoLogin := ui.NewSignal(profile.AutoLogin)
		tcpCompat := ui.NewSignal(profile.TCPCompat)
		remember := ui.NewSignal(profile.Remember)
		socksEnabled := ui.NewSignal(profile.SOCKSEnabled)
		initialPort := profile.SOCKSPort
		if initialPort <= 0 {
			initialPort = w.service.ProfileSOCKSPortSuggestion(profile.ID)
		}
		if initialPort <= 0 {
			initialPort = app.DefaultProfileSOCKSPort
		}
		socksPort := ui.NewSignal(strconv.Itoa(initialPort))
		sshJump := profile.SSHJump
		sshExpanded := ui.NewSignal(sshJump.Enabled || sshJump.Host != "" || len(sshJump.Targets) > 0)
		sshEnabled := ui.NewSignal(sshJump.Enabled)
		sshHost := ui.NewSignal(sshJump.Host)
		initialSSHPort := sshJump.Port
		if initialSSHPort <= 0 {
			initialSSHPort = 22
		}
		sshPort := ui.NewSignal(strconv.Itoa(initialSSHPort))
		sshUsername := ui.NewSignal(sshJump.Username)
		sshPassword := ui.NewSignal("")
		sshClearPassword := ui.NewSignal(false)
		sshKeyPath := ui.NewSignal(sshJump.KeyPath)
		sshHostKey := ui.NewSignal(sshJump.HostKey)
		sshTargets := ui.NewSignal(strings.Join(sshJump.Targets, ", "))

		isEasyConnect := func() bool {
			return protocolIDFor(protocolLabel.Get()) == store.ProtocolEasyConnect
		}

		detecting := ui.NewSignal(false)
		var detectCancel context.CancelFunc
		var detectID uint64
		gatewayEdited := false
		stopDetection := func() {
			detectID++
			if detectCancel != nil {
				detectCancel()
				detectCancel = nil
			}
		}
		ui.OnCleanup(stopDetection)
		resetDetection := func() {
			stopDetection()
			detecting.Set(false)
			auth.reset()
		}
		var vaultProblem string
		if pwErr != nil {
			vaultProblem = pwErr.Error()
		}
		if sshPWErr != nil {
			vaultProblem = sshPWErr.Error()
		}
		errMsg := ui.NewSignal(vaultProblem)

		pwPlaceholder := "输入密码（安全存储）"
		if hasSavedPW {
			pwPlaceholder = "登录身份不变可留空"
		}
		sshPasswordPlaceholder := "输入 SSH 密码或私钥口令"
		if hasSavedSSHPW {
			sshPasswordPlaceholder = "已保存，留空保留"
		}
		// A saved security code belongs to the gateway that stored it. Editing
		// the address can trigger automatic discovery before the profile is saved.
		savedSPAApplies := func() bool {
			return hasSavedSPA && vpn.SameGatewayAddress(gateway.Get(), profile.Gateway)
		}
		spaPlaceholder := func() string {
			if spaErr != nil && vpn.SameGatewayAddress(gateway.Get(), profile.Gateway) {
				return "无法读取安全码"
			}
			if savedSPAApplies() && !clearSPA.Get() {
				return "已保存，留空保留"
			}
			return "服务隐身（可选）"
		}
		spaEdited := func() {
			stopDetection()
			detecting.Set(false)
			gatewayEdited = true
			auth.clearDiscovery()
		}

		runDetect := func() {
			if detecting.Peek() || saving.Peek() || w.form.Peek() != draft || protocolIDFor(protocolLabel.Peek()) != store.ProtocolATrust {
				return
			}
			gatewayEdited = false
			gw := strings.TrimSpace(gateway.Peek())
			if gw == "" {
				auth.problem.Set("请先输入网关地址再执行检测")
				return
			}
			auth.problem.Set("")
			detecting.Set(true)
			stopDetection()
			id := detectID
			selection := auth.selection()
			detectCtx, cancel := context.WithTimeout(w.ctx, 20*time.Second)
			detectCancel = cancel
			spaCode := strings.TrimSpace(spa.Peek())
			useSaved := spaCode == "" && !clearSPA.Peek() && !draft.IsNew && vpn.SameGatewayAddress(gw, profile.Gateway)
			go func() {
				defer cancel()
				var config vpn.GatewayAuth
				var err error
				if useSaved {
					spaCode, err = w.service.ReadSavedSPA(profile.ID)
				}
				if err == nil {
					config, err = w.service.DetectGatewayWithSPA(detectCtx, gw, spaCode)
				}
				c.Post(func() {
					if !modalAlive || id != detectID || w.ctx.Err() != nil || w.form.Peek() != draft {
						return
					}
					detectCancel = nil
					detecting.Set(false)
					// A slow probe must not overwrite edits made while it ran.
					if auth.selection() != selection {
						return
					}
					if err != nil {
						auth.offline(err)
						return
					}
					auth.apply(config)
				})
			}()
		}

		submitSave := func() {
			if saving.Peek() || auth.unavailable() {
				return
			}
			errMsg.Set("")
			proto := protocolIDFor(protocolLabel.Peek())
			socksOn := socksEnabled.Peek()
			rawPort := strings.TrimSpace(socksPort.Peek())
			if rawPort == "" {
				errMsg.Set("请输入独立 SOCKS5 端口")
				return
			}
			dedicatedPort, parseErr := strconv.Atoi(rawPort)
			if parseErr != nil || dedicatedPort < 1 || dedicatedPort > 65535 {
				errMsg.Set("独立 SOCKS5 端口必须是 1 到 65535 之间的整数")
				return
			}
			rawSSHPort := strings.TrimSpace(sshPort.Peek())
			if rawSSHPort == "" {
				rawSSHPort = "22"
			}
			sshPortNum, parseErr := strconv.Atoi(rawSSHPort)
			if parseErr != nil || sshPortNum < 1 || sshPortNum > 65535 {
				errMsg.Set("SSH 跳板端口必须是 1 到 65535 之间的整数")
				return
			}
			var sshTargetList []string
			if rawTargets := strings.TrimSpace(sshTargets.Peek()); rawTargets != "" {
				sshTargetList = []string{rawTargets}
			}
			next := store.Profile{
				ID:          profile.ID,
				Name:        name.Peek(),
				Protocol:    proto,
				Gateway:     gateway.Peek(),
				Method:      methodIDFor(auth.methodLabel.Peek()),
				Username:    username.Peek(),
				Domain:      strings.TrimSpace(auth.domain.Peek()),
				Phone:       phone.Peek(),
				HID:         hid.Peek(),
				HIDMAC:      hidMAC.Peek(),
				HIDHostname: hidHostname.Peek(),
				HIDRegister: hidRegister.Peek(),
				Remember:    remember.Peek(),
				TCPCompat:   proto == store.ProtocolATrust && tcpCompat.Peek(),
				AutoLogin:   autoLogin.Peek(),
				SSHJump: store.SSHJump{
					Enabled:  sshEnabled.Peek(),
					Host:     strings.TrimSpace(sshHost.Peek()),
					Port:     sshPortNum,
					Username: strings.TrimSpace(sshUsername.Peek()),
					KeyPath:  strings.TrimSpace(sshKeyPath.Peek()),
					HostKey:  strings.TrimSpace(sshHostKey.Peek()),
					Targets:  sshTargetList,
				},
				SOCKSEnabled: socksOn,
				SOCKSPort:    dedicatedPort,
			}
			pw := password.Peek()
			sshPW := sshPassword.Peek()
			clearSSHPW := sshClearPassword.Peek()
			// Discovery shows the current default. Re-detecting an existing
			// automatic profile must not turn it into a different identity.
			if !draft.IsNew && profile.Domain == "" && next.Method == profile.Method &&
				vpn.SameGatewayAddress(profile.Gateway, next.Gateway) && auth.domainMode.Peek() == automaticDomain {
				next.Domain = ""
			}
			if proto == store.ProtocolEasyConnect {
				next.Method = "auth/psw"
				next.Domain = ""
				next.Phone = ""
				next.GatewayAuth = nil
			} else {
				next.HID = ""
				next.HIDMAC = ""
				next.HIDHostname = ""
				next.HIDRegister = false
				next.GatewayAuth = auth.snapshot()
			}
			stopDetection()
			detecting.Set(false)
			saving.Set(true)
			spaCode, removeSPA := spa.Peek(), clearSPA.Peek()
			go func() {
				err := w.service.SaveProfileWithOptions(next, app.ProfileCredentialUpdate{
					Password:             pw,
					SPACode:              spaCode,
					ClearSPA:             removeSPA,
					SSHJumpPassword:      sshPW,
					ClearSSHJumpPassword: clearSSHPW,
				})
				c.Post(func() {
					if !modalAlive || w.ctx.Err() != nil {
						return
					}
					saving.Set(false)
					if err != nil {
						errMsg.Set(err.Error())
						return
					}
					w.form.Set(nil)
					if w.appsTabID.Peek() == "" {
						w.appsTabID.Set(next.ID)
					}
					if applyErr := w.applySOCKSSettings(w.service.Settings()); applyErr != nil {
						kit.ToastWarning(c, "接入点已保存，但独立 SOCKS5 监听失败："+applyErr.Error())
					} else {
						kit.ToastSuccess(c, "接入点已保存")
					}
				})
			}()
		}

		title := "添加接入点"
		if !draft.IsNew {
			title = "编辑接入点"
		}

		panel.Key("modal-profile").Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.NoShrink(true), style.PaddingRight(16)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
					kit.Icon(kit.IconServer, 18, kit.Tokens.AccentFg)
					ui.Text(title).Style(kit.TextTitle)
				})
				kit.IconButton(kit.IconClose, "关闭",
					kit.WithSize(kit.SizeSM),
					kit.WithDisabled(saving),
					kit.WithOnClick(func() { w.form.Set(nil) }),
				)
			})

			ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(10), style.PaddingRight(16), style.PaddingBottom(4)).Children(func() {
					// Name + Protocol row
					ui.Row().Style(style.Width(style.Fill), style.Align(style.End), style.Gap(10)).Children(func() {
						ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
							kit.TextField(name,
								kit.WithLabel("名称"),
								kit.WithPlaceholder("例如：办公网 / 校园网"),
								kit.WithKey("field-profile-name"),
								kit.WithFullWidth(),
							)
						})
						ui.Column().Style(style.Width(148), style.NoShrink(true), style.Gap(6)).Children(func() {
							ui.Text("协议类型").Style(
								style.FontSize(12.5),
								style.FontWeight(style.Medium),
								style.TextColor(kit.Tokens.TextSecondary),
							)
							kit.Select(protocolLabel, profileProtocolLabels,
								kit.WithKey("field-profile-protocol"),
								kit.WithAriaLabel("协议类型"),
								kit.WithSelectWidth(148),
								kit.WithFullWidth(),
							).OnChange(resetDetection)
						})
					})

					// Detect once the user leaves the gateway row, or explicitly on Enter/click.
					ui.Row().Style(style.Width(style.Fill), style.Align(style.End), style.Gap(8)).OnFocusLeave(func() {
						if gatewayEdited && strings.TrimSpace(gateway.Peek()) != "" {
							runDetect()
						}
					}).Children(func() {
						ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
							var input ui.Element
							previousGateway := gateway.Peek()
							kit.TextField(gateway,
								kit.WithLabel("网关地址"),
								kit.WithPlaceholder("vpn.example.com"),
								kit.WithKey("field-profile-gateway"),
								kit.WithInputRef(&input),
								kit.WithOnSubmit(runDetect),
								kit.WithFullWidth(),
							)
							input.OnChange(func() {
								before := previousGateway
								previousGateway = gateway.Peek()
								if vpn.SameGatewayAddress(before, previousGateway) {
									return
								}
								gatewayEdited = true
								clearSPA.Set(false)
								resetDetection()
							})
						})
						ui.Show(func() bool { return !isEasyConnect() }, func() {
							ui.Box().Style(style.Width(148), style.NoShrink(true)).Children(func() {
								var input ui.Element
								kit.TextField(spa,
									kit.WithLabel("安全码（SPA）"),
									kit.WithPlaceholder(spaPlaceholder),
									kit.WithKey("field-profile-spa"),
									kit.WithPassword(true),
									kit.WithDisabled(clearSPA),
									kit.WithInputRef(&input),
									kit.WithOnSubmit(runDetect),
									kit.WithFullWidth(),
								)
								input.OnChange(spaEdited)
							})
							kit.Button(func() string {
								if detecting.Get() {
									return "检测中"
								}
								return "检测"
							},
								kit.WithVariant(kit.ButtonSecondary),
								kit.WithSize(kit.SizeMD),
								kit.WithIcon(kit.IconSearch),
								kit.WithLoading(detecting),
								kit.WithKey("btn-detect-gateway"),
								kit.WithDisabled(detecting),
								kit.WithOnClick(runDetect),
							)
						})
					})

					ui.Show(isEasyConnect, func() {
						ui.Column().Style(
							style.Width(style.Fill),
							style.Gap(10),
							style.NoShrink(true),
							kit.CollapseTransition,
							style.Enter(style.Collapse(true), style.Opacity(0)),
							style.Exit(style.Collapse(true), style.Opacity(0)),
						).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.NoShrink(true)).Children(func() {
								ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
									kit.TextField(username,
										kit.WithLabel("账号"),
										kit.WithPlaceholder("输入登录账号"),
										kit.WithKey("field-profile-username"),
										kit.WithFullWidth(),
									)
								})
								ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
									kit.TextField(password,
										kit.WithLabel("密码"),
										kit.WithPassword(true),
										kit.WithPlaceholder(pwPlaceholder),
										kit.WithKey("field-profile-password"),
										kit.WithFullWidth(),
									)
								})
							})
							ui.Column().Style(
								style.Width(style.Fill),
								style.Gap(8),
								style.NoShrink(true),
								style.Padding(8, 10),
								style.Radius(8),
								style.Background(kit.Tokens.SubCardBg),
								style.BorderWidth(1),
								style.BorderColor(kit.Tokens.Border),
							).Children(func() {
								ui.Row().
									Key("toggle-profile-hid").
									Label("硬件认证（auth/hid）").
									Role(ui.RoleButton).
									Style(
										style.Width(style.Fill),
										style.Align(style.Center),
										style.Justify(style.SpaceBetween),
										style.Cursor(style.CursorPointer),
									).
									OnClick(func() {
										hidExpanded.Set(!hidExpanded.Peek())
									}).
									Children(func() {
										ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
											ui.Text("硬件认证（auth/hid）").Style(
												style.FontSize(12.5),
												style.FontWeight(style.Medium),
												style.TextColor(kit.Tokens.TextSecondary),
											)
											ui.Text(func() string {
												custom := strings.TrimSpace(hid.Get()) != "" || strings.TrimSpace(hidMAC.Get()) != "" || strings.TrimSpace(hidHostname.Get()) != ""
												autoReg := hidRegister.Get()
												switch {
												case custom && autoReg:
													return "已自定义 · 自动申请"
												case custom:
													return "已自定义"
												case autoReg:
													return "自动获取本机 · 自动申请"
												default:
													return "自动获取本机"
												}
											}).Style(kit.TextCaption)
										})
										kit.Icon(kit.IconChevronDown, 14, kit.Tokens.TextMuted).Style(
											thanksChevronRotateTransition,
											style.When(hidExpanded, style.Rotate(180)),
										)
									})

								ui.Show(hidExpanded, func() {
									ui.Column().Style(
										style.Width(style.Fill),
										style.Gap(8),
										style.PaddingTop(2),
										style.NoShrink(true),
										kit.CollapseTransition,
										style.Enter(style.Collapse(true), style.Opacity(0)),
										style.Exit(style.Collapse(true), style.Opacity(0)),
									).Children(func() {
										ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.NoShrink(true)).Children(func() {
											ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
												kit.TextField(hidMAC,
													kit.WithLabel("设备 MAC"),
													kit.WithPlaceholder(hidMACPlaceholder),
													kit.WithKey("field-profile-hid-mac"),
													kit.WithFullWidth(),
												)
											})
											ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
												kit.TextField(hidHostname,
													kit.WithLabel("设备主机名"),
													kit.WithPlaceholder(hidHostPlaceholder),
													kit.WithKey("field-profile-hid-hostname"),
													kit.WithFullWidth(),
												)
											})
										})
										kit.TextField(hid,
											kit.WithLabel("硬件特征码（可选）"),
											kit.WithPlaceholder("留空则根据 MAC 自动计算"),
											kit.WithKey("field-profile-hid"),
											kit.WithFullWidth(),
										)
										kit.Checkbox(hidRegister, "未绑定时自动提交绑定申请（需管理员审批）", "field-profile-hid-register")
										ui.Text("留空时自动读取本机网卡 MAC 与主机名并计算特征码；已有绑定设备可直接填入官方客户端显示的硬件特征码。").Style(kit.TextCaption)
									})
								})
							})
						})
					})

					ui.Show(func() bool { return !isEasyConnect() }, func() {
						ui.Column().Style(style.Width(style.Fill), style.Gap(10), style.NoShrink(true)).Children(func() {
							auth.render()

							// Method-specific credentials
							ui.Show(func() bool { return auth.methodLabel.Get() == loginMethodLabels[0] }, func() {
								ui.Row().Style(
									style.Width(style.Fill),
									style.Gap(10),
									style.NoShrink(true),
									kit.CollapseTransition,
									style.Enter(style.Collapse(true), style.Opacity(0)),
									style.Exit(style.Collapse(true), style.Opacity(0)),
								).Children(func() {
									ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
										kit.TextField(username,
											kit.WithLabel("账号"),
											kit.WithPlaceholder("输入登录账号"),
											kit.WithKey("field-profile-username"),
											kit.WithFullWidth(),
										)
									})
									ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
										kit.TextField(password,
											kit.WithLabel("密码"),
											kit.WithPassword(true),
											kit.WithPlaceholder(pwPlaceholder),
											kit.WithKey("field-profile-password"),
											kit.WithFullWidth(),
										)
									})
								})
							})

							ui.Show(func() bool { return auth.methodLabel.Get() == loginMethodLabels[1] }, func() {
								kit.TextField(phone,
									kit.WithLabel("手机号"),
									kit.WithPlaceholder("大陆手机号自动补 86-，其他号码请带区号"),
									kit.WithKey("field-profile-phone"),
									kit.WithFullWidth(),
								).Style(
									style.NoShrink(true),
									kit.CollapseTransition,
									style.Enter(style.Collapse(true), style.Opacity(0)),
									style.Exit(style.Collapse(true), style.Opacity(0)),
								)
							})
						})
					})

					ui.Column().Style(
						style.Width(style.Fill),
						style.Gap(8),
						style.NoShrink(true),
						style.Padding(8, 10),
						style.Radius(8),
						style.Background(kit.Tokens.SubCardBg),
						style.BorderWidth(1),
						style.BorderColor(kit.Tokens.Border),
					).Children(func() {
						ui.Row().
							Key("toggle-profile-ssh-jump").
							Label("SSH 跳板").
							Role(ui.RoleButton).
							Style(
								style.Width(style.Fill),
								style.Align(style.Center),
								style.Justify(style.SpaceBetween),
								style.Cursor(style.CursorPointer),
							).
							OnClick(func() {
								sshExpanded.Set(!sshExpanded.Peek())
							}).
							Children(func() {
								ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
									ui.Text("SSH 跳板（出站）").Style(
										style.FontSize(12.5),
										style.FontWeight(style.Medium),
										style.TextColor(kit.Tokens.TextSecondary),
									)
									ui.Text(func() string {
										if !sshEnabled.Get() {
											return "未启用"
										}
										host := strings.TrimSpace(sshHost.Get())
										if host == "" {
											return "已启用"
										}
										return "已启用 · " + host
									}).Style(kit.TextCaption)
								})
								kit.Icon(kit.IconChevronDown, 14, kit.Tokens.TextMuted).Style(
									thanksChevronRotateTransition,
									style.When(sshExpanded, style.Rotate(180)),
								)
							})

						ui.Show(sshExpanded, func() {
							ui.Column().Style(
								style.Width(style.Fill),
								style.Gap(8),
								style.PaddingTop(2),
								style.NoShrink(true),
								kit.CollapseTransition,
								style.Enter(style.Collapse(true), style.Opacity(0)),
								style.Exit(style.Collapse(true), style.Opacity(0)),
							).Children(func() {
								kit.Checkbox(sshEnabled, "启用 SSH 跳板（SSH 主机需在当前接入点资源范围内）", "field-profile-ssh-enabled")
								ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.NoShrink(true)).Children(func() {
									ui.Box().Style(style.Grow(2), style.Basis(0), style.MinWidth(0)).Children(func() {
										kit.TextField(sshHost,
											kit.WithLabel("SSH 主机"),
											kit.WithPlaceholder("192.168.1.123"),
											kit.WithKey("field-profile-ssh-host"),
											kit.WithFullWidth(),
										)
									})
									ui.Box().Style(style.Width(84), style.NoShrink(true)).Children(func() {
										kit.TextField(sshPort,
											kit.WithLabel("端口"),
											kit.WithPlaceholder("22"),
											kit.WithKey("field-profile-ssh-port"),
											kit.WithFullWidth(),
										)
									})
									ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
										kit.TextField(sshUsername,
											kit.WithLabel("用户名"),
											kit.WithPlaceholder("root"),
											kit.WithKey("field-profile-ssh-username"),
											kit.WithFullWidth(),
										)
									})
								})
								ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.NoShrink(true)).Children(func() {
									ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
										kit.TextField(sshPassword,
											kit.WithLabel("密码 / 私钥口令"),
											kit.WithPassword(true),
											kit.WithPlaceholder(sshPasswordPlaceholder),
											kit.WithKey("field-profile-ssh-password"),
											kit.WithFullWidth(),
										)
									})
									ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
										kit.TextField(sshKeyPath,
											kit.WithLabel("私钥文件（可选）"),
											kit.WithPlaceholder("~/.ssh/id_ed25519"),
											kit.WithKey("field-profile-ssh-key-path"),
											kit.WithFullWidth(),
										)
									})
								})
								ui.Show(func() bool { return hasSavedSSHPW }, func() {
									kit.Checkbox(sshClearPassword, "清除已保存的 SSH 密码", "field-profile-ssh-clear-password").OnChange(func() {
										if sshClearPassword.Peek() {
											sshPassword.Set("")
										}
									})
								})
								ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.NoShrink(true)).Children(func() {
									ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() {
										kit.TextField(sshTargets,
											kit.WithLabel("允许的目标"),
											kit.WithPlaceholder("192.168.1.123:6379, 192.168.1.0/24"),
											kit.WithKey("field-profile-ssh-targets"),
											kit.WithFullWidth(),
										)
									})
									ui.Box().Style(style.Width(200), style.NoShrink(true)).Children(func() {
										kit.TextField(sshHostKey,
											kit.WithLabel("主机指纹（可选）"),
											kit.WithPlaceholder("SHA256:..."),
											kit.WithKey("field-profile-ssh-host-key"),
											kit.WithFullWidth(),
										)
									})
								})
								ui.Text("先通过当前接入点连接 SSH 主机，再由 SSH 主机访问目标。目标可填 IP、CIDR 或域名，可用 :端口 限制端口，多个用逗号分隔。").Style(kit.TextCaption)
							})
						})
					})

					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(18), style.Wrap(true), style.PaddingTop(2)).Children(func() {
						kit.Checkbox(autoLogin, "应用启动时自动登录", "field-profile-autologin")
						kit.Checkbox(remember, "记住登录信息", "field-profile-remember")
						kit.Checkbox(socksEnabled, "启用独立 SOCKS5 端口", "field-profile-socks-enabled")
						ui.Show(func() bool { return !isEasyConnect() && savedSPAApplies() }, func() {
							kit.Checkbox(clearSPA, "清除已保存的安全码", "field-profile-spa-clear").OnChange(func() {
								if clearSPA.Peek() {
									spa.Set("")
								}
								spaEdited()
							})
						})
					})
					ui.Show(func() bool {
						return autoLogin.Get() && !remember.Get() && (isEasyConnect() || auth.methodLabel.Get() == loginMethodLabels[0])
					}, func() {
						ui.Text("启动时使用密码登录需勾选“记住登录信息”，否则密码只供本次登录使用。").Style(kit.TextCaption, style.TextColor(kit.Tokens.Warning))
					})

					ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
						ui.Text("独立 SOCKS5 端口").Style(
							style.FontSize(12.5),
							style.FontWeight(style.Medium),
							style.TextColor(kit.Tokens.TextSecondary),
						)
						kit.TextField(socksPort,
							kit.WithPlaceholder("端口"),
							kit.WithKey("field-profile-socks-port"),
							kit.WithAriaLabel("独立 SOCKS5 端口"),
							kit.WithDisabled(func() bool { return !socksEnabled.Get() }),
							kit.WithFullWidth(),
						)
					})
					ui.Show(func() bool { return !isEasyConnect() }, func() {
						ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
							kit.Checkbox(tcpCompat, "TCP 隧道兼容模式", "field-profile-tcp-compat")
							ui.Text("对优先使用 L3 的资源尝试 TCP 隧道。需要网关支持，重新连接后生效。").Style(kit.TextCaption)
						})
					})
				})
			})

			ui.Show(func() bool { return errMsg.Get() != "" }, func() {
				ui.Text(errMsg).Style(
					kit.TextCaption,
					style.TextColor(kit.Tokens.Danger),
					style.NoShrink(true),
					style.PaddingRight(16),
					kit.CollapseTransition,
					style.Enter(style.Collapse(true), style.Opacity(0)),
					style.Exit(style.Collapse(true), style.Opacity(0)),
				)
			})

			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.NoShrink(true), style.PaddingRight(16)).Children(func() {
				if !draft.IsNew {
					isProfileActive := func() bool {
						p := lookup(w.state.Get(), profile.ID)
						return p.ID != "" && p.Status != app.Offline
					}
					ui.Row().Style(style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
						kit.Button("删除接入点",
							kit.WithVariant(kit.ButtonDangerOutline),
							kit.WithSize(kit.SizeMD),
							kit.WithIcon(kit.IconTrash),
							kit.WithKey("btn-delete-profile-in-modal"),
							kit.WithDisabled(func() bool {
								return saving.Get() || w.busy.Get() || isProfileActive()
							}),
							kit.WithOnClick(func() {
								cur := lookup(w.state.Peek(), profile.ID)
								if cur.ID != "" && cur.Status != app.Offline {
									return
								}
								target := profile
								if cur.ID != "" {
									target = cur.Profile
								}
								w.form.Set(nil)
								w.deleteTarget.Set(&target)
							}),
						)
						ui.Show(func() bool {
							m := profile.Method
							if m == "" {
								m = "auth/psw"
							}
							return !isProfileActive() && (isEasyConnect() || m == "auth/psw")
						}, func() {
							kit.Button("修改密码",
								kit.WithVariant(kit.ButtonSecondary),
								kit.WithSize(kit.SizeMD),
								kit.WithKey("btn-open-change-password"),
								kit.WithDisabled(saving),
								kit.WithOnClick(func() {
									if isProfileActive() {
										return
									}
									id := profile.ID
									w.form.Set(nil)
									w.changePasswordTarget.Set(id)
								}),
							)
						})
						ui.Show(isProfileActive, func() {
							ui.Text("断开后可删除").Style(kit.TextCaption)
						})
					})
				} else {
					ui.Box()
				}

				ui.Row().Style(style.Align(style.Center), style.Gap(8), style.NoShrink(true)).Children(func() {
					kit.Button("取消",
						kit.WithVariant(kit.ButtonSecondary),
						kit.WithSize(kit.SizeMD),
						kit.WithKey("btn-cancel-profile"),
						kit.WithDisabled(saving),
						kit.WithOnClick(func() { w.form.Set(nil) }),
					)
					kit.Button("保存接入点",
						kit.WithVariant(kit.ButtonPrimary),
						kit.WithSize(kit.SizeMD),
						kit.WithLoading(saving),
						kit.WithKey("btn-save-profile"),
						kit.WithDisabled(func() bool { return saving.Get() || auth.unavailable() }),
						kit.WithOnClick(submitSave),
					)
				})
			})
		})
	}, kit.WithModalLocked(saving), kit.WithModalTitle("接入点设置"), kit.WithModalStyle(style.Padding(20, 4, 20, 20), style.Gap(12)))
}

func (w *workspace) renderDeleteProfileModal() {
	kit.ModalFor(w.deleteTarget, 390, func(target *store.Profile, panel ui.Element) {
		c := ui.Current()
		panel.Key("modal-delete-profile").Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				kit.Icon(kit.IconTrash, 18, kit.Tokens.Danger)
				ui.Text("删除接入点？").Style(kit.TextTitle)
			})
			ui.Text("将移除「" + target.Name + "」的配置与已保存的凭据，此操作不可撤销。").Style(kit.TextMuted)
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
				kit.Button("取消",
					kit.WithVariant(kit.ButtonSecondary),
					kit.WithSize(kit.SizeMD),
					kit.WithKey("btn-delete-cancel"),
					kit.WithDisabled(w.busy),
					kit.WithOnClick(func() { w.deleteTarget.Set(nil) }),
				)
				kit.Button("确认删除",
					kit.WithVariant(kit.ButtonDanger),
					kit.WithSize(kit.SizeMD),
					kit.WithKey("btn-delete-confirm"),
					kit.WithDisabled(w.busy),
					kit.WithOnClick(func() {
						id := target.ID
						w.deleteTarget.Set(nil)
						w.run(func() error { return w.service.DeleteProfile(id) }, func() {
							if applyErr := w.applySOCKSSettings(w.service.Settings()); applyErr != nil {
								kit.ToastWarning(c, "已删除接入点，但独立 SOCKS5 监听更新失败："+applyErr.Error())
							} else {
								kit.ToastInfo(c, "已删除接入点")
							}
						})
					}),
				)
			})
		})
	}, kit.WithModalTitle("删除接入点"))
}

func (w *workspace) renderLoginPasswordModal() {
	kit.ModalFor(w.loginPasswordTarget, 390, func(profileID string, panel ui.Element) {
		p := lookup(w.state.Peek(), profileID)
		pw := ui.NewSignal("")
		remember := ui.NewSignal(p.Remember)
		errMsg := ui.NewSignal("")

		submit := func() {
			val := pw.Peek()
			if val == "" {
				errMsg.Set("请输入登录密码")
				return
			}
			save := remember.Peek()
			w.loginPasswordTarget.Set("")
			w.run(func() error {
				if save != p.Remember {
					prof := p.Profile
					prof.Remember = save
					if err := w.service.SaveProfile(prof); err != nil {
						return err
					}
				}
				return w.service.Connect(profileID, val)
			}, nil)
		}

		panel.Key("modal-login-password").Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				kit.Icon(kit.IconKey, 18, kit.Tokens.AccentFg)
				ui.Text("输入登录密码").Style(kit.TextTitle)
			})
			ui.Text("接入点「" + p.Name + "」没有可用的已保存密码，请输入密码以继续登录。").Style(kit.TextMuted)

			kit.TextField(pw,
				kit.WithLabel("密码"),
				kit.WithPassword(true),
				kit.WithPlaceholder("输入登录密码"),
				kit.WithKey("field-login-password"),
				kit.WithFullWidth(),
				kit.WithOnSubmit(submit),
			)

			kit.Checkbox(remember, "保存密码以便下次自动登录", "field-login-remember")

			ui.Show(func() bool { return errMsg.Get() != "" }, func() {
				ui.Text(errMsg).Style(
					kit.TextCaption,
					style.TextColor(kit.Tokens.Danger),
					style.NoShrink(true),
					kit.CollapseTransition,
					style.Enter(style.Collapse(true), style.Opacity(0)),
					style.Exit(style.Collapse(true), style.Opacity(0)),
				)
			})

			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
				kit.Button("取消",
					kit.WithVariant(kit.ButtonSecondary),
					kit.WithSize(kit.SizeMD),
					kit.WithKey("btn-login-password-cancel"),
					kit.WithOnClick(func() { w.loginPasswordTarget.Set("") }),
				)
				kit.Button("立即登录",
					kit.WithVariant(kit.ButtonPrimary),
					kit.WithSize(kit.SizeMD),
					kit.WithKey("btn-login-password-submit"),
					kit.WithOnClick(submit),
				)
			})
		})
	}, kit.WithModalTitle("输入登录密码"))
}

func (w *workspace) renderChangePasswordModal() {
	kit.ModalFor(w.changePasswordTarget, 420, func(profileID string, panel ui.Element) {
		c := ui.Current()
		modalAlive := true
		var reqCancel context.CancelFunc
		ui.OnCleanup(func() {
			modalAlive = false
			if reqCancel != nil {
				reqCancel()
			}
		})

		p := lookup(w.state.Peek(), profileID)
		hasSavedPW, pwErr := w.service.PasswordAvailable(profileID)
		protoLabel := protocolLabelFor(p.NormalizedProtocol())

		oldPwd := ui.NewSignal("")
		newPwd := ui.NewSignal("")
		confirmPwd := ui.NewSignal("")
		submitting := ui.NewSignal(false)
		var problem string
		if pwErr != nil {
			problem = pwErr.Error()
		}
		errMsg := ui.NewSignal(problem)

		oldPlaceholder := "输入当前密码"
		if hasSavedPW {
			oldPlaceholder = "留空使用已保存密码"
		}

		closeModal := func() {
			if reqCancel != nil {
				reqCancel()
				reqCancel = nil
			}
			w.changePasswordTarget.Set("")
		}

		submit := func() {
			if submitting.Peek() {
				return
			}
			oldVal := oldPwd.Peek()
			if oldVal == "" && !hasSavedPW {
				errMsg.Set("请输入当前密码")
				return
			}
			newVal := newPwd.Peek()
			if newVal == "" {
				errMsg.Set("请输入新密码")
				return
			}
			if newVal != confirmPwd.Peek() {
				errMsg.Set("两次输入的新密码不一致")
				return
			}
			errMsg.Set("")
			submitting.Set(true)

			reqCtx, cancel := context.WithCancel(w.ctx)
			reqCancel = cancel
			go func() {
				defer cancel()
				err := w.service.ChangePassword(reqCtx, profileID, oldVal, newVal)
				c.Post(func() {
					if !modalAlive || w.ctx.Err() != nil {
						return
					}
					submitting.Set(false)
					reqCancel = nil
					if err != nil {
						errMsg.Set(err.Error())
						return
					}
					w.changePasswordTarget.Set("")
					kit.ToastSuccess(c, "接入点「"+p.Name+"」密码修改成功")
				})
			}()
		}

		panel.Key("modal-change-password").Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
				kit.Icon(kit.IconKey, 18, kit.Tokens.AccentFg)
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text("修改密码").Style(kit.TextTitle)
					ui.Text(p.Name + " · " + protoLabel).Style(kit.TextCaption)
				})
			})

			ui.Text("将直接通过网关提交密码修改；成功后会自动更新本地保存的密码。若网关需要验证码，将自动弹出验证窗口。").Style(kit.TextMuted)

			kit.TextField(oldPwd,
				kit.WithLabel("当前密码"),
				kit.WithPassword(true),
				kit.WithPlaceholder(oldPlaceholder),
				kit.WithKey("field-change-old-password"),
				kit.WithFullWidth(),
			)
			kit.TextField(newPwd,
				kit.WithLabel("新密码"),
				kit.WithPassword(true),
				kit.WithPlaceholder("输入新密码"),
				kit.WithKey("field-change-new-password"),
				kit.WithFullWidth(),
			)
			kit.TextField(confirmPwd,
				kit.WithLabel("确认新密码"),
				kit.WithPassword(true),
				kit.WithPlaceholder("再次输入新密码"),
				kit.WithKey("field-change-confirm-password"),
				kit.WithFullWidth(),
				kit.WithOnSubmit(submit),
			)

			ui.Show(func() bool { return errMsg.Get() != "" }, func() {
				ui.Text(errMsg).Style(
					kit.TextCaption,
					style.TextColor(kit.Tokens.Danger),
					style.NoShrink(true),
					kit.CollapseTransition,
					style.Enter(style.Collapse(true), style.Opacity(0)),
					style.Exit(style.Collapse(true), style.Opacity(0)),
				)
			})

			ui.Show(submitting, func() {
				ui.Row().Style(
					style.Align(style.Center),
					style.Gap(6),
					style.NoShrink(true),
					kit.CollapseTransition,
					style.Enter(style.Collapse(true), style.Opacity(0)),
					style.Exit(style.Collapse(true), style.Opacity(0)),
				).Children(func() {
					kit.Spinner(12, kit.Tokens.AccentFg)
					ui.Text("正在提交修改密码请求…").Style(kit.TextCaption, style.TextColor(kit.Tokens.AccentFg))
				})
			})

			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
				kit.Button("取消",
					kit.WithVariant(kit.ButtonSecondary),
					kit.WithSize(kit.SizeMD),
					kit.WithKey("btn-change-password-cancel"),
					kit.WithOnClick(closeModal),
				)
				kit.Button("确认修改",
					kit.WithVariant(kit.ButtonPrimary),
					kit.WithSize(kit.SizeMD),
					kit.WithLoading(submitting),
					kit.WithKey("btn-change-password-submit"),
					kit.WithDisabled(submitting),
					kit.WithOnClick(submit),
				)
			})
		})
	}, kit.WithModalTitle("修改密码"))
}
