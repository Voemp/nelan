package profile

import (
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestSavedFilesHaveProtectedCurrentUserDACL(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	w := fresh(t)
	d := save(t, w, v1, Hooks{Apply: okHook})
	save(t, w, v2, Hooks{})
	for _, path := range []string{w.Path(), w.index(), filepath.Join(w.historyDir(), d.Version+".snapshot")} {
		desc, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		control, _, err := desc.Control()
		if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
			t.Fatal("inherited permissions on saved profile", err)
		}
		acl, _, err := desc.DACL()
		if err != nil || acl == nil || acl.AceCount != 1 {
			t.Fatal("expected one access entry", err)
		}
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(acl, 0, &ace); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !user.User.Sid.Equals(sid) {
			t.Error("unexpected access grant")
		}
	}
}
