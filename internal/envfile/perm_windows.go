//go:build windows

package envfile

import "os"

// Windows has no Unix permission bits; the check is a stub.
func broadPerms(os.FileInfo) bool { return false }
