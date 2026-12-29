//go:build androidcheck

package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

var checkCore = flag.String("android.core", "", "optionally link the verified core in this module directory into the test host")

// This opt-in test runs the production build pipeline against a minimal
// host. It never installs, launches or sends traffic through the library.
func TestVerifiedCoreHost(t *testing.T) {
	if *checkCore == "" {
		t.Skip("supply -args -android.core=../core to also link the embedded core")
	}
	core, err := filepath.Abs(*checkCore)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(root, "mobile", "android", "testdata", "app")
	for _, arch := range []string{"arm64", "amd64"} {
		t.Run(arch, func(t *testing.T) {
			if err := buildHost(arch, root, core, host, t.TempDir()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestAndroidHost compiles a disposable MyGo app with a link-only core. It
// also runs local JVM tests on the same Gradle project, never on a device.
func TestAndroidHost(t *testing.T) {
	ndk, err := findNDK()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	target := targets["arm64"]
	stage := t.TempDir()
	libDir := filepath.Join(stage, target.abi)
	if err := os.Mkdir(libDir, 0755); err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(libDir, "libnelan.so")
	if err := clang(ndk, target, dir, "-Wl,-soname,libnelan.so", "testdata/core.c", "-o", lib); err != nil {
		t.Fatal(err)
	}
	if err := linkJNI(ndk, dir, filepath.Join(dir, "testdata"), libDir, target); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(dir, "testdata", "app")
	env := append(os.Environ(), "NELAN_ANDROID_LIBS="+stage, "ANDROID_NDK_HOME="+ndk)
	if err := run(dir, env, "go", "tool", "mygo", "build", "-platform", "android/arm64", app); err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{".apk", ".aab"} {
		files, err := filepath.Glob(filepath.Join(app, "build", "android", "*"+ext))
		if err != nil || len(files) != 1 {
			t.Fatalf("expected one %s, got %v: %v", ext, files, err)
		}
		if err := checkPackage(files[0], target); err != nil {
			t.Fatal(err)
		}
	}
	project := filepath.Join(app, ".mygo", "android")
	// Assert what Gradle actually merged and R8 actually kept. The service
	// process and the JNI class names are essential to a working release.
	built := filepath.Join(project, "app", "build")
	const pkg = "nelan.internal.mobile.androidvpn"
	checkManifest(t, filepath.Join(built, "intermediates", "merged_manifests", "release", "processReleaseManifest", "AndroidManifest.xml"), pkg)
	mapping, err := os.ReadFile(filepath.Join(built, "outputs", "mapping", "release", "mapping.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CoreJNI", "MygoModule", "ControlService", "NelanVpnService", "RootTunService"} {
		class := pkg + "." + name
		if !bytes.Contains(mapping, []byte(class+" -> "+class+":")) {
			t.Errorf("R8 did not keep %s", class)
		}
	}
	wrapper := filepath.Join(project, "gradlew")
	if runtime.GOOS == "windows" {
		wrapper += ".bat"
	}
	module := filepath.Join(dir, "..", "..", "internal", "mobile", "androidvpn", "kotlin")
	env = append(env, "ORG_GRADLE_PROJECT_mygoNativeModules=native-androidvpn|"+filepath.ToSlash(module)+"|",
		"ORG_GRADLE_PROJECT_mygoAbis="+target.abi, "ORG_GRADLE_PROJECT_mygoNdk="+ndk)
	if os.Getenv("ANDROID_HOME") == "" {
		sdk := os.Getenv("ANDROID_SDK_ROOT")
		if sdk == "" {
			sdk = filepath.Dir(filepath.Dir(ndk))
		}
		env = append(env, "ANDROID_HOME="+sdk)
	}
	if err := run(project, env, wrapper, "--console=plain", ":native-androidvpn:testDebugUnitTest", ":native-androidvpn:lintDebug"); err != nil {
		t.Fatal(err)
	}
}
