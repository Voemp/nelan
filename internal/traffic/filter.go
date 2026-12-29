package traffic

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

type Filter struct {
	State                                                State
	Search, Network, Entry, Device, Route, Rule, Version string
	Order                                                string
	Ascending                                            bool
}

func (f Filter) Records(all []Record) []Record {
	q := strings.ToLower(strings.TrimSpace(f.Search))
	result := make([]Record, 0, len(all))
	for _, r := range all {
		if f.State != "" && f.State != r.State || f.Entry != "" && f.Entry != r.Entry || f.Network != "" && !strings.EqualFold(f.Network, r.Network) || f.Device != "" && f.Device != r.Device || f.Version != "" && f.Version != r.Version || f.Route != "" && !r.Touches(f.Route) || f.Rule != "" && f.Rule != r.Match() {
			continue
		}
		if q != "" {
			found := false
			for _, field := range []string{r.App, r.Host, r.IP, r.SourceIP, r.Port, r.Target(), r.Device, r.Entry, r.Match(), r.DialPolicy, strings.Join(r.Chain, " ")} {
				if strings.Contains(strings.ToLower(field), q) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		result = append(result, r)
	}
	if f.Order != "" || f.Ascending {
		slices.SortStableFunc(result, func(a, b Record) int {
			if !f.Ascending {
				a, b = b, a
			}
			switch f.Order {
			case "app":
				return strings.Compare(a.App, b.App)
			case "host":
				return strings.Compare(a.Target(), b.Target())
			case "node":
				return strings.Compare(a.Node(), b.Node())
			case "up":
				return cmp.Compare(a.Up, b.Up)
			case "down":
				return cmp.Compare(a.Down, b.Down)
			default:
				return a.Time().Compare(b.Time())
			}
		})
	}
	return result
}

// Export is local, explicit and separate from sharing anonymized evidence.
// JSON avoids spreadsheet interpretation of untrusted process and node names.
func Export(records []Record) ([]byte, error) {
	return json.MarshalIndent(records, "", "  ")
}
