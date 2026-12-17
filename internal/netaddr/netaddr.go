package netaddr

// T is a marker type used by fuzz tests to distinguish concrete client views
// from nil or invalid values.
type T struct{}

// Valid reports whether the value is a concrete, non-nil netaddr.T.
func (t T) Valid() bool { return true }
