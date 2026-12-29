package subscription

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// The pipeline is an allow-listed, non-recursive language over one source.
// No environment, clock, files, network, external interpreter or callbacks
// are exposed. Rules come from the user's source settings, never the feed.
//
// keep <regexp> / drop <regexp> / clean / rename <regexp> => <replacement>
// map <input-key> => <output-key> / set <key>=<value> / dedupe / sort asc|desc
// when <regexp> : <rename, clean, map, set or drop instruction>
type instruction struct {
	op, key, arg       string
	condition, pattern *regexp.Regexp
}

var (
	keyPattern   = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")
	labelPattern = regexp.MustCompile("^(?:\\s*(?:\\[[^\\]]*\\]|【[^】]*】)\\s*)+")
)

func compile(script string) ([]instruction, error) {
	if len(script) > 8192 {
		return nil, errors.New("脚本不能超过 8 KiB")
	}
	var plan []instruction
	lineNo := 0
	for text := range strings.Lines(script) {
		lineNo++
		line := strings.TrimSpace(text)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(plan) >= 32 {
			return nil, errors.New("每个来源最多使用 32 步处理")
		}
		bad := fmt.Errorf("处理脚本第 %d 行无效，请检查指令、字段或正则", lineNo)
		if len(line) > 1024 {
			return nil, bad
		}
		var step instruction
		var err error
		if rule, ok := strings.CutPrefix(line, "when "); ok {
			pattern, body, ok := strings.Cut(rule, " : ")
			if !ok || pattern == "" {
				return nil, bad
			}
			step.condition, err = regexp.Compile(pattern)
			if err != nil {
				return nil, bad
			}
			line = strings.TrimSpace(body)
		}
		op, arg, _ := strings.Cut(line, " ")
		step.op, step.arg = op, strings.TrimSpace(arg)
		switch op {
		case "keep", "drop":
			if step.arg == "" {
				return nil, bad
			}
			step.pattern, err = regexp.Compile(step.arg)
		case "rename", "map":
			k, v, ok := strings.Cut(arg, "=>")
			if !ok {
				return nil, bad
			}
			step.key, step.arg = strings.TrimSpace(k), strings.TrimSpace(v)
			if op == "rename" {
				if step.key == "" {
					return nil, bad
				}
				step.pattern, err = regexp.Compile(step.key)
			} else if !keyPattern.MatchString(step.key) || !allowedField(step.arg) || step.key == "name" || step.key == "type" {
				return nil, bad
			}
		case "set":
			k, v, ok := strings.Cut(arg, "=")
			step.key, step.arg = strings.TrimSpace(k), strings.TrimSpace(v)
			if !ok || !allowedField(step.key) || !validName(step.arg) {
				return nil, bad
			}
			switch step.key {
			case "udp", "tfo", "mptcp", "tls", "skip-cert-verify":
				if step.arg != "true" && step.arg != "false" {
					return nil, bad
				}
			case "port":
				p, e := strconv.Atoi(step.arg)
				if e != nil || p < 1 || p > 65535 {
					return nil, bad
				}
			}
		case "sort":
			if step.condition != nil || (step.arg != "asc" && step.arg != "desc") {
				return nil, bad
			}
		case "dedupe", "clean":
			if step.arg != "" || (op == "dedupe" && step.condition != nil) {
				return nil, bad
			}
		default:
			return nil, bad
		}
		if err != nil {
			return nil, bad
		}
		plan = append(plan, step)
	}
	return plan, nil
}

func allowedField(key string) bool {
	switch key {
	case "server", "port", "udp", "tfo", "mptcp", "tls", "skip-cert-verify", "sni", "servername", "client-fingerprint", "network", "dialer-proxy", "ip-version", "interface-name", "cipher", "password", "username", "uuid":
		return true
	}
	return false
}

// Step reports one operation, in execution order. Examples contain names only.
type Step struct {
	Operation, Example, Excluded string
	In, Out                      int
}

type Report struct {
	ID, Name, Format, Version string
	Usage                     Usage
	Steps                     []Step
	Input, Output             int
	Names                     []string
	Insecure                  int
}

type item struct {
	raw      *yaml.Node
	node     *yaml.Node
	original int
}

type processed struct {
	source Source
	input  feed
	items  []item
}

// Batch retains the fetched input in memory while choices are reviewed.
// Replanning a conflict must not fetch a different remote version.
type Batch struct {
	Reports []Report
	feeds   []processed
}

// Prepare processes sources in the order supplied. A failed source aborts
// this batch, never becoming an implicit request to delete its old nodes.
func Prepare(ctx context.Context, sources []Source, client *http.Client) (*Batch, error) {
	if len(sources) == 0 || len(sources) > 64 {
		return nil, errors.New("请选择 1 至 64 个来源")
	}
	batch := &Batch{}
	seen := map[string]bool{}
	size, count := 0, 0
	for _, s := range sources {
		if seen[s.ID] {
			return nil, errors.New("同一来源不能重复加入")
		}
		seen[s.ID] = true
		data, u, err := readSource(ctx, s, client)
		if err != nil {
			return nil, fmt.Errorf("%s · %w", safeLabel(s.Name), err)
		}
		size += len(data)
		if size > 16<<20 {
			return nil, errors.New("所选订阅合计超过 16 MiB，请分批处理")
		}
		in, err := parse(data)
		if err != nil {
			return nil, fmt.Errorf("%s · %w", safeLabel(s.Name), err)
		}
		count += len(in.nodes)
		if count > maxNodes {
			return nil, errors.New("每批最多处理 10,000 个节点")
		}
		p, steps, err := process(ctx, s, in)
		if err != nil {
			return nil, fmt.Errorf("%s · %w", safeLabel(s.Name), err)
		}
		rep := Report{ID: s.ID, Name: s.Name, Version: digest(data), Format: in.kind, Steps: steps, Usage: u, Input: len(in.nodes), Output: len(p.items)}
		for _, it := range p.items {
			rep.Names = append(rep.Names, field(it.node, "name"))
			if strings.EqualFold(field(it.node, "skip-cert-verify"), "true") {
				rep.Insecure++
			}
		}
		batch.feeds = append(batch.feeds, p)
		batch.Reports = append(batch.Reports, rep)
	}
	return batch, nil
}

func safeLabel(s string) string {
	if !validName(s) || strings.Contains(s, "://") {
		return "订阅来源"
	}
	return s
}

func process(ctx context.Context, s Source, in feed) (processed, []Step, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p := processed{source: s, input: in}
	plan, err := compile(s.Pipeline)
	if err != nil {
		return p, nil, err
	}
	for i, n := range in.nodes {
		p.items = append(p.items, item{n, clone(n), i})
	}
	var steps []Step
	for _, ins := range plan {
		stat := Step{Operation: ins.op, In: len(p.items)}
		if ins.op == "sort" {
			slices.SortStableFunc(p.items, func(a, b item) int {
				c := strings.Compare(field(a.node, "name"), field(b.node, "name"))
				if ins.arg == "desc" {
					return -c
				}
				return c
			})
		}
		seen := map[string]bool{}
		out := p.items[:0]
		for _, it := range p.items {
			if err := ctx.Err(); err != nil {
				return p, nil, err
			}
			n := it.node
			name := field(n, "name")
			drop := ""
			if ins.condition == nil || ins.condition.MatchString(name) {
				switch ins.op {
				case "keep":
					if !ins.pattern.MatchString(name) {
						drop = "未匹配保留条件"
					}
				case "drop":
					if ins.pattern.MatchString(name) {
						drop = "匹配排除条件"
					}
				case "clean":
					put(n, "name", strings.Join(strings.Fields(labelPattern.ReplaceAllString(name, "")), " "))
				case "rename":
					renamed, err := rename(name, ins)
					if err != nil {
						return p, nil, err
					}
					put(n, "name", renamed)
				case "map":
					if src := value(n, ins.key); src != nil && ins.key != ins.arg {
						if src.Kind != yaml.ScalarNode || value(n, ins.arg) != nil {
							return p, nil, errors.New("映射要求源字段为标量，目标字段不存在")
						}
						for j := 0; j < len(n.Content); j += 2 {
							if n.Content[j].Value == ins.key {
								n.Content[j] = str(ins.arg)
								break
							}
						}
					}
				case "set":
					switch ins.key {
					case "udp", "tfo", "mptcp", "tls", "skip-cert-verify":
						put(n, ins.key, ins.arg == "true")
					case "port":
						port, _ := strconv.Atoi(ins.arg)
						put(n, ins.key, port)
					default:
						put(n, ins.key, ins.arg)
					}
				case "dedupe":
					id := fingerprint(n, true)
					if seen[id] {
						drop = "节点字段重复"
					}
					seen[id] = true
				}
			}
			if drop != "" {
				if stat.Excluded == "" {
					stat.Excluded = safeLabel(name) + " · " + drop
				}
				continue
			}
			next := field(n, "name")
			if !validName(next) {
				return p, nil, errors.New("处理后的节点名称为空、过长或含控制字符")
			}
			if stat.Example == "" || (name != next && !strings.Contains(stat.Example, " → ")) {
				stat.Example = safeLabel(name)
				if name != next {
					stat.Example += " → " + safeLabel(next)
				}
			}
			out = append(out, it)
		}
		p.items = out
		stat.Out = len(out)
		steps = append(steps, stat)
	}
	return p, steps, ctx.Err()
}

func rename(name string, ins instruction) (string, error) {
	// Bound both the number of matches and growth from capture expansion.
	out := []byte{}
	last := 0
	for _, match := range ins.pattern.FindAllStringSubmatchIndex(name, -1) {
		out = append(out, name[last:match[0]]...)
		out = ins.pattern.ExpandString(out, ins.arg, name, match)
		if len(out) > maxName {
			return "", errors.New("重命名后的节点名称过长")
		}
		last = match[1]
	}
	return string(out) + name[last:], nil
}
