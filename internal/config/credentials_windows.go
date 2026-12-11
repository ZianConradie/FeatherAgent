//go:build windows

package config

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A private credential file must have a DACL that grants access only to its
// owner and SYSTEM. Reject any unrecognized allow ACE and fail closed if the
// descriptor cannot be parsed. Windows mode bits are not ACLs.
func verifyCredentialSecurity(path string, _ os.FileInfo) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("inspect credentials ACL for %s: %w", path, err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return fmt.Errorf("credentials file %s has no restrictive access-control list", path)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return fmt.Errorf("credentials file %s has no verifiable owner", path)
	}
	// Accept ownership by the current user or a trusted built-in principal
	// (SYSTEM/Administrators), common for inherited profile temp directories.
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return fmt.Errorf("inspect current user: %w", err)
	}
	defer token.Close()
	current, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("inspect current user: %w", err)
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return fmt.Errorf("resolve Administrators SID: %w", err)
	}
	if !owner.Equals(current.User.Sid) && !owner.Equals(admins) {
		return fmt.Errorf("credentials file %s is not owned by the current user or trusted administrators", path)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return fmt.Errorf("resolve SYSTEM SID: %w", err)
	}
	adminsSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return fmt.Errorf("resolve Administrators SID: %w", err)
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil || ace == nil {
			return fmt.Errorf("credentials file %s has an unreadable access-control entry", path)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(owner) && !sid.Equals(system) && !sid.Equals(adminsSID) {
			return fmt.Errorf("credentials file %s grants access to an untrusted Windows principal", path)
		}
	}
	return nil
}
