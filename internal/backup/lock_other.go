//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package backup

import "os"

// No lock between programs on this system (Windows). One program still
// runs one backup of a folder at a time (dirLocks).
func lockFile(*os.File) (bool, error) { return true, nil }

func unlockFile(*os.File) {}
