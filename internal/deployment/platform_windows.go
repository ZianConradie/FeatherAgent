//go:build windows

package deployment

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func validateCredentialFile(path string, st os.FileInfo) error {
	return validatePrivateFile(path, st, "gateway credential")
}

func validateIdentityFile(path string, st os.FileInfo) error {
	return validatePrivateFile(path, st, "gateway identity")
}

// currentTokenSIDs returns both the token's user SID and its default owner
// SID. Elevated Windows tokens (including GitHub Actions runners) commonly use
// BUILTIN\Administrators as their default owner while the token user remains
// the individual account. New files inherit the default owner SID, so ownership
// validation must recognize both identities.
func currentTokenSIDs() (userSID, defaultOwnerSID *windows.SID, err error) {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return nil, nil, fmt.Errorf("inspect current user: %w", err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, nil, fmt.Errorf("inspect current user: %w", err)
	}
	if user.User.Sid == nil || !user.User.Sid.IsValid() {
		return nil, nil, fmt.Errorf("current user has no valid SID")
	}
	userSID, err = user.User.Sid.Copy()
	if err != nil {
		return nil, nil, fmt.Errorf("copy current user SID: %w", err)
	}
	defaultOwnerSID, err = tokenDefaultOwnerSID(token)
	if err != nil {
		return nil, nil, err
	}
	return userSID, defaultOwnerSID, nil
}

func tokenDefaultOwnerSID(token windows.Token) (*windows.SID, error) {
	var needed uint32
	err := windows.GetTokenInformation(token, windows.TokenOwner, nil, 0, &needed)
	if err != nil && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return nil, fmt.Errorf("inspect default file owner: %w", err)
	}
	if needed == 0 {
		return nil, fmt.Errorf("default file owner is unavailable")
	}
	buf := make([]byte, needed)
	if err := windows.GetTokenInformation(token, windows.TokenOwner, &buf[0], needed, &needed); err != nil {
		return nil, fmt.Errorf("inspect default file owner: %w", err)
	}
	owner := *(**windows.SID)(unsafe.Pointer(&buf[0]))
	if owner == nil || !owner.IsValid() {
		return nil, fmt.Errorf("default file owner is invalid")
	}
	return owner.Copy()
}

func gatewayOwnerIsTrusted(owner, userSID, defaultOwnerSID *windows.SID) bool {
	if owner == nil || !owner.IsValid() || userSID == nil || defaultOwnerSID == nil {
		return false
	}
	return owner.Equals(userSID) || owner.Equals(defaultOwnerSID)
}

func validatePrivateFile(path string, st os.FileInfo, kind string) error {
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file", kind)
	}
	userSID, defaultOwnerSID, err := currentTokenSIDs()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("inspect %s permissions: %w", kind, err)
	}
	if sd == nil {
		return fmt.Errorf("%s has no security descriptor", kind)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return fmt.Errorf("%s has no owner", kind)
	}
	if !gatewayOwnerIsTrusted(owner, userSID, defaultOwnerSID) {
		return fmt.Errorf("%s belongs to another user", kind)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return fmt.Errorf("%s has no verifiable DACL", kind)
	}
	if dacl.AceCount == 0 {
		return fmt.Errorf("%s has an empty DACL", kind)
	}
	for i := uint16(0); i < dacl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil || ace == nil {
			return fmt.Errorf("%s permissions could not be verified", kind)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return fmt.Errorf("%s permissions grant access to another user or group", kind)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() || !sid.Equals(userSID) {
			return fmt.Errorf("%s permissions grant access to another user or group", kind)
		}
	}
	return nil
}

func securePrivateFile(path string) error {
	userSID, _, err := currentTokenSIDs()
	if err != nil {
		return err
	}
	var pinner runtime.Pinner
	pinner.Pin(userSID)
	defer pinner.Unpin()
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(userSID),
		},
	}}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return fmt.Errorf("build gateway file ACL: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return fmt.Errorf("restrict gateway file permissions: %w", err)
	}
	return nil
}

func checkProcess(pid int) processStatus {
	if pid < 1 {
		return processDead
	}
	const access = syscall.PROCESS_QUERY_INFORMATION | syscall.SYNCHRONIZE
	h, err := syscall.OpenProcess(access, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return processDead
		}
		return processUnverifiable
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return processUnverifiable
	}
	const stillActive = 259
	if code == stillActive {
		return processAlive
	}
	return processDead
}

func killProcess(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

func detachedSysProcAttr() *syscall.SysProcAttr {
	// Detach the managed gateway from the launching client's console so closing
	// the TUI or terminal (or closing a ConPTY) does not terminate work that the
	// gateway owns.
	return &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
}
