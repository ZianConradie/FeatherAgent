//go:build !linux || !cgo

package computeruse

func newNativeWaylandBackend() waylandBackend { return nil }
