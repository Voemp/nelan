// Command mihomo builds the pinned upstream core and, with -bundle, prepares
// MyGo's platform resources including nelan's own stdio helper and skills.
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
	bundle := flag.Bool("bundle", false, "prepare MyGo resources: mihomo, its license, nelan-mcp and skills")
	flag.Parse()
	p := platform{*target, *arch}
	var err error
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
		err = p.bundle()
	} else {
		if *output == "" {
			*output = filepath.Join("build", p.executable("mihomo"))
		}
		err = p.buildCore(*output, "")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type platform struct{ goos, goarch string }

func (p platform) executable(name string) string {
	if p.goos == "windows" {
		return name + ".exe"
	}
	return name
}

func (p platform) env() []string {
	// A nonempty GOFLAGS overrides even flags saved by go env -w. In
	// particular, the desktop's -H windowsgui must not reach the stdio helper.
	return append(os.Environ(), "GOFLAGS=-trimpath", "GOWORK=off", "GO111MODULE=on", "CGO_ENABLED=0",
		"GOOS="+p.goos, "GOARCH="+p.goarch, "GOAMD64=v1", "GOARM64=v8.0")
}

func (p platform) compile(dir, pkg, out string, flags ...string) error {
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	args := append([]string{"build", "-mod=readonly", "-buildvcs=false", "-o", out}, flags...)
	cmd := exec.Command("go", append(args, pkg)...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, p.env(), os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build %s: %w", filepath.Base(out), err)
	}
	if p.goos != "windows" {
		return os.Chmod(out, 0o755)
	}
	return nil
}

func (p platform) buildCore(output, licensePath string) error {
	out, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "nelan-mihomo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	if err := p.download(work, work, module+"@"+version, archiveSHA256); err != nil {
		return err
	}
	if p.goos == "linux" {
		if err := p.prepareLinuxRules(work); err != nil {
			return err
		}
	}
	if licensePath != "" {
		license, err := os.ReadFile(filepath.Join(work, "LICENSE"))
		if err != nil {
			return err
		}
		if err := os.WriteFile(licensePath, license, 0o644); err != nil {
			return err
		}
	}
	// Keep the upstream dependency versions, go.sum and release build tag.
	if err := p.compile(work, ".", out, "-tags=with_gvisor", "-ldflags=-s -w -buildid= -X "+module+"/constant.Version="+version); err != nil {
		return err
	}
	if licensePath == "" {
		fmt.Printf("Mihomo %s %s/%s -> %s\n", version, p.goos, p.goarch, out)
	}
	return nil
}

func (p platform) download(work, dest, spec, digest string) error {
	fetch := exec.Command("go", "mod", "download", "-json", spec)
	fetch.Dir, fetch.Env, fetch.Stderr = work, p.env(), os.Stderr
	data, err := fetch.Output()
	var mod struct{ Zip, Error string }
	if json.Unmarshal(data, &mod) != nil || err != nil || mod.Zip == "" {
		return fmt.Errorf("download %s failed (%v) %s", spec, err, mod.Error)
	}
	// Read checked bytes directly, never the mutable extracted module cache.
	return extract(mod.Zip, dest, spec, digest)
}

func extract(path, dest, spec, digest string) error {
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
	if fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return fmt.Errorf("refusing unverified %s source archive", spec)
	}
	z, err := zip.NewReader(f, size)
	if err != nil {
		return err
	}
	src, err := fs.Sub(z, spec)
	if err != nil {
		return err
	}
	return os.CopyFS(dest, src)
}
