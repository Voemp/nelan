package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceManifest(t *testing.T) {
	checkManifest(t, filepath.Join("..", "..", "internal", "mobile", "androidvpn", "kotlin", "src", "main", "AndroidManifest.xml"), "")
}

func checkManifest(t *testing.T, path, module string) {
	t.Helper()
	type named struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	}
	var manifest struct {
		Permissions []named `xml:"uses-permission"`
		Services    []struct {
			Name       string  `xml:"name,attr"`
			Process    string  `xml:"process,attr"`
			Permission string  `xml:"permission,attr"`
			Exported   string  `xml:"exported,attr"`
			Kind       string  `xml:"foregroundServiceType,attr"`
			Actions    []named `xml:"intent-filter>action"`
			Metadata   []named `xml:"meta-data"`
			Properties []named `xml:"property"`
		} `xml:"application>service"`
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	perms := map[string]bool{}
	for _, p := range manifest.Permissions {
		perms[strings.TrimPrefix(p.Name, "android.permission.")] = true
	}
	for _, required := range []string{"INTERNET", "ACCESS_NETWORK_STATE", "POST_NOTIFICATIONS",
		"FOREGROUND_SERVICE", "FOREGROUND_SERVICE_SYSTEM_EXEMPTED", "FOREGROUND_SERVICE_SPECIAL_USE"} {
		if !perms[required] {
			t.Errorf("missing %s", required)
		}
	}
	if perms["QUERY_ALL_PACKAGES"] || perms["BIND_VPN_SERVICE"] {
		t.Error("app must not request broad package visibility or the OS-only VPN binding permission")
	}
	required := map[string]bool{"NelanVpnService": true, "ControlService": true, "RootTunService": true}
	for _, s := range manifest.Services {
		name := strings.TrimPrefix(s.Name, module+".")
		if !required[name] {
			continue
		}
		delete(required, name)
		if s.Process != ":vpn" {
			t.Errorf("%s must run outside the UI process", name)
		}
		switch name {
		case "NelanVpnService":
			if s.Exported != "true" || s.Permission != "android.permission.BIND_VPN_SERVICE" ||
				s.Kind != "systemExempted" || len(s.Actions) != 1 || s.Actions[0].Name != "android.net.VpnService" ||
				len(s.Metadata) != 1 || s.Metadata[0] != (named{"android.net.VpnService.SUPPORTS_ALWAYS_ON", "false"}) {
				t.Errorf("unsafe or incomplete VPN declaration: %+v", s)
			}
		case "RootTunService", "ControlService":
			if s.Exported != "false" || len(s.Actions) != 0 {
				t.Errorf("%s must be private", name)
			}
			if name == "RootTunService" && (s.Kind != "specialUse" || len(s.Properties) != 1 ||
				s.Properties[0].Name != "android.app.PROPERTY_SPECIAL_USE_FGS_SUBTYPE" || s.Properties[0].Value == "") {
				t.Error("missing root foreground service subtype")
			}
		}
	}
	if len(required) != 0 {
		t.Errorf("missing Android service declarations: %v", required)
	}
}
