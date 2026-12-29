package mobile

import (
	"cmp"
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

func short(id string) string { return id[:min(len(id), 8)] }
func summary(d *profile.Document) string {
	if d == nil {
		return "尚未导入配置"
	}
	return fmt.Sprintf("%d 个代理组 · %d 个节点 · %d 条规则", len(d.Groups), len(d.Proxies), len(d.Rules))
}

func bytesText(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", max(0, n))
	}
	f := float64(n)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB"} {
		f /= 1024
		if f < 1024 || unit == "TiB" {
			return fmt.Sprintf("%.1f %s", f, unit)
		}
	}
	return ""
}

func (v *phoneView) home() {
	scroll(func() {
		ui.Show(func() bool { return v.st.Get().Problem != "" }, func() {
			card(func() {
				ui.Text(func() string { return v.st.Get().Problem }).Style(kit.TextBody, s.TextColor(kit.Tokens.DangerText))
				ui.Row().Style(row).Children(func() {
					button("重新核对", "retry", kit.ButtonSecondary, v.refresh, kit.WithStyle(flex))
					button("尝试断开", "retry-stop", kit.ButtonDangerOutline, func() { v.stop(false) }, kit.WithStyle(flex))
				})
			})
		})
		ui.DynamicOn(func() string {
			st := v.st.Get()
			switch {
			case v.remote.Get():
				return "remote"
			case !st.Known && st.Document == nil:
				return "checking"
			case st.Document != nil || st.Live.Running || st.busy() || st.Live.State == "interrupted":
				return "local"
			default:
				return "empty"
			}
		}, func(which string) {
			switch which {
			case "remote":
				card(func() {
					ui.Text("正在使用设备出口").Style(kit.TextHeading)
					ui.Text("仅接管使用本机 SOCKS5 的应用。离线或切到后台时，这些应用的转发会暂停。").Style(subtle)
					button("查看设备与转发状态", "remote-status", kit.ButtonPrimary, func() { v.tab("devices") }, kit.WithFullWidth())
				})
			case "checking":
				ui.Text("正在核对配置和系统接管状态").Style(subtle)
			case "empty":
				ui.Column().Style(s.Width(s.Fill), s.Padding(20, 4, 8, 4), s.Gap(6)).Children(func() {
					ui.Text("从哪里开始？").Style(kit.TextHeading)
					ui.Text("先查看配置与影响，再决定是否连接。").Style(subtle)
				})
				card(func() {
					next(kit.IconSubscriptions, "粘贴订阅", "从链接或文本生成候选", func() { v.tab("subscriptions") })
					next(kit.IconCode, "导入 YAML", "选择本机的配置文件", v.pick)
					next(kit.IconDevices, "使用另一台设备", "连接已授权的 nelan 出口", func() { v.tab("devices") })
				})
			case "local":
				v.dashboard()
			}
		})
	})
}

func (v *phoneView) dashboard() {
	connected := func() bool { st := v.st.Get(); return st.Known && st.Live.Running }
	ui.Column().Style(cardStyle, s.Padding(18), s.Gap(14), s.Background(s.Hex("#265FC4"))).Children(func() {
		ui.Row().Style(row).Children(func() {
			ui.Text(func() string {
				st := v.st.Get()
				switch {
				case !st.Known:
					return "待核对"
				case st.Live.CleanupPending:
					return "断开未完成"
				case st.Live.State == "authorizing":
					return "等待授权"
				case st.Live.State == "starting":
					return "连接中"
				case st.Live.State == "stopping":
					return "断开中"
				case st.Live.State == "interrupted":
					return "连接中断"
				case st.Live.State == "revoked":
					return "授权已撤销"
				case st.Live.Running:
					return "已连接"
				default:
					return "未连接"
				}
			}).Style(kit.TextHeading, s.TextColor(s.Hex("#FFFFFF")), flex)
			kit.Icon(kit.IconShield, 24, s.Hex("#FFFFFF"))
		})
		ui.Text(v.scopeText).Style(kit.TextBody, s.TextColor(s.Hex("#ECF4FF")), s.Width(s.Fill))
		ui.Show(connected, func() {
			ui.Row().Style(row).Children(func() {
				stat := func(label string, rate, total func(response) int64) {
					ui.Column().Style(flex, s.Gap(3)).Children(func() {
						ui.Text(label).Style(kit.TextCaption, s.TextColor(s.Hex("#E4EFFD")))
						ui.Text(func() string { return bytesText(rate(v.st.Get().Live)) + "/s" }).Style(kit.TextTitle, s.TextColor(s.Hex("#FFFFFF")), line)
						ui.Text(func() string { return "累计 " + bytesText(total(v.st.Get().Live)) }).Style(kit.TextCaption, s.TextColor(s.Hex("#E4EFFD")), line)
					})
				}
				stat("下载", func(r response) int64 { return r.DownloadRate }, func(r response) int64 { return r.DownloadTotal })
				stat("上传", func(r response) int64 { return r.UploadRate }, func(r response) int64 { return r.UploadTotal })
			})
			button("断开连接", "vpn-stop", kit.ButtonSecondary, func() { v.stop(false) }, kit.WithFullWidth(), kit.WithIcon(kit.IconPower))
		}, func() {
			button("连接", "vpn-start", kit.ButtonSecondary, v.startCurrent, kit.WithIcon(kit.IconPower), kit.WithFullWidth(),
				kit.WithDisabled(func() bool { return v.st.Get().busy() || v.doc.Get() == nil }))
		})
	})
	ui.Show(func() bool {
		st := v.st.Get()
		return st.Known && (st.Live.CleanupPending || st.Live.State == "interrupted" || st.Live.State == "revoked" ||
			st.Live.NotificationsEnabled != nil && !*st.Live.NotificationsEnabled || st.Live.BlockedSockets > 0 || st.Live.Truncated)
	}, func() {
		card(func() {
			ui.Show(func() bool {
				r := v.st.Get().Live
				return r.CleanupPending || r.State == "interrupted" || r.State == "revoked"
			}, func() {
				ui.Text(func() string { return v.st.Get().Live.Status }).Style(kit.TextBody)
				button("重试断开", "stop-again", kit.ButtonSecondary, func() { v.stop(false) }, kit.WithFullWidth())
			})
			ui.Show(func() bool { n := v.st.Get().Live.NotificationsEnabled; return n != nil && !*n }, func() {
				ui.Text("系统通知未开启。可在设置中允许通知，或回到应用查看接管状态。").Style(subtle)
			})
			ui.Show(func() bool { return v.st.Get().Live.Truncated }, func() { ui.Text("本次仅收到部分连接，未列出的连接不一定已结束。").Style(subtle) })
			ui.Show(func() bool { return v.st.Get().Live.BlockedSockets > 0 }, func() {
				ui.Text(func() string {
					return fmt.Sprintf("已有 %d 次出站保护失败，相关请求已阻断。", v.st.Get().Live.BlockedSockets)
				}).Style(subtle)
			})
		})
	})
	ui.DynamicOn(v.doc.Get, func(d *profile.Document) {
		if d == nil {
			return
		}
		card(func() {
			ui.Row().Style(row).Children(func() {
				ui.Text("当前配置").Style(kit.TextSection, flex)
				ui.Text(short(d.Version)).Style(kit.TextCaption)
			})
			next(kit.IconCode, "config.yaml", summary(d), func() { v.push("editor") })
			if !mobileDNS(d) {
				ui.Text("连接前需启用 DNS 并明确指定上游。").Style(subtle)
			}
			ui.Row().Style(row).Children(func() {
				button("版本历史", "home-history", kit.ButtonSecondary, func() { v.push("history") }, kit.WithStyle(flex))
				button("重新导入", "home-import", kit.ButtonSecondary, v.pick, kit.WithStyle(flex))
			})
		})
	})
	v.recent()
}

type recent struct{ ID, Target, Detail string }

func (v *phoneView) recent() {
	ui.Show(func() bool { return len(v.st.Get().Records) > 0 }, func() {
		card(func() {
			ui.Row().Style(row).Children(func() {
				ui.Text("最近连接").Style(kit.TextSection, flex)
				button("全部连接", "home-all", kit.ButtonGhost, func() { v.tab("connections") })
			})
			ui.For(func() []recent {
				records := v.st.Get().Records
				list := make([]recent, 0, 3)
				for _, r := range records[:min(len(records), 3)] {
					list = append(list, recent{r.ID, r.Target(), string(r.State) + " · " + cmp.Or(r.Group(), r.Node(), "出口未记录")})
				}
				return list
			}, func(r recent) string { return r.ID }, func(it recent) {
				ui.ButtonBase().Label(it.Target).OnClick(func() { v.ins.Inspect(it.ID) }).
					Style(row, s.Direction(s.Horizontal), s.MinHeight(52), s.Radius(8), s.Pressed(s.Background(kit.Tokens.ControlPressed))).Children(func() {
					ui.Column().Style(flex, s.Gap(4)).Children(func() {
						ui.Text(it.Target).Style(kit.TextSection, line, s.Width(s.Fill))
						ui.Text(it.Detail).Style(kit.TextCaption, line, s.Width(s.Fill))
					})
					kit.Icon(kit.IconChevronDown, 16, kit.Tokens.TextMuted).Style(s.Rotate(-90))
				})
			})
		})
	})
}
