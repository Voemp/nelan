package assist

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Go's os.Mkdir permission bits don't enforce a Windows ACL. Install a
// protected, inheritable DACL at creation, with only this account allowed
// and explicit denial of network logons. Never reuse an existing directory.
func privateDir(dir string) error {
	account, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(D;OICI;FA;;;NU)(A;OICI;FA;;;" + account.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	return windows.CreateDirectory(name, &sa)
}
