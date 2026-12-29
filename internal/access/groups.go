package access

import (
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Mihomo sorts all static proxies into groups with include-all or
// include-all-proxies. A dedicated VPN outbound could otherwise become the
// default for unrelated traffic. Its exclude-filter accepts backtick-separated
// expressions. Keep the user's expressions and order intact.
const (
	excludeAccess = "^" + ProxyName + "$"
	newFilter     = marker + " exclude"
	extendFilter  = marker + " extend"
)

func (d *document) isolateGroups(live, edit bool) error {
	groups := field(d.root, "proxy-groups")
	if groups == nil {
		return nil
	}
	if groups.Kind != yaml.SequenceNode {
		return fmt.Errorf("请在第 %d 行展开策略组列表，以检查安全接入出口", groups.Line)
	}
	for _, group := range groups.Content {
		filter := field(group, "exclude-filter")
		if !live {
			if filter != nil && edit {
				removeExclusion(group, filter)
			}
			continue
		}
		// Decode only the group fields needed here, including inherited
		// values. Do not change a shared anchor or overwrite its filters.
		var options struct {
			All     any    `yaml:"include-all"`
			Proxies any    `yaml:"include-all-proxies"`
			Exclude string `yaml:"exclude-filter"`
		}
		if err := group.Decode(&options); err != nil {
			return fmt.Errorf("第 %d 行的策略组无法检查自动成员", group.Line)
		}
		if !enabledOption(options.All) && !enabledOption(options.Proxies) {
			continue
		}
		if slices.Contains(strings.Split(options.Exclude, "`"), excludeAccess) {
			continue
		}
		if !edit {
			return fmt.Errorf("第 %d 行的自动策略组会选入安全接入出口，请重新生成草稿", group.Line)
		}
		if group.Kind != yaml.MappingNode || group.Anchor != "" || groups.Anchor != "" ||
			filter != nil && (filter.Anchor != "" || filter.Kind != yaml.ScalarNode || filter.ShortTag() != "!!str") {
			return fmt.Errorf("请先在第 %d 行展开自动策略组的共享引用", group.Line)
		}
		groups.Style &^= yaml.FlowStyle
		group.Style &^= yaml.FlowStyle
		if filter == nil {
			filter = scalar(options.Exclude)
			filter.LineComment = newFilter
			group.Content = append(group.Content, scalar("exclude-filter"), filter)
		} else {
			filter.LineComment = strings.TrimSpace(filter.LineComment + " " + extendFilter)
		}
		if filter.Value != "" {
			filter.Value += "`"
		}
		filter.Value += excludeAccess
	}
	return nil
}

func enabledOption(value any) bool {
	switch strings.ToLower(fmt.Sprint(value)) {
	case "true", "yes", "on", "1", "t":
		return true
	}
	return false
}

func removeExclusion(group, filter *yaml.Node) {
	comment, extended := strings.CutSuffix(filter.LineComment, extendFilter)
	if !extended && filter.LineComment != newFilter {
		return
	}
	entries := strings.Split(filter.Value, "`")
	entry := slices.Index(entries, excludeAccess)
	if entry < 0 {
		return
	}
	if !extended && len(entries) == 1 {
		i := slices.Index(group.Content, filter)
		group.Content = slices.Delete(group.Content, i-1, i+1)
		return
	}
	// The user may have added further filters since the original review.
	filter.Value = strings.Join(slices.Delete(entries, entry, entry+1), "`")
	filter.LineComment = ""
	if extended {
		filter.LineComment = strings.TrimSpace(comment)
	}
}
