package main

import (
	"path/filepath"
	"testing"
)

func TestSelectTarget(t *testing.T) {
	for _, c := range []struct{ platform, arch, mode, sdk, path string }{
		{"android", "arm64", "c-shared", "", "build/android/arm64-v8a/libnelan.so"},
		{"android", "amd64", "c-shared", "", "build/android/x86_64/libnelan.so"},
		{"ios", "arm64", "c-archive", "iphoneos", "build/ios/arm64/libnelan.a"},
		{"iossimulator", "arm64", "c-archive", "iphonesimulator", "build/iossimulator/arm64/libnelan.a"},
		{"iossimulator", "amd64", "c-archive", "iphonesimulator", "build/iossimulator/amd64/libnelan.a"},
	} {
		got, err := selectTarget(c.platform, c.arch)
		if err != nil || got.mode != c.mode || got.sdk != c.sdk || filepath.ToSlash(filepath.Join(got.dir, got.file)) != c.path {
			t.Fatalf("bad target %+v %v", got, err)
		}
	}
	for _, c := range [][2]string{{"ios", "amd64"}, {"android", "386"}, {"darwin", "arm64"}} {
		if _, err := selectTarget(c[0], c[1]); err == nil {
			t.Fatal("accepted incompatible build target")
		}
	}
}
