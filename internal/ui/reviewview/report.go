package reviewview

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"nelan/internal/client"
	"nelan/internal/fields"
	"nelan/internal/mihomo"
	"nelan/internal/profile"
	"nelan/internal/ui/kit"
)

// Neither private raw bytes nor arbitrary YAML keys and parser errors are
// display strings. Warnings and blockers come from the client's safe messages.
func publicText(text, fallback string) string {
	if len(text) > 512 || strings.ContainsAny(text, "\r\n@?#=") || strings.Contains(text, "://") {
		return fallback
	}
	for _, c := range text {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return fallback
		}
	}
	if clean := strings.TrimSpace(text); clean != "" {
		return clean
	}
	return fallback
}

type finding struct {
	title, detail, badge string
	tone                 kit.StatusTone
	line, id             int
}

type report struct {
	forecast       forecast
	rows           []diffRow
	titles         []string
	added, removed int
	checks         []finding
	order          []finding
	controller     bool
}

// Use a single flat virtual list even when an entire import is one hunk.
// Index the safe display lines instead of making a second copy of the YAML.
type diffRow struct {
	hunk, offset int // offset -1 marks the shared selection header
}

func prepare(ctx context.Context, r *client.Review) *report {
	if ctx.Err() != nil {
		return nil
	}
	order := compareOrder(ctx, r)
	d := &report{order: order.items}
	size := len(r.Diff.Hunks)
	for _, h := range r.Diff.Hunks {
		size += len(h.Lines)
	}
	d.rows = make([]diffRow, 0, size)
	d.titles = make([]string, len(r.Diff.Hunks))
	for i, h := range r.Diff.Hunks {
		d.rows = append(d.rows, diffRow{i, -1})
		add, remove := 0, 0
		var pair [2]int
		var key string
		for j, l := range h.Lines {
			if j%1024 == 0 && ctx.Err() != nil {
				return nil
			}
			d.rows = append(d.rows, diffRow{i, j})
			switch l.Kind {
			case "+":
				add++
				if add == 1 {
					pair[1] = l.NewLine
				}
			case "-":
				remove++
				if remove == 1 {
					pair[0] = l.OldLine
				}
			default:
				continue
			}
			if key == "" {
				key = fieldTitle(l.Text)
			}
		}
		d.added += add
		d.removed += remove
		label := "修改"
		if remove == 0 {
			label = "新增"
		} else if add == 0 {
			label = "删除"
		}
		if key == "" {
			key = "配置行"
		}
		if add > 1 || remove > 1 {
			key = fmt.Sprintf("配置片段  −%d  +%d", remove, add)
		}
		d.titles[i] = fmt.Sprintf("第 %d 项  ·  %s%s", h.ID, label, key)
		if move := order.moves[pair]; move != "" && client.Version(r.Before) == r.Diff.BaseVersion {
			d.titles[i] = fmt.Sprintf("第 %d 项  ·  %s", h.ID, move)
		}
	}
	d.preflight(r)
	return d
}

// Only a key starting at column one can unambiguously name a top-level
// setting. A nested "port" must not be described as the local HTTP port.
func fieldTitle(text string) string {
	key, _, ok := strings.Cut(clipped(text, 120), ":")
	if !ok || key == "" || strings.TrimSpace(key) != key {
		return ""
	}
	if f, ok := fields.Lookup(key); ok && f.Path == key {
		return f.Title + "  ·  " + f.Path
	}
	return ""
}

func (d *report) preflight(r *client.Review) {
	for _, msg := range r.Blockers {
		d.controller = d.controller || msg == mihomo.ErrControllerConflict.Error()
		d.checks = append(d.checks, finding{
			title: "无法应用", badge: "阻断", tone: kit.ToneDanger,
			detail: publicText(msg, "预检未通过，请检查候选配置。"),
		})
	}
	if r.External {
		detail := "差异以磁盘文件为准。确认后将写入候选配置并重新加载。"
		if r.Diff.BaseVersion != r.File.BaseVersion {
			detail = "磁盘文件已是候选版本。差异以先前配置为准，确认后才会加载。"
		}
		d.checks = append(d.checks, finding{title: "磁盘文件有外部变更", detail: detail, badge: "复核", tone: kit.ToneWarning})
	}
	before, next := r.Before, r.Next
	port, tun := "无原配置", "无原配置"
	if before != nil {
		port, tun = portText(before.MixedPort), enabled(before.Tun)
	}
	note := "仅使用系统代理的应用可能受混合端口影响，系统开关由应用单独管理。"
	if next.Tun {
		note = "可能改变系统路由，并关闭本应用的本机系统代理。覆盖范围需在本机验证。"
	} else if before != nil && before.Tun {
		note = "将关闭配置中的 TUN。原先经虚拟网卡的流量可能退出接管。"
	}
	d.checks = append(d.checks, finding{
		title:  "系统接管  ·  TUN " + tun + " → " + enabled(next.Tun),
		detail: "混合端口 " + port + " → " + portText(next.MixedPort) + "。" + note,
		badge:  "系统", tone: kit.ToneAccent,
	})
	for _, msg := range r.Warnings {
		d.checks = append(d.checks, finding{
			title: "应用前请核对", badge: "提醒", tone: kit.ToneWarning,
			detail: publicText(msg, "请在本机检查涉及的配置项。"),
		})
	}
	for _, dep := range next.Dependencies {
		d.checks = append(d.checks, dependency(dep))
	}
	d.checks = append(d.checks, finding{
		title: "校验、应用与回退", badge: "范围", tone: kit.ToneNeutral,
		detail: "校验失败保留原配置。应用失败会尝试还原原文件和运行状态。回退只恢复 YAML，不恢复外部资源或设备授权。",
	}, finding{
		title: "应用后仍需验证", badge: "验证", tone: kit.ToneNeutral,
		detail: "用原应用新建连接并检查实际命中与可达性。已有连接不能验证新配置。",
	})
}

func dependency(dep profile.Dependency) finding {
	item := finding{title: publicText(dep.Kind, "外部依赖"), line: dep.Line, badge: "本机文件",
		tone: kit.ToneWarning, detail: "请核对内核资源目录中的本机文件。YAML 不包含文件快照。"}
	switch {
	case dep.Remote:
		item.badge, item.detail = "远程资源", "确认后内核可能联网获取或自行更新，后续内容不会逐次审阅。"
		if dep.Interval > 0 {
			item.detail += fmt.Sprintf("间隔 %d 秒。", dep.Interval)
		}
	case dep.Cache:
		item.badge, item.detail, item.tone = "缓存", "由内核维护的本机缓存，加载前可能尚未创建。", kit.ToneNeutral
	}
	return item
}

func enabled(on bool) string {
	if on {
		return "开"
	}
	return "关"
}

func portText(port int) string {
	if port == 0 {
		return "未启用"
	}
	return strconv.Itoa(port)
}
