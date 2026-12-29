package policy

import (
	"fmt"
	"slices"
	"strings"
)

// Expectation is deliberately separate from the predicted strategy. Without
// explicit intent, a mismatch is not a diagnosis.
type Expectation string

const (
	Unspecified Expectation = "unspecified"
	Satisfied   Expectation = "satisfied"
	Different   Expectation = "different"
	Pending     Expectation = "pending"
)

func (r Result) Expectation(expected string) Expectation {
	switch {
	case expected == "":
		return Unspecified
	case !r.Certain:
		return Pending
	case r.Target == expected:
		return Satisfied
	default:
		return Different
	}
}

type Diagnosis struct {
	Result   Result
	Expected string
	State    Expectation
	Reason   string
	Shadowed []Rule
	Swap     *Exchange
}

// Exchange refers to two rule indexes in the same snapshot as Diagnosis.
// Call p.Swap(First, Second) to create a candidate for review.
type Exchange struct{ First, Second int }

func (p *Policy) Diagnose(q Query, expected string) Diagnosis {
	return p.DiagnoseWith(q, expected, nil)
}

func (p *Policy) DiagnoseWith(q Query, expected string, choices map[string]string) Diagnosis {
	r := p.MatchWith(q, choices)
	d := Diagnosis{Result: r, Expected: expected, State: r.Expectation(expected)}
	if r.Matched {
		for _, step := range r.Trace {
			if step.Status == Shadowed && p.Rules[step.Index].Type != "MATCH" {
				d.Shadowed = append(d.Shadowed, p.Rules[step.Index])
			}
		}
	}
	switch d.State {
	case Unspecified:
		d.Reason = "未指定期望策略，仅说明命中顺序"
	case Satisfied:
		d.Reason = "当前推演符合期望，可达性仍需用新连接验证"
	case Pending:
		d.Reason = r.Reason
	case Different:
		d.Reason = "与期望策略不同，未找到可安全对调的规则"
		if !r.Matched {
			return d
		}
		for _, later := range d.Shadowed {
			if later.Target != expected || !p.narrower(r.Rule.Index, later.Index) {
				continue
			}
			// Moving the broad rule down past an overlapping third rule
			// could reroute unrelated traffic. Leave such edits to review.
			for i := r.Rule.Index + 1; i < later.Index; i++ {
				if !p.disjoint(r.Rule.Index, i) {
					d.Reason = fmt.Sprintf("第 %d 条也符合期望，中间规则可能受影响，请手动检查顺序", later.Index+1)
					return d
				}
			}
			d.Swap = &Exchange{r.Rule.Index, later.Index}
			d.Reason = fmt.Sprintf("第 %d 条先匹配，遮挡了更具体的第 %d 条。可预览对调，预计改走 %s", r.Rule.Index+1, later.Index+1, expected)
			return d
		}
	}
	return d
}

// Limit automatic suggestions to containment that can be proved locally.
// An overlapping catch-all must never be promoted over a specific rule.
func (p *Policy) narrower(before, after int) bool {
	a, b := &p.conditions[before], &p.conditions[after]
	if a.kind == "MATCH" {
		return b.kind != "MATCH"
	}
	if b.kind == "DOMAIN" {
		switch a.kind {
		case "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-WILDCARD", "DOMAIN-REGEX":
			return a.text(b.value)
		}
	}
	if a.kind == "DOMAIN-SUFFIX" && b.kind == a.kind {
		return strings.HasSuffix(b.value, "."+a.value)
	}
	if cidr(a) && cidr(b) && a.src == b.src && a.noResolve == b.noResolve {
		return a.prefix.Bits() < b.prefix.Bits() && a.prefix.Contains(b.prefix.Addr())
	}
	if b.kind == "AND" && len(b.children) > 1 {
		for _, k := range b.children {
			if k.kind == a.kind && k.value == a.value && k.src == a.src && k.noResolve == a.noResolve {
				return true
			}
		}
	}
	return false
}

func cidr(c *condition) bool {
	return c.kind == "IP-CIDR" || c.kind == "IP-CIDR6" || c.kind == "SRC-IP-CIDR"
}

func (p *Policy) disjoint(i, j int) bool {
	a, b := &p.conditions[i], &p.conditions[j]
	if a.unsupported != "" || b.unsupported != "" {
		return false
	}
	if cidr(a) && cidr(b) && a.src == b.src {
		return !a.prefix.Overlaps(b.prefix)
	}
	if a.kind == "DOMAIN-SUFFIX" && b.kind == "DOMAIN-SUFFIX" {
		return !a.text(b.value) && !b.text(a.value)
	}
	if b.kind == "DOMAIN" {
		switch a.kind {
		case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-WILDCARD", "DOMAIN-REGEX":
			return !a.text(b.value)
		}
	}
	return false
}

type Favorite struct {
	Query    Query
	Expected string
}

// Impact compares the exact same metadata in both snapshots. Only Changed
// asserts a strategy change. A new position, uncertain match, or possible
// change inside a group is separately visible and is never a network test.
type Impact struct {
	Favorite      Favorite
	Before, After Result
	Changed       bool
	RuleChanged   bool
	PathChanged   bool
	Uncertain     bool
	State         Expectation
}

func Compare(before, after *Policy, favorites []Favorite) []Impact {
	return CompareWith(before, after, favorites, nil)
}

func CompareWith(before, after *Policy, favorites []Favorite, choices map[string]string) []Impact {
	impacts := make([]Impact, 0, len(favorites))
	for _, f := range favorites {
		b := before.evaluate(f.Query, choices, false)
		a := b
		if before != after {
			a = after.evaluate(f.Query, choices, false)
		}
		v := Impact{Favorite: f, Before: b, After: a, Uncertain: !b.Certain || !a.Certain, State: a.Expectation(f.Expected)}
		if !v.Uncertain {
			v.Changed = b.Target != a.Target
			v.RuleChanged = b.Matched != a.Matched || b.Rule.Index != a.Rule.Index || b.Rule.Raw != a.Rule.Raw
			v.PathChanged = !slices.Equal(b.Path, a.Path)
		}
		impacts = append(impacts, v)
	}
	return impacts
}
