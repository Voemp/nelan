// Command android builds the core and its JNI adapter for MyGo without adb.
// Run from the repository root with go run ./mobile/android -arch arm64.
package main

import (
	"archive/zip"
	"debug/elf"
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
)

type target struct {
	abi, triple string
	machine     elf.Machine
}

var targets = map[string]target{
	"arm64": {"arm64-v8a", "aarch64-linux-android26", elf.EM_AARCH64},
	"amd64": {"x86_64", "x86_64-linux-android26", elf.EM_X86_64},
}

func main() {
	arch := flag.String("arch", "arm64", "Go architecture (arm64 or amd64)")
	flag.Parse()
	if err := build(*arch); err != nil {
		fmt.Fprintln(os.Stderr, "android:", err)
		os.Exit(1)
	}
}

func build(arch string) error {
	t, ok := targets[arch]
	if !ok {
		return fmt.Errorf("unsupported -arch %q (choose arm64 or amd64)", arch)
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	android := filepath.Join(root, "mobile", "android")
	core := filepath.Join(root, "mobile", "core")
	if _, err := os.Stat(filepath.Join(core, "include", "nelan.h")); err != nil {
		return fmt.Errorf("run from the repository root with mobile/core present: %w", err)
	}
	ndk, err := findNDK()
	if err != nil {
		return err
	}
	env := append(os.Environ(), "ANDROID_NDK_HOME="+ndk)
	if err := run(core, env, "go", "run", "./cmd/build", "-target", "android", "-arch", arch); err != nil {
		return err
	}

	// A private staging tree avoids picking up an old .so of another ABI.
	stage, err := os.MkdirTemp("", "nelan-jni-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	dir := filepath.Join(stage, t.abi)
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	src := filepath.Join(core, "build", "android", t.abi, "libnelan.so")
	if err := copyFile(src, filepath.Join(dir, "libnelan.so")); err != nil {
		return err
	}
	if err := linkJNI(ndk, android, filepath.Join(core, "include"), dir, t); err != nil {
		return err
	}
	out := filepath.Join(android, "build", arch)
	env = append(env, "NELAN_ANDROID_LIBS="+stage)
	if err := run(root, env, "go", "tool", "mygo", "build", "-platform", "android/"+arch, "-o", out); err != nil {
		return err
	}
	for _, ext := range []string{".apk", ".aab"} {
		files, err := filepath.Glob(filepath.Join(out, "android", "*"+ext))
		if err != nil || len(files) == 0 {
			return fmt.Errorf("no %s in %s/android", ext, out)
		}
		for _, file := range files {
			if err := checkPackage(file, t); err != nil {
				return err
			}
			fmt.Println("verified", file)
		}
	}
	return nil
}

func findNDK() (string, error) {
	for _, key := range []string{"ANDROID_NDK_HOME", "ANDROID_NDK_ROOT"} {
		if dir := os.Getenv(key); dir != "" {
			return filepath.Abs(dir)
		}
	}
	home, _ := os.UserHomeDir()
	for _, sdk := range []string{
		os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"),
		filepath.Join(home, "Library", "Android", "sdk"),
		filepath.Join(home, "Android", "Sdk"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Android", "Sdk"),
	} {
		if sdk == "" {
			continue
		}
		dirs, _ := filepath.Glob(filepath.Join(sdk, "ndk", "*"))
		var newest string
		var latest [3]int
		for _, dir := range dirs {
			var version [3]int
			if _, err := fmt.Sscanf(filepath.Base(dir), "%d.%d.%d", &version[0], &version[1], &version[2]); err != nil {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, "source.properties")); err == nil &&
				(newest == "" || slices.Compare(version[:], latest[:]) > 0) {
				newest, latest = dir, version
			}
		}
		if newest != "" {
			return filepath.Abs(newest)
		}
	}
	return "", errors.New("no NDK found, set ANDROID_NDK_HOME to an installed NDK")
}

func clang(ndk string, t target, dir string, args ...string) error {
	name := "clang"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	compilers, _ := filepath.Glob(filepath.Join(ndk, "toolchains", "llvm", "prebuilt", "*", "bin", name))
	if len(compilers) != 1 {
		return fmt.Errorf("expected a single NDK clang under %s", ndk)
	}
	flags := []string{"--target=" + t.triple, "-std=c11", "-D_GNU_SOURCE", "-shared", "-fPIC",
		"-Wall", "-Wextra", "-Werror", "-O2", "-Wl,-z,defs,-z,max-page-size=16384"}
	return run(dir, os.Environ(), compilers[0], append(flags, args...)...)
}

func linkJNI(ndk, android, include, dir string, t target) error {
	lib := filepath.Join(dir, "libnelan_jni.so")
	if err := checkLibrary(filepath.Join(dir, "libnelan.so"), t, "NelanCall", "NelanFree", "NelanSetProtect"); err != nil {
		return err
	}
	err := clang(ndk, t, android, "-fvisibility=hidden", "-Wl,-soname,libnelan_jni.so",
		"-I"+include, "jni/bridge.c", "jni/tun.c", "-L"+dir, "-lnelan", "-o", lib)
	if err != nil {
		return err
	}
	const prefix = "Java_nelan_internal_mobile_androidvpn_CoreJNI_"
	return checkLibrary(lib, t, "JNI_OnLoad", prefix+"call", prefix+"setProtect", prefix+"rootAvailable", prefix+"openRootTun")
}

func checkLibrary(path string, t target, symbols ...string) error {
	f, err := elf.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if f.Type != elf.ET_DYN || f.Machine != t.machine {
		return fmt.Errorf("%s is not a shared library for %s", path, t.abi)
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_LOAD && p.Align < 16384 {
			return fmt.Errorf("%s needs 16 KiB page alignment", path)
		}
	}
	syms, err := f.DynamicSymbols()
	if err != nil {
		return err
	}
	for _, want := range symbols {
		if !slices.ContainsFunc(syms, func(s elf.Symbol) bool {
			return s.Name == want && s.Section != elf.SHN_UNDEF
		}) {
			return fmt.Errorf("%s has no exported %s", path, want)
		}
	}
	if filepath.Base(path) == "libnelan_jni.so" {
		deps, err := f.ImportedLibraries()
		if err != nil || !slices.Contains(deps, "libnelan.so") {
			return fmt.Errorf("JNI adapter must link libnelan.so by name, got %q", deps)
		}
	}
	return nil
}

func checkPackage(path string, t target) error {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer archive.Close()
	prefix := "lib/" + t.abi + "/"
	if strings.HasSuffix(path, ".aab") {
		prefix = "base/" + prefix
	}
	for _, name := range []string{"libmygoapp.so", "libnelan.so", "libnelan_jni.so"} {
		item, err := archive.Open(prefix + name)
		if err != nil {
			return fmt.Errorf("%s is missing %s: %w", path, prefix+name, err)
		}
		item.Close()
	}
	return nil
}

func run(dir string, env []string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: %w", name, err)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
