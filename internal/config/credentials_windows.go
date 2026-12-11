//go:build windows

package config

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// verifyCredentialSecurity requires an explicit DACL with no grants to
// Everyone, Authenticated Users or the built-in Users group. Mode bits on
// Windows do not describe ACL permissions and are intentionally ignored.
func verifyCredentialSecurity(path string, _ os.FileInfo) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("inspect credentials ACL for %s: %w", path, err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return fmt.Errorf("credentials file %s has no restrictive access-control list", path)
	}
	// Parse ACEs using the Windows ACL APIs. Reject a present, non-empty DACL
	// that grants broad groups; unknown ACE layouts fail closed.
	world, _ := windows.CreateWellKnownSid(windows.WinWorldSid)
	authenticated, _ := windows.CreateWellKnownSid(windows.WinAuthenticatedUserSid)
	users, _ := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil || ace == nil {
			return fmt.Errorf("credentials file %s has an unreadable access-control entry", path)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		for _, broad := range []*windows.SID{world, authenticated, users} {
			if broad != nil && sid.Equals(broad) {
				return fmt.Errorf("credentials file %s grants access to a broad Windows group", path)
			}
		}
	}
	return nil
}
