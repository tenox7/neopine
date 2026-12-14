//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package mx

import "os"

func flock(*os.File) error { return nil }
func funlock(*os.File)     {}
