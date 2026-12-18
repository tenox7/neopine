package local

import "strings"

// isReadOnlyFS: the errors of Plan 9 are texts ("read only file system",
// "read-only" on some file servers).
func isReadOnlyFS(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "read only") || strings.Contains(s, "read-only")
}
