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

// The picture settings: web pictures load, at 100 percent, unless the
// config says something else that is valid.
func TestPictureDefaults(t *testing.T) {
	for _, tc := range []struct {
		toml string
		web  string
		zoom int
	}{
		{"", "always", 100},
		{"web_images = \"ask\"\nimage_zoom = 150\n", "ask", 150},
		{"web_images = \"bogus\"\nimage_zoom = 5\n", "always", MinImageZoom},
		{"image_zoom = 100000\n", "always", MaxImageZoom},
		{"image_zoom = -3\n", "always", MinImageZoom},
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte("[general]\n"+tc.toml), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(path)
		if err != nil {
			t.Fatalf("%q: %v", tc.toml, err)
		}
		if c.General.WebImages != tc.web || c.General.ImageZoom != tc.zoom {
			t.Errorf("%q: web_images %q, image_zoom %d; want %q, %d", tc.toml, c.General.WebImages, c.General.ImageZoom, tc.web, tc.zoom)
		}
	}
}
