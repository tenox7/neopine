//go:build !unix

package term

import "time"

// Probe is a no-op where the terminal cannot be queried safely.
func (c *Caps) Probe(timeout time.Duration) {}

// CellSize is unknown on this platform.
func CellSize() (w, h int) { return 0, 0 }
