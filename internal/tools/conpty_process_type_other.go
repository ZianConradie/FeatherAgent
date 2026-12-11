//go:build !windows

package tools

type nativeConPTYProcess interface{ isConPTYProcess() }
