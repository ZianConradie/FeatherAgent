//go:build !linux && !windows && !darwin

package computeruse

func NewNative() Backend {
	return Unavailable{Reason: "native backend is not implemented for this platform"}
}
