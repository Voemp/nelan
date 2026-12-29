package assist

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestGrantDirectoryHasProtectedUserACL(t *testing.T) {
	c := isolated(t)
	if err := c.Authorize(Prepare(selected()), []string{ExplainField}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(socketPath(c.Credential()))
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		t.Fatal("missing permissions", err)
	}
	account, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 2 {
		t.Fatal("unexpected ACE count", err)
	}
	sddl := sd.String()
	if !strings.HasPrefix(sddl, "D:P") || !strings.Contains(sddl, "(D;OICI;FA;;;NU)") ||
		!strings.Contains(sddl, "(A;OICI;FA;;;"+account.User.Sid.String()+")") {
		t.Fatal("session DACL does not isolate this local account")
	}
}
