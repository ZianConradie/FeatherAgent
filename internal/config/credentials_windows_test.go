//go:build windows

package config

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsCredentialACLPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.sh")
	if err := os.WriteFile(path, []byte("export TEST=value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SecureCredentialFile(path); err != nil {
		t.Fatal(err)
	}
	if err := LoadCredentialFile(path); err != nil {
		t.Fatalf("default private file ACL rejected: %v", err)
	}
	world, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{AccessPermissions: windows.FILE_GENERIC_READ, AccessMode: windows.GRANT_ACCESS, Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_GROUP, TrusteeValue: windows.TrusteeValueFromSID(world)}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if err := LoadCredentialFile(path); err == nil {
		t.Fatal("Everyone-readable credentials accepted")
	}
}
