package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func (p platform) bundle() error {
	// Resolve the app module before entering the extracted upstream module.
	// This also works when invoked from scripts/mihomo instead of the root.
	list := exec.Command("go", "list", "-mod=readonly", "-m", "-f", "{{if .Main}}{{.Dir}}{{end}}", "nelan")
	list.Env, list.Stderr = p.env(), os.Stderr
	data, err := list.Output()
	if err != nil {
		return fmt.Errorf("locate nelan module: %w", err)
	}
	project := strings.TrimSpace(string(data))
	if !filepath.IsAbs(project) {
		return fmt.Errorf("run -bundle inside the nelan module")
	}
	resources := filepath.Join(project, "resources")
	if err := os.MkdirAll(resources, 0o755); err != nil {
		return err
	}
	// MyGo ignores hidden top-level directories. Finish both builds before
	// replacing files, without removing unrelated platform resources.
	stage, err := os.MkdirTemp(resources, ".bundle-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := p.buildMCP(project, stage); err != nil {
		return err
	}
	if err := p.buildCore(filepath.Join(stage, "bin", p.executable("mihomo")), filepath.Join(stage, "mihomo.LICENSE")); err != nil {
		return err
	}
	dest := filepath.Join(resources, p.goos+"-"+p.goarch)
	err = filepath.WalkDir(stage, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(stage, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dest, rel)
		if entry.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		return os.Rename(path, to)
	})
	if err != nil {
		return err
	}
	fmt.Printf("Mihomo %s, nelan-mcp and skills -> %s\n", version, dest)
	return nil
}

func (p platform) buildMCP(project, stage string) error {
	// Only ship the three published documents, never a developer's other
	// skills or files next to them.
	skills, err := os.OpenRoot(filepath.Join(project, "skills"))
	if err != nil {
		return err
	}
	defer skills.Close()
	for _, name := range []string{"nelan-explain-route", "nelan-diagnose-connection", "nelan-review-change"} {
		doc, err := skills.ReadFile(filepath.Join(name, "SKILL.md"))
		if err != nil {
			return err
		}
		dir := filepath.Join(stage, "skills", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), doc, 0o644); err != nil {
			return err
		}
	}
	return p.compile(project, "./cmd/nelan-mcp", filepath.Join(stage, "bin", p.executable("nelan-mcp")), "-ldflags=-s -w -buildid=")
}
