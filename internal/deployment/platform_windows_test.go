//go:build windows

package deployment

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func grantEveryoneAllAccess(t *testing.T, path string) {
	t.Helper()
	sid, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	var pinner runtime.Pinner
	pinner.Pin(sid)
	defer pinner.Unpin()
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsGatewayFilesRequireRestrictedDACL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shared.json")
	if err := os.WriteFile(path, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	grantEveryoneAllAccess(t, path)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCredentialFile(path, st); err == nil {
		t.Fatal("credential file with Everyone access was accepted")
	}
	if err := validateIdentityFile(path, st); err == nil {
		t.Fatal("identity file with Everyone access was accepted")
	}
	if err := securePrivateFile(path); err != nil {
		t.Fatal(err)
	}
	if err := validateCredentialFile(path, st); err != nil {
		t.Fatalf("restricted credential file rejected: %v", err)
	}
	if err := validateIdentityFile(path, st); err != nil {
		t.Fatalf("restricted identity file rejected: %v", err)
	}
}

func TestWindowsGatewayWritersApplyRestrictedDACL(t *testing.T) {
	m := &Manager{Dir: filepath.Join(t.TempDir(), "gateway")}
	info := securityTestInfo()
	if err := m.write(info); err != nil {
		t.Fatal(err)
	}
	if _, err := m.load(); err != nil {
		t.Fatalf("manager credential with private DACL rejected: %v", err)
	}
	identity := identityPath(info.PID)
	t.Cleanup(func() { _ = os.Remove(identity) })
	if err := writeIdentityFile(identity, info.Token); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateIdentityFile(identity, st); err != nil {
		t.Fatalf("identity writer did not apply restricted DACL: %v", err)
	}
	if strings.TrimSpace(info.Token) == "" {
		t.Fatal("test token is empty")
	}
}

func TestWindowsOwnerValidationAllowsTokenDefaultOwner(t *testing.T) {
	userSID, defaultOwnerSID, err := currentTokenSIDs()
	if err != nil {
		t.Fatal(err)
	}
	if !gatewayOwnerIsTrusted(userSID, userSID, defaultOwnerSID) {
		t.Fatal("token user SID was not trusted as file owner")
	}
	if !gatewayOwnerIsTrusted(defaultOwnerSID, userSID, defaultOwnerSID) {
		t.Fatal("token default owner SID was not trusted as file owner")
	}
	other, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	if gatewayOwnerIsTrusted(other, userSID, defaultOwnerSID) {
		t.Fatal("unrelated SID was accepted as file owner")
	}
	if gatewayOwnerIsTrusted(nil, userSID, defaultOwnerSID) {
		t.Fatal("missing owner SID was accepted")
	}
}

func TestWindowsProcessStatusClassification(t *testing.T) {
	if got := checkProcess(os.Getpid()); got != processAlive {
		t.Fatalf("current process status = %v, want alive", got)
	}
	if got := checkProcess(-1); got != processDead {
		t.Fatalf("invalid process status = %v, want dead", got)
	}
}

func TestWindowsDetachedGatewayUsesDetachedConsole(t *testing.T) {
	attr := detachedSysProcAttr()
	if attr == nil {
		t.Fatal("Windows gateway process is not detached")
	}
	want := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	if attr.CreationFlags&want != want {
		t.Fatalf("CreationFlags = %#x, want detached console and new process group bits %#x", attr.CreationFlags, want)
	}
}
