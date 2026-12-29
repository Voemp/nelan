package main

import (
	"archive/zip"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNDKAdapter(t *testing.T) {
	ndk, err := findNDK()
	if err != nil {
		t.Skip(err)
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for arch, target := range targets {
		t.Run(arch, func(t *testing.T) {
			stage := t.TempDir()
			lib := filepath.Join(stage, "libnelan.so")
			if err := clang(ndk, target, dir, "-Wl,-soname,libnelan.so", "testdata/core.c", "-o", lib); err != nil {
				t.Fatal(err)
			}
			if err := linkJNI(ndk, dir, filepath.Join(dir, "testdata"), stage, target); err != nil {
				t.Fatal(err)
			}
			if err := checkLibrary(lib, target, "wrongABI"); err == nil || !strings.Contains(err.Error(), "wrongABI") {
				t.Fatalf("missing export not detected: %v", err)
			}
			for _, other := range targets {
				if other != target && checkLibrary(lib, other) == nil {
					t.Errorf("accepted %s as %s", target.abi, other.abi)
				}
			}
		})
	}
}

func TestPackageContainsEveryLibrary(t *testing.T) {
	target := targets["arm64"]
	for _, ext := range []string{".apk", ".aab"} {
		for _, complete := range []bool{true, false} {
			dir := t.TempDir()
			path := filepath.Join(dir, "test"+ext)
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			z := zip.NewWriter(f)
			prefix := "lib/arm64-v8a/"
			if ext == ".aab" {
				prefix = "base/" + prefix
			}
			for _, lib := range []string{"libmygoapp.so", "libnelan_jni.so", "libnelan.so"} {
				if !complete && lib == "libnelan.so" {
					continue
				}
				w, err := z.Create(prefix + lib)
				if err != nil {
					t.Fatal(err)
				}
				var header [20]byte
				copy(header[:], elf.ELFMAG)
				header[4] = byte(elf.ELFCLASS64)
				binary.LittleEndian.PutUint16(header[18:], uint16(target.machine))
				if _, err := w.Write(header[:]); err != nil {
					t.Fatal(err)
				}
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			if err := checkPackage(path, target); complete != (err == nil) {
				t.Errorf("complete=%t, %s: %v", complete, ext, err)
			}
		}
	}
}

func TestInvalidArchDoesNotStartBuild(t *testing.T) {
	if err := build("arm"); err == nil || !strings.Contains(err.Error(), "-arch") {
		t.Fatalf("expected architecture error, got %v", err)
	}
}
