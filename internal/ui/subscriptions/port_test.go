package subscriptions

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	sub "nelan/internal/subscription"
)

func TestSuggestMixedPortRequiresBothLoopbackProtocols(t *testing.T) {
	var probes []string
	unavailable := errors.New("in use")
	port := suggestMixedPort(func(network, address string) error {
		if !strings.HasPrefix(address, "127.0.0.1:") {
			t.Fatal("non-loopback probe")
		}
		probes = append(probes, network+" "+address)
		if address == "127.0.0.1:7890" && network == "udp" || address == "127.0.0.1:7891" && network == "tcp" {
			return unavailable
		}
		return nil
	})
	if port != 7892 || len(probes) != 5 {
		t.Fatal("incorrect selection", port, probes)
	}
	if suggestMixedPort(func(string, string) error { return unavailable }) != 0 {
		t.Fatal("unavailable port suggested")
	}
}

func TestTemplatePortEditorRequiresReview(t *testing.T) {
	f := mount(t, "", sub.Source{Name: "本机测试", Text: pasted})
	f.wait("预览更新")
	f.click("预览更新")
	f.wait("送至工作区审阅")
	f.click("新手模板与选路")
	f.screenshot("port")
	f.click("恢复自动")
	f.typeText("混合端口", "65536")
	f.click("生成候选")
	f.wait("混合端口应为")
	if f.source != "" {
		t.Fatal("invalid port reached approval")
	}
	f.click("恢复自动")
	f.typeText("混合端口", "12467")
	f.click("生成候选")
	f.wait("混合端口 12467")
	if f.source != "" {
		t.Fatal("editing template approved it")
	}
	f.click("送至工作区审阅")
	f.wait("预览更新")
	if !bytes.Contains(f.raw, []byte("mixed-port: 12467")) || f.source == "" {
		t.Fatal("missing port or staging token")
	}
	if err := f.lib.Complete(f.source, f.raw); err != nil {
		t.Fatal(err)
	}
	c, err := f.lib.Load()
	if err != nil || c.Pending != nil || len(c.Links) != 2 {
		t.Fatal("approval lost source baseline", err)
	}
}
