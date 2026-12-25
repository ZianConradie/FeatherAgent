//go:build !windows

package computeruse

func nativeSessionError() error { return nil }
