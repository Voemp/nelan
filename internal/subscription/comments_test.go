package subscription

import (
	"strings"
	"testing"
)

func TestKeepUnrelatedCommentsOnRemoval(t *testing.T) {
	raw := "proxies:\n  - {name: a, type: ss}\n  # 不受管理\n  - {name: 手写, type: ss}\n"
	orig := mustDoc(t, raw)
	want := clone(orig)
	proxies := value(want, "proxies")
	proxies.Content = proxies.Content[1:]
	out, err := editYAML([]byte(raw), orig, want)
	if err != nil || string(out) != strings.Replace(raw, "  - {name: a, type: ss}\n", "", 1) {
		t.Fatalf("%s %v", out, err)
	}
}
