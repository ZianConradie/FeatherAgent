//go:build windows

package computeruse

import (
	"context"
	"errors"
	"golang.org/x/sys/windows"
)

func nativeInputCapabilities(_ context.Context) (bool, bool, string) { return true, true, "" }
func nativeSessionError() error {
	session := uint32(0)
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return err
	}
	if session == 0 {
		return errors.New("computer use is unavailable in Windows service session 0; run the interactive desktop client in the authorized user session")
	}
	return nil
}
