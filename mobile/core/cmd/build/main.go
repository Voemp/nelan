// Command build packages the native Go library for an authorized VPN service.
// Run in mobile/core. Build tools run on the host, never on the phone.
package main

import (
	"crypto/sha256"
	"debug/elf"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/mod/sumdb/dirhash"
)

const (
	module        = "github.com/metacubex/mihomo"
	version       = "v1.19.36"
	sum           = "h1:5HTrhw5wjyQJP2QHD/e2lM1KfPJjlOnXpr3sbbjLDxU="
	archiveSHA256 = "c7ed4e2c6f0d71386a179a83b497b32feb7dd5dfad6363b85cee191e96499d5d"
)

type target struct {
	os, arch, sdk, mode, file, dir string
	cc                             string
	appleClang                     string
	appleFlags                     []string
}

func main() {
	platform := flag.String("target", "android", "android, ios (device), or iossimulator")
	arch := flag.String("arch", "arm64", "arm64 or amd64 (Android/simulator)")
	out := flag.String("out", "", "output directory (defaults to build/<target>/<ABI>)")
	api := flag.Int("api", 26, "Android API level")
	flag.Parse()
	t, err := selectTarget(*platform, *arch)
	if err == nil {
		err = t.compiler(*api)
	}
	if err == nil {
		err = t.build(*out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func selectTarget(platform, arch string) (target, error) {
	t := target{os: platform, arch: arch}
	if arch != "arm64" && arch != "amd64" {
		return t, errors.New("unsupported architecture")
	}
	switch platform {
	case "android":
		abi := map[string]string{"arm64": "arm64-v8a", "amd64": "x86_64"}[arch]
		t.mode, t.file, t.dir = "c-shared", "libnelan.so", filepath.Join("build", platform, abi)
	case "ios", "iossimulator":
		if platform == "ios" && arch != "arm64" {
			return t, errors.New("iOS device builds require arm64")
		}
		t.os, t.mode, t.file, t.dir = "ios", "c-archive", "libnelan.a", filepath.Join("build", platform, arch)
		t.sdk = map[string]string{"ios": "iphoneos", "iossimulator": "iphonesimulator"}[platform]
	default:
		return t, errors.New("unsupported mobile target")
	}
	return t, nil
}

func ndkDir() string {
	for _, key := range []string{"ANDROID_NDK_HOME", "ANDROID_NDK_ROOT"} {
		if v := os.Getenv(key); v != "" {
			return v
		}
	}
	roots := []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT")}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		roots = append(roots, filepath.Join(local, "Android", "Sdk"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, "Library", "Android", "sdk"), filepath.Join(home, "Android", "Sdk"))
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		dirs, _ := filepath.Glob(filepath.Join(root, "ndk", "*", "toolchains", "llvm"))
		if len(dirs) > 0 {
			slices.Sort(dirs)
			return filepath.Dir(filepath.Dir(dirs[len(dirs)-1]))
		}
	}
	return ""
}

// Quote an individual argument for Go's CC parser (not a shell command).
func quoted(v string) string { return `"` + filepath.ToSlash(v) + `"` }

func (t *target) compiler(api int) error {
	if t.os == "android" {
		if api < 21 {
			return errors.New("64-bit Android requires API 21 or newer")
		}
		ndk := ndkDir()
		if ndk == "" {
			return errors.New("set ANDROID_NDK_HOME to an installed Android NDK")
		}
		triple := map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[t.arch]
		cc := fmt.Sprintf("%s-linux-android%d-clang", triple, api)
		if runtime.GOOS == "windows" {
			cc += ".cmd"
		}
		path := filepath.Join(ndk, "toolchains", "llvm", "prebuilt", runtime.GOOS+"-x86_64", "bin", cc)
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("Android NDK compiler: %w", err)
		}
		t.cc = quoted(path)
		return nil
	}
	if runtime.GOOS != "darwin" {
		return errors.New("iOS archives require macOS, Xcode and a selected iOS SDK")
	}
	sdkPath, err := exec.Command("xcrun", "--sdk", t.sdk, "--show-sdk-path").Output()
	if err != nil {
		return fmt.Errorf("locating Xcode SDK %s: %w", t.sdk, err)
	}
	clang, err := exec.Command("xcrun", "--sdk", t.sdk, "--find", "clang").Output()
	if err != nil {
		return fmt.Errorf("locating Xcode clang: %w", err)
	}
	targetPlatform := "ios"
	if t.sdk == "iphonesimulator" {
		targetPlatform = "ios-simulator"
	}
	arch := map[string]string{"arm64": "arm64", "amd64": "x86_64"}[t.arch]
	t.appleClang = strings.TrimSpace(string(clang))
	t.appleFlags = []string{"-arch", arch, "-isysroot", strings.TrimSpace(string(sdkPath)),
		"-m" + targetPlatform + "-version-min=15.0", "-fapplication-extension"}
	t.cc = quoted(t.appleClang)
	for _, flag := range t.appleFlags {
		t.cc += " " + quoted(flag)
	}
	return nil
}

func goCommand(args ...string) *exec.Cmd {
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GO111MODULE=on")
	cmd.Stderr = os.Stderr
	return cmd
}

// Check both the exact archive used by scripts/mihomo and the extracted
// source that the Go compiler will actually read. Never edit the root module.
func verifiedSource() (string, error) {
	info, err := goCommand("list", "-mod=readonly", "-m", "-json", module).Output()
	if err != nil {
		return "", err
	}
	var selected struct {
		Path, Version, Sum string
		Replace            json.RawMessage
	}
	if json.Unmarshal(info, &selected) != nil || selected.Path != module || selected.Version != version || selected.Sum != sum || len(selected.Replace) != 0 {
		return "", errors.New("unexpected Mihomo dependency or replacement")
	}
	data, err := goCommand("mod", "download", "-json", module+"@"+version).Output()
	if err != nil {
		return "", err
	}
	var source struct{ Zip, Dir, Sum string }
	if json.Unmarshal(data, &source) != nil || source.Sum != sum {
		return "", errors.New("Mihomo module checksum mismatch")
	}
	f, err := os.Open(source.Zip)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != archiveSHA256 {
		return "", errors.New("Mihomo source archive checksum mismatch")
	}
	actual, err := dirhash.HashDir(source.Dir, module+"@"+version, dirhash.Hash1)
	if err != nil || actual != sum {
		return "", errors.New("Mihomo extracted source checksum mismatch")
	}
	return source.Dir, nil
}

func (t target) verifyLibrary(path string) error {
	if t.os == "ios" {
		// Link the public-header consumer against the exact SDK and archive.
		// This is a link check only. Do not sign, install or run anything.
		args := append(slices.Clone(t.appleFlags), "-std=c11", "-Iinclude", "cmd/nelan/testdata/smoke.c",
			path, "-framework", "CoreFoundation", "-framework", "Security", "-lresolv",
			"-o", filepath.Join(filepath.Dir(path), "link-check"))
		clang := exec.Command(t.appleClang, args...)
		clang.Stderr = os.Stderr
		return clang.Run()
	}
	f, err := elf.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	expected := map[string]elf.Machine{"arm64": elf.EM_AARCH64, "amd64": elf.EM_X86_64}[t.arch]
	if f.Type != elf.ET_DYN || f.Class != elf.ELFCLASS64 || f.Machine != expected {
		return errors.New("wrong Android shared library architecture or format")
	}
	soname, err := f.DynString(elf.DT_SONAME)
	if err != nil || !slices.Equal(soname, []string{t.file}) {
		return errors.New("unexpected Android SONAME")
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_LOAD && (p.Align < 16384 || p.Vaddr%16384 != p.Off%16384) {
			return errors.New("Android ELF load segment lacks 16 KiB alignment")
		}
	}
	symbols, err := f.DynamicSymbols()
	if err != nil {
		return err
	}
	for _, name := range []string{"NelanCall", "NelanFree", "NelanSetProtect", "NelanReadPacket", "NelanWritePacket"} {
		if !slices.ContainsFunc(symbols, func(s elf.Symbol) bool {
			return s.Name == name && s.Section != elf.SHN_UNDEF && elf.ST_BIND(s.Info) == elf.STB_GLOBAL
		}) {
			return fmt.Errorf("missing Android ABI export %s", name)
		}
	}
	return nil
}

func (t target) build(out string) error {
	if out == "" {
		out = t.dir
	}
	if _, err := os.Stat("include/nelan.h"); err != nil {
		return errors.New("run this command in mobile/core")
	}
	source, err := verifiedSource()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(out, ".nelan-library-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	ldflags := "-s -w -buildid= -X " + module + "/constant.Version=" + version
	if t.os == "android" {
		ldflags += " -extldflags=-Wl,-soname,libnelan.so,-z,max-page-size=16384"
	}
	cmd := goCommand("build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags=with_gvisor", "-buildmode="+t.mode,
		"-ldflags="+ldflags, "-o", filepath.Join(stage, t.file), "./cmd/nelan")
	cmd.Env = append(cmd.Env, "CGO_ENABLED=1", "GOOS="+t.os, "GOARCH="+t.arch, "CC="+t.cc)
	cmd.Stdout = os.Stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("link mobile library: %w", err)
	}
	if err := t.verifyLibrary(filepath.Join(stage, t.file)); err != nil {
		return fmt.Errorf("verify mobile library: %w", err)
	}
	for dst, src := range map[string]string{"nelan.h": "include/nelan.h", "mihomo.LICENSE": filepath.Join(source, "LICENSE")} {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stage, dst), data, 0644); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(stage, dst), filepath.Join(out, dst)); err != nil {
			return err
		}
	}
	if err := os.Rename(filepath.Join(stage, t.file), filepath.Join(out, t.file)); err != nil {
		return err
	}
	fmt.Printf("Mihomo %s %s/%s -> %s\n", version, t.os, t.arch, filepath.Join(out, t.file))
	return nil
}
