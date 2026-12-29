// Command mihomo builds the desktop sidecar from a pinned, verified upstream
// source archive, independently of nelan's module graph.
package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

const (
	module  = "github.com/metacubex/mihomo"
	version = "v1.19.36" // refs/tags/v1.19.36, d3dadabf36a8bc9b957f3b023e2b41d47cc17cd0
	// SHA-256 of the Go module zip, verified against the Go checksum database
	// (h1:5HTrhw5wjyQJP2QHD/e2lM1KfPJjlOnXpr3sbbjLDxU=).
	archiveSHA256 = "c7ed4e2c6f0d71386a179a83b497b32feb7dd5dfad6363b85cee191e96499d5d"
)

func main() {
	target := flag.String("os", runtime.GOOS, "target GOOS")
	arch := flag.String("arch", runtime.GOARCH, "target GOARCH")
	output := flag.String("o", "", "output file (default build/mihomo[.exe])")
	bundle := flag.Bool("bundle", false, "prepare MyGo platform resources including the upstream license")
	flag.Parse()
	if *bundle {
		if *output != "" {
			fmt.Fprintln(os.Stderr, "-bundle and -o cannot be combined")
			os.Exit(2)
		}
		switch *target {
		case "windows", "linux", "darwin":
		default:
			fmt.Fprintln(os.Stderr, "unsupported desktop OS")
			os.Exit(2)
		}
		if *arch != "amd64" && *arch != "arm64" {
			fmt.Fprintln(os.Stderr, "unsupported desktop architecture")
			os.Exit(2)
		}
		*output = filepath.Join("resources", *target+"-"+*arch, "bin", "mihomo")
		if *target == "windows" {
			*output += ".exe"
		}
	}
	if *output == "" {
		*output = filepath.Join("build", "mihomo")
		if *target == "windows" {
			*output += ".exe"
		}
	}
	if err := build(*target, *arch, *output, *bundle); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func build(target, arch, output string, bundle bool) error {
	out, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "nelan-mihomo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	env := append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GO111MODULE=on", "CGO_ENABLED=0",
		"GOOS="+target, "GOARCH="+arch)
	fetch := exec.Command("go", "mod", "download", "-json", module+"@"+version)
	fetch.Dir, fetch.Env, fetch.Stderr = work, env, os.Stderr
	data, err := fetch.Output()
	var mod struct{ Zip, Error string }
	if json.Unmarshal(data, &mod) != nil || err != nil || mod.Zip == "" {
		return fmt.Errorf("download %s@%s failed (%v) %s", module, version, err, mod.Error)
	}
	// Read the checked bytes directly, never the mutable extracted module cache.
	if err := extract(mod.Zip, work); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	if bundle {
		license, err := os.ReadFile(filepath.Join(work, "LICENSE"))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(filepath.Dir(out)), "mihomo.LICENSE"), license, 0o644); err != nil {
			return err
		}
	}
	// Use upstream's go.mod (including replaces), go.sum and release build tag.
	cmd := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
		"-tags=with_gvisor", "-ldflags=-s -w -buildid= -X "+module+"/constant.Version="+version, "-o", out, ".")
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = work, env, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build mihomo: %w", err)
	}
	fmt.Printf("Mihomo %s %s/%s -> %s\n", version, target, arch, out)
	return nil
}

func extract(path, dest string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != archiveSHA256 {
		return fmt.Errorf("refusing unverified %s@%s source archive", module, version)
	}
	z, err := zip.NewReader(f, size)
	if err != nil {
		return err
	}
	src, err := fs.Sub(z, module+"@"+version)
	if err != nil {
		return err
	}
	return os.CopyFS(dest, src)
}
