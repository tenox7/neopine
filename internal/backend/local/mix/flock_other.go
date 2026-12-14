//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package mix

import "os"

// No flock here (Windows): NeoPine is then the only one to use the mailbox.
func flock(*os.File, bool) (bool, error) { return true, nil }
func funlock(*os.File)                   {}
