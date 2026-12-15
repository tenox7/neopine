package config

import (
	"os"
	"path/filepath"
	"testing"
)

// Save replaced a symlinked config.toml (dotfiles) with a file.
func TestSaveKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NEOPINE_CONFIG_DIR", dir)
	real := filepath.Join(dir, "dotfiles", "config.toml")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("[general]\nfill_column = 60\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.toml")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	c, err := Load(link)
	if err != nil {
		t.Fatal(err)
	}
	c.General.FillColumn = 66
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink is gone: %v", err)
	}
	if c2, err := Load(real); err != nil || c2.General.FillColumn != 66 {
		t.Errorf("the real file was not written: %v", err)
	}
}
