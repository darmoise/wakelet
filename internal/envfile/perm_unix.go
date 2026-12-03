//go:build !windows

package envfile

import "os"

func broadPerms(fi os.FileInfo) bool { return fi.Mode().Perm()&0o077 != 0 }
