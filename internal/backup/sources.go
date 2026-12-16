package backup

import (
	"path/filepath"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
)

// DefaultDir is the backup folder when the config names none.
func DefaultDir() string { return filepath.Join(config.DataDir(), "backup") }

// Dir is the backup folder the config asks for.
func Dir(cfg *config.Config) string {
	if d := cfg.General.BackupDir; d != "" {
		return config.Expand(d)
	}
	return DefaultDir()
}

// Sources makes a source for each account. Each run gets a store of its
// own: a second connection, so the stores NeoPine shows mail with are not
// touched.
func Sources(accts []*config.Account, env backend.Env) []Source {
	out := make([]Source, 0, len(accts))
	for _, acct := range accts {
		out = append(out, Source{Name: acct.Name, NoUIDs: acct.Type == "local" || acct.Type == "maildir",
			Open: func() (Reader, error) { return backend.NewStore(acct, env) }})
	}
	return out
}
