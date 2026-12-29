// Package assistview provides the desktop's native, opt-in MCP review page.
package assistview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"nelan/internal/assist"
	"nelan/internal/ui/kit"
)

// Page occupies a bounded flex child. Keep controller in the workspace and
// revoke it on workspace close. Selection is a synchronous UI-thread read of
// already available results, called only when the user explicitly previews.
func Page(controller *assist.Controller, selection func() assist.Selection) {
	page(controller, selection, func(key string) error {
		return mygo.Clipboard.Write(transfer.TextData(key), mygo.ClipboardOptions{Concealed: true})
	})
}

var (
	row   = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.NoShrink(true), s.Wrap(true))
	flex  = s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MinWidth(0))
	panel = s.Of(flex, s.Overflow(s.Clip), s.Radius(10), s.Background(kit.Tokens.SubCardBg), s.BorderWidth(1), s.BorderColor(kit.Tokens.Border))
)

func page(controller *assist.Controller, selection func() assist.Selection, copySecret func(string) error) {
	if controller == nil {
		kit.EmptyState(kit.IconShield, "共享不可用", "本机诊断通道尚未就绪。", nil)
		return
	}
	c := ui.Current()
	state := ui.NewSignalFunc(controller.State(), func(a, b assist.State) bool {
		return a.ExpiresAt == b.ExpiresAt && slices.Equal(a.Shared, b.Shared) && slices.Equal(a.Calls, b.Calls)
	})
	active := ui.NewMemo(func() bool { return len(state.Get().Shared) > 0 })
	tab := ui.NewSignal("preview")
	message := ui.NewSignal("")
	preview := ui.NewSignal((*assist.Preview)(nil))
	picked := ui.NewSignalFunc([]string(nil), slices.Equal)
	items := ui.NewMemoFunc(func() []assist.Section {
		if active.Get() {
			return state.Get().Shared
		}
		if p := preview.Get(); p != nil {
			return p.Sections()
		}
		return nil
	}, slices.Equal)
	focus := ui.NewMemo(func() string {
		if list := items.Get(); len(list) > 0 {
			return list[0].Name
		}
		return ""
	})
	// Selection and the original local model never enter the controller.
	clearReview := func() { preview.Set(nil); picked.Set(nil); message.Set("") }
	refresh := func() {
		clearReview()
		tab.Set("preview")
		if selection == nil {
			return
		}
		snapshot := assist.Prepare(selection())
		preview.Set(&snapshot)
		if len(snapshot.Sections()) == 0 {
			message.Set("请先选择连接、字段、修改候选或已有验证结果。")
		}
	}
	grant := func() {
		p := preview.Peek()
		if p == nil || len(picked.Peek()) == 0 {
			return
		}
		if err := controller.Authorize(*p, picked.Peek()); err != nil {
			message.Set(err.Error())
			return
		}
		clearReview()
		state.Set(controller.State())
	}
	revoke := func() {
		controller.Revoke()
		clearReview()
		state.Set(controller.State())
		message.Set("已撤销授权。之前返回给客户端的内容无法收回。")
	}
	copyKey := func() {
		key := controller.Credential()
		if key == "" || copySecret(key) != nil {
			message.Set("未能复制，请检查授权状态和剪贴板权限。")
			return
		}
		message.Set("已复制临时凭据。请只粘贴到 MCP 宿主的私密输入框。")
	}

	ui.Column().Key("assist-page").Style(flex, s.Padding(16), s.Gap(12)).Children(func() {
		ui.Row().Style(row).Children(func() {
			kit.Icon(kit.IconShield, 20, kit.Tokens.Accent)
			ui.Text("MCP 诊断共享").Style(kit.TextTitle)
			ui.Show(active, func() {
				kit.StatusBadge(func() string { return "已授权 · " + state.Get().ExpiresAt.Format("15:04:05") + " 到期" }, kit.ToneSuccess)
			}, func() { kit.StatusBadge("未授权", kit.ToneNeutral) })
			ui.Spacer()
			ui.Show(active, func() {
				// Only refresh the local in-memory audit while sharing, on the UI
				// clock. Leaving this page stops the timer, not the user's grant.
				var cancel, poll func()
				poll = func() {
					next := controller.State()
					state.Set(next)
					if len(next.Shared) == 0 {
						message.Set("授权已结束。如需再次共享，请重新预览。")
						return
					}
					cancel = c.After(500*time.Millisecond, poll)
				}
				cancel = c.After(500*time.Millisecond, poll)
				ui.OnCleanup(func() { cancel() })
				kit.Button("复制临时凭据", kit.WithKey("assist-copy"), kit.WithSize(kit.SizeSM), kit.WithIcon(kit.IconCopy), kit.WithOnClick(copyKey))
				kit.Button("撤销授权", kit.WithKey("assist-revoke"), kit.WithSize(kit.SizeSM), kit.WithVariant(kit.ButtonDangerOutline), kit.WithOnClick(revoke))
			}, func() {
				kit.Button(func() string {
					if preview.Get() != nil {
						return "重新预览"
					}
					return "预览所选证据"
				},
					kit.WithKey("assist-preview"), kit.WithSize(kit.SizeSM), kit.WithIcon(kit.IconEye),
					kit.WithVariant(kit.ButtonSoftAccent), kit.WithDisabled(selection == nil), kit.WithOnClick(refresh))
			})
		})
		ui.Text(func() string {
			if active.Get() {
				return "将临时凭据作为 NELAN_MCP_SESSION 传给本机 nelan-mcp。仅共享已确认的快照，新记录不会加入。"
			}
			return "逐项检查后再授权。工具只能读取快照，不能修改配置或联网。客户端可能保存或转发已读内容。"
		}).Style(kit.TextMuted, s.Width(s.Fill), s.NoShrink(true))
		ui.Show(func() bool { return message.Get() != "" }, func() {
			ui.Text(message).Style(kit.TextBody, s.TextColor(kit.Tokens.AccentFg), s.NoShrink(true), s.Width(s.Fill))
		})
		kit.Tabs(tab, func() []kit.TabItem {
			return []kit.TabItem{{ID: "preview", Label: "脱敏预览"}, {ID: "audit", Label: "调用记录", Badge: strconv.Itoa(len(state.Get().Calls))}}
		}, kit.WithTabSize(kit.SizeSM), kit.WithKey("assist-tabs"))
		ui.Show(func() bool { return tab.Get() == "audit" }, func() {
			audit(state)
		}, func() {
			ui.Show(func() bool { return len(items.Get()) == 0 }, func() {
				ui.Column().Style(panel, s.Justify(s.Center)).Children(func() {
					kit.EmptyState(kit.IconEye, "尚未共享任何内容", "点击「预览所选证据」查看当前可选项。域名、地址、进程和设备将用代号表示。", nil)
				})
			}, func() {
				review(items, focus, picked, active)
				ui.Show(func() bool { return !active.Get() }, func() {
					ui.Row().Style(row).Children(func() {
						ui.Text(func() string { return fmt.Sprintf("已选 %d / %d 项", len(picked.Get()), len(items.Get())) }).Style(kit.TextMuted)
						ui.Spacer()
						kit.Button("取消预览", kit.WithVariant(kit.ButtonGhost), kit.WithSize(kit.SizeSM), kit.WithKey("assist-cancel"), kit.WithOnClick(clearReview))
						kit.Button(fmt.Sprintf("确认授权 %d 分钟", assist.GrantTTL/time.Minute), kit.WithVariant(kit.ButtonPrimary), kit.WithSize(kit.SizeSM),
							kit.WithKey("assist-grant"), kit.WithDisabled(func() bool { return len(picked.Get()) == 0 }), kit.WithOnClick(grant))
					})
				})
			})
		})
	})
}

func review(items *ui.Memo[[]assist.Section], focus *ui.Memo[string], picked *ui.Signal[[]string], active *ui.Memo[bool]) {
	ui.Row().Style(row, s.Gap(6)).Children(func() {
		ui.For(items, func(item assist.Section) string { return item.Name }, func(item assist.Section) {
			kit.Button(item.Title, kit.WithVariant(kit.ButtonGhost), kit.WithSize(kit.SizeSM),
				kit.WithKey("assist-section-"+item.Name),
				kit.WithDynamicIcon(func() *ui.SVG {
					if active.Get() || slices.Contains(picked.Get(), item.Name) {
						return kit.IconCheck
					}
					return nil
				}),
				kit.WithStyle(s.PaddingX(3), s.Gap(3),
					s.When(func() bool { return focus.Get() == item.Name }, s.Background(kit.Tokens.AccentSoft), s.TextColor(kit.Tokens.AccentFg))),
				kit.WithOnClick(func() { focus.Set(item.Name) }))
		})
	})
	ui.DynamicOn(func() assist.Section {
		for _, item := range items.Get() {
			if item.Name == focus.Get() {
				return item
			}
		}
		return assist.Section{}
	}, func(item assist.Section) {
		if item.Name == "" {
			return
		}
		ui.Column().Style(panel).Children(func() {
			ui.Row().Style(row, s.Padding(10, 12, 4)).Children(func() {
				ui.Text(item.Name).Style(kit.TextSection, s.BreakAll(true), s.MinWidth(0))
				ui.Spacer()
				ui.Show(active, func() { kit.Badge("已共享", kit.ToneSuccess) }, func() {
					kit.ControlledSwitch(func() bool { return slices.Contains(picked.Get(), item.Name) }, nil, func() {
						next := slices.Clone(picked.Peek())
						if pos := slices.Index(next, item.Name); pos >= 0 {
							next = slices.Delete(next, pos, pos+1)
						} else {
							next = append(next, item.Name)
						}
						picked.Set(next)
					}, "共享"+item.Title, "assist-pick-"+item.Name)
				})
			})
			ui.Text(item.Description()).Style(kit.TextCaption, s.Padding(0, 12, 10), s.Width(s.Fill), s.NoShrink(true))
			ui.Divider()
			showJSON(item.JSON)
		})
	})
}

type line struct {
	number int
	text   string
}

func showJSON(data string) {
	var indented bytes.Buffer
	if err := json.Indent(&indented, []byte(data), "", "  "); err != nil {
		return
	}
	lines := []line{}
	for value := range strings.SplitSeq(indented.String(), "\n") {
		lines = append(lines, line{len(lines) + 1, value})
	}
	ui.List(lines, func(l line) int { return l.number }, func(l line, _ ui.ListRow) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Padding(2, 10)).Children(func() {
			ui.Text(strconv.Itoa(l.number)).Style(kit.TextCaption, s.Width(30), s.TextAlign(s.End), s.FontFeatures("tnum"), s.NoShrink(true))
			ui.Text(l.text).Style(kit.TextBody, s.Font("monospace"), s.FontSize(12.5), s.BreakAll(true), s.Grow(1), s.MinWidth(0))
		})
	}).EstimatedRowHeight(22).Style(flex, s.PaddingY(8)).Key("assist-json").Label("工具返回的完整脱敏内容")
}

func audit(state *ui.Signal[assist.State]) {
	ui.Column().Style(panel).Children(func() {
		ui.Text("仅保留最近 128 次调用的时间、工具和结果，不保存参数或凭据。").Style(kit.TextCaption, s.Padding(10, 12), s.Width(s.Fill), s.NoShrink(true))
		ui.Divider()
		ui.Show(func() bool { return len(state.Get().Calls) == 0 }, func() {
			kit.EmptyState(kit.IconTerminal, "暂无调用记录", "授权后，成功和拒绝的工具调用都会显示在这里。", nil)
		}, func() {
			calls := ui.NewMemoFunc(func() []assist.Call {
				out := slices.Clone(state.Get().Calls)
				slices.Reverse(out)
				return out
			}, slices.Equal)
			ui.List(calls, func(call assist.Call) uint64 { return call.ID }, func(call assist.Call, _ ui.ListRow) {
				ui.Row().Style(row, s.Padding(7, 12)).Children(func() {
					ui.Text(call.At.Format("15:04:05")).Style(kit.TextCaption, s.FontFeatures("tnum"))
					ui.Text(call.Tool).Style(kit.TextBody, s.Grow(1), s.MinWidth(0), s.BreakAll(true))
					switch call.Outcome {
					case "allowed":
						kit.Badge("已读取", kit.ToneSuccess)
					case "invalid_arguments":
						kit.Badge("参数无效", kit.ToneWarning)
					case "selection_mismatch":
						kit.Badge("选择不符", kit.ToneWarning)
					default:
						kit.Badge("未授权", kit.ToneDanger)
					}
				})
			}).EstimatedRowHeight(36).Style(flex, s.Padding(4)).Key("assist-log").Label("MCP 工具调用记录")
		})
	})
}
