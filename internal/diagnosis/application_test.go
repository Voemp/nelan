package diagnosis

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSymptomsAndSocketSamplesCannotProveCauses(t *testing.T) {
	scope := exampleScope()
	for _, tc := range []struct{ symptom, needle string }{
		{Missing, "短连接"}, {UWP, "系统拒绝事件"}, {Loopback, "暂停主动重试"},
		{Accelerator, "对局 UDP"}, {DNS, "地址重写"}, {Timeout, "最后成功"},
		{Remote, "跨设备关联标识"}, {"unknown", "其他进程"},
	} {
		t.Run(tc.symptom, func(t *testing.T) {
			for _, obs := range []Observation{
				{}, {Scope: scope, Phase: Unavailable},
				{Scope: scope, Phase: Expired, Samples: 30},
				{Scope: scope, Phase: Stopped, Hits: 12, Samples: 12, LastState: Established, LastHit: time.Unix(500, 0)},
			} {
				p := AnalyzeApplication(scope, tc.symptom, obs)
				if p.FirstFailure != "" || p.Reachability != ResponseUnknown || p.Route.Verdict != RouteUnknown || len(p.Next) == 0 {
					t.Fatalf("false diagnosis: %+v", p)
				}
				marshaled, _ := json.Marshal(p)
				if !strings.Contains(string(marshaled), tc.needle) || !strings.Contains(p.Experiment, "无需修改 YAML") {
					t.Errorf("missing advice: %+v", p)
				}
				facts := strings.Join(p.Facts, "")
				for _, accusation := range []string{"隔离", "冲突", "回送", "未发请求", "绕过", "丢包", "超时", "重复接管", "已发送"} {
					if strings.Contains(facts, accusation) {
						t.Fatalf("symptom became a fact: %s", facts)
					}
				}
				if obs.Hits > 0 && (!strings.Contains(facts, "正常本机代理") || p.Source.At != obs.LastHit) {
					t.Fatalf("missing positive and limited evidence: %+v", p)
				}
			}
		})
	}
}

func TestDifferentInstanceOrPeerIsNotCorrelated(t *testing.T) {
	scope := exampleScope()
	obs := Observation{Scope: scope, Phase: Stopped, Hits: 1, Samples: 1}
	changed := scope
	changed.App.Created++
	if p := AnalyzeApplication(changed, Missing, obs); strings.Contains(p.LastConfirmed, "套接字") {
		t.Fatal("reused PID")
	}
	changed = scope
	changed.Target = netip.MustParseAddrPort("127.0.0.1:1234")
	if p := AnalyzeApplication(changed, Loopback, obs); strings.Contains(p.LastConfirmed, "套接字") {
		t.Fatal("other peer")
	}
}

func TestOnlyAllowlistedCodesAreShared(t *testing.T) {
	r := failedRecord()
	r.Reason = "域名解析失败"
	p := Analyze(r, "private")
	data, err := json.Marshal(p.Codes)
	if err != nil || !slices.Contains(p.Codes.Facts, "route_mismatch") ||
		!slices.Contains(p.Codes.Facts, "dns_failed") || !slices.Contains(p.Codes.Next, "check_dns") {
		t.Fatal(p.Codes)
	}
	for _, private := range []string{r.Device, r.ID, r.Host, r.Reason, r.Version, "private", "DIRECT"} {
		if strings.Contains(string(data), private) {
			t.Fatalf("leaked %q in %s", private, data)
		}
	}
}
