//go:build windows

package tools

// Windows does not support fsync on directory handles. File Sync remains
// mandatory in atomicWrite; only the post-rename directory durability step is
// unavailable.
func syncDir(string) error { return nil }
