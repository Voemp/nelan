package main

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"debug/pe"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRefuseDifferentArchiveBeforeExtraction(t *testing.T) {
	input := filepath.Join(t.TempDir(), "input.zip")
	if err := os.WriteFile(input, []byte("a different build"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := extract(input, dest, module+"@"+version, archiveSHA256); err == nil || !strings.Contains(err.Error(), "unverified") {
		t.Fatalf("expected digest mismatch, got %v", err)
	}
	if files, err := os.ReadDir(dest); err != nil || len(files) != 0 {
		t.Fatalf("destination changed: %v, %v", files, err)
	}
}

func TestLinuxRulePatchRequiresPinnedDependencies(t *testing.T) {
	project := t.TempDir()
	mod := []byte("module core\nrequire github.com/metacubex/sing-tun v1.0.0\n")
	path := filepath.Join(project, "go.mod")
	if err := os.WriteFile(path, mod, 0600); err != nil {
		t.Fatal(err)
	}
	if err := (platform{"linux", "amd64"}).prepareLinuxRules(project); err == nil || !strings.Contains(err.Error(), "dependency mismatch") {
		t.Fatal("accepted unknown TUN backend", err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(mod, got) {
		t.Fatal("changed unverified dependencies", err)
	}
	if patchTUN("package tun") != "" {
		t.Fatal("accepted unknown cleanup implementation")
	}
}

func TestBundleRequiresAllSkillsBeforeReplacingResources(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile("go.mod", []byte("module nelan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nelan-explain-route", "nelan-diagnose-connection"} {
		dir := filepath.Join("skills", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := (platform{"windows", "arm64"}).bundle(); err == nil || !strings.Contains(err.Error(), "nelan-review-change") {
		t.Fatalf("expected missing skill, got %v", err)
	}
	if files, err := os.ReadDir("resources"); err != nil || len(files) != 0 {
		t.Fatalf("partial resources: %v, %v", files, err)
	}
}

func TestBundledMCP(t *testing.T) {
	project, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	// Build the real command from a different working directory. This must
	// use nelan's go.mod, and must not fetch or build the upstream core.
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", filepath.Join(t.TempDir(), "absent.work"))
	t.Setenv("GOFLAGS", "-ldflags=-H=windowsgui")
	t.Setenv("NELAN_CONFIG_DIR", t.TempDir())
	t.Setenv("NELAN_MCP_SESSION", "")
	p := platform{runtime.GOOS, runtime.GOARCH}
	stage := t.TempDir()
	if err := p.buildMCP(project, stage); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nelan-explain-route", "nelan-diagnose-connection", "nelan-review-change"} {
		path := filepath.Join("skills", name, "SKILL.md")
		want, err := os.ReadFile(filepath.Join(project, path))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(stage, path)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("bundled %s differs from source: %v", path, err)
		}
	}
	bin := filepath.Join(stage, "bin", "nelan-mcp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
		file, err := pe.Open(bin)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if header, ok := file.OptionalHeader.(*pe.OptionalHeader64); !ok || header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
			t.Fatal("nelan-mcp must be a console executable")
		}
	} else if info, err := os.Stat(bin); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("executable permissions: %v, %v", info, err)
	}
	info, err := buildinfo.ReadFile(bin)
	if err != nil || info.Path != "nelan/cmd/nelan-mcp" {
		t.Fatalf("wrong helper: %v, %v", info, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
`)
	out, err := cmd.CombinedOutput()
	lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
	var list struct {
		Result struct{ Tools []json.RawMessage }
	}
	if err != nil || len(lines) != 2 || !json.Valid(lines[0]) || json.Unmarshal(lines[1], &list) != nil || len(list.Result.Tools) != 7 {
		t.Fatalf("stdio handshake and tool list: %s, %v", out, err)
	}
}
