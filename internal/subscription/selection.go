package subscription

import (
	"errors"
	"math"
	"strings"
	"time"
)

// Policy is an intersection. An empty field means no constraint. Direct to
// the destination is a rule target (DIRECT), never an eligible proxy.
type Policy struct {
	Region, Carrier, Fixed, Via string
	NoRelay                     bool
}

// Facts must come from explicit evidence about the endpoint. Missing or
// unverified attributes are unknown, regardless of the node's display name.
type Facts struct {
	Region, Carrier string
	Verified        bool
}

func (p Policy) excluded(name, protocol, relay string, facts Facts) string {
	switch strings.ToLower(protocol) {
	case "direct", "reject", "reject-drop", "rejectdrop", "dns", "pass", "pass-rule", "passrule", "compatible":
		return "不属于可选代理"
	}
	switch {
	case name == "" || builtin(name):
		return "不属于可选代理"
	case p.Fixed != "" && p.Fixed != name:
		return "已固定其他线路"
	case p.NoRelay && relay != "":
		return "需要中转"
	case p.Via != "" && p.Via != relay:
		return "不经指定中转"
	case p.Region != "" && (!facts.Verified || facts.Region == ""):
		return "地区未知"
	case p.Region != "" && !strings.EqualFold(p.Region, facts.Region):
		return "地区不符"
	case p.Carrier != "" && (!facts.Verified || facts.Carrier == ""):
		return "运营商未知"
	case p.Carrier != "" && !strings.EqualFold(p.Carrier, facts.Carrier):
		return "运营商不符"
	}
	return ""
}

func builtin(name string) bool {
	switch name {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "PASS-RULE", "COMPATIBLE", "GLOBAL":
		return true
	}
	return false
}

// Observation is a summary of a caller-owned measurement window. No probe or
// runtime switch is initiated by this package.
type Observation struct {
	Name, Type, Relay string
	RelayUnknown      bool // e.g. a provider member without a local definition
	Facts             Facts
	Available         bool
	Latency, Jitter   time.Duration
	Samples, Failures int
}

// Exclusion checks hard constraints before a caller sends any probes. Choose
// repeats this check so an unavailable fact can never relax a constraint.
func (p Policy) Exclusion(o Observation) string {
	if o.RelayUnknown && (p.NoRelay || p.Via != "") {
		return "中转未知"
	}
	return p.excluded(o.Name, o.Type, o.Relay, o.Facts)
}

type Assessment struct {
	Name, Excluded string
	Score          float64
}

type Selection struct {
	Name, Reason string
	At, Since    time.Time
	Candidates   []Assessment
}

// Choose records both successful and blocked decisions. It preserves input
// order for ties. The caller supplies the previous decision for this group.
func Choose(now time.Time, policy Policy, observations []Observation, previous Selection) (Selection, error) {
	result := Selection{At: now}
	seen := map[string]bool{}
	best, existing := -1, -1
	for i, o := range observations {
		if seen[o.Name] {
			return result, errors.New("候选名称重复，无法确定选路身份")
		}
		seen[o.Name] = true
		a := Assessment{Name: o.Name, Excluded: policy.Exclusion(o)}
		if a.Excluded == "" {
			switch {
			case !o.Available:
				a.Excluded = "当前不可用"
			case o.Samples <= 0 || o.Failures < 0 || o.Failures >= o.Samples || o.Latency <= 0 || o.Jitter < 0:
				a.Excluded = "没有可靠的成功测量"
			default:
				// A failure costs the equivalent of a 2-second timeout.
				a.Score = float64(o.Latency)/float64(time.Millisecond) + 1.5*float64(o.Jitter)/float64(time.Millisecond) + 2000*float64(o.Failures)/float64(o.Samples)
				if best < 0 || a.Score < result.Candidates[best].Score {
					best = i
				}
				if previous.Name == o.Name {
					existing = i
				}
			}
		}
		result.Candidates = append(result.Candidates, a)
	}
	if best < 0 {
		result.Reason = "没有满足全部条件且可用的节点，未放宽限制"
		return result, errors.New(result.Reason)
	}
	result.Reason = "按失败率、时延和波动综合选择"
	switch {
	case policy.Fixed != "":
		result.Reason = "保持指定线路"
	case existing < 0 && previous.Name != "":
		result.Reason = "原线路不可用或不再符合条件"
	case existing >= 0 && best != existing:
		old, newScore := result.Candidates[existing].Score, result.Candidates[best].Score
		switch {
		case !previous.Since.IsZero() && now.Sub(previous.Since) < time.Minute:
			best = existing
			result.Reason = "切换未满一分钟，保持当前线路"
		case observations[best].Samples < 3 || old-newScore < math.Max(20, old*0.15):
			best = existing
			result.Reason = "样本不足或改善较小，保持当前线路"
		}
	case existing == best:
		result.Reason = "当前线路仍为最佳候选"
	}
	result.Name = result.Candidates[best].Name
	result.Since = now
	if result.Name == previous.Name && !previous.Since.IsZero() {
		result.Since = previous.Since
	}
	return result, nil
}
