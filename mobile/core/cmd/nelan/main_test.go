//go:build cgo

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBoundedRequests(t *testing.T) {
	for _, s := range []string{"", "null", `{"op":"stop","typo":"private"}`, `{"op":"snapshot"}{}`, string([]byte{255})} {
		if got := invoke([]byte(s)); got != badRequest {
			t.Fatalf("invalid input accepted %q", got)
		}
	}
	out := invoke([]byte(`{"op":"review","yaml":"# private\nrules: ['MATCH,DIRECT']"}`))
	if !json.Valid([]byte(out)) || !strings.Contains(out, `"ok":true`) || strings.Contains(out, "private") {
		t.Fatal("invalid review projection")
	}
}
