//go:build windows

package tools

import "os"

// Windows does not support fsync on directory handles. File Sync remains
// mandatory in atomicWrite; only the post-rename directory durability step is
// unavailable.
func syncDir(string) error { return nil }

func syncRootDir(*os.Root, string) error { return nil }
