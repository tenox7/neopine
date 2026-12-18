package config

import (
	"os"
	"path/filepath"
	"slices"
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

// TestThemeColors: the [theme] table keeps any color name, takes a
// number without quotes, and comes back after a save.
func TestThemeColors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NEOPINE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "config.toml")
	text := "[theme]\ntitle_fg = \"red\"\ntitle_bg = 12\nquote1_fg = \"#ff8800\"\naccent = \"blue\"\nfuture_key = \"x\"\nwrong = true\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"title_fg": "red", "title_bg": "12", "quote1_fg": "#ff8800", "accent": "blue", "future_key": "x"}
	if len(c.Theme) != len(want) {
		t.Fatalf("theme: %v", c.Theme)
	}
	for k, v := range want {
		if c.Theme[k] != v {
			t.Errorf("%s = %q, want %q", k, c.Theme[k], v)
		}
	}
	c.Theme["select_bg"] = "green"
	delete(c.Theme, "accent")
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil || again.Theme["select_bg"] != "green" || again.Theme["title_bg"] != "12" || again.Theme["accent"] != "" {
		t.Fatalf("after a save: %v %v", again.Theme, err)
	}
	// No table, and a [theme] that is not a table.
	os.WriteFile(path, []byte("[general]\nui = \"modern\"\n"), 0o600)
	if c, err := Load(path); err != nil || len(c.Theme) != 0 {
		t.Fatalf("no table: %v %v", c.Theme, err)
	}
	os.WriteFile(path, []byte("theme = \"dark\"\n"), 0o600)
	if _, err := Load(path); err == nil {
		t.Error("theme = \"dark\": no error")
	}
}

// The images setting: only values that Setup can show. Old names of off
// become off; a value nobody knows becomes auto.
func TestImageModes(t *testing.T) {
	for in, want := range map[string]string{
		"": "auto", "auto": "auto", "sixel": "sixel", "kitty": "kitty", "iterm": "iterm", "external": "external",
		"off": "off", "OFF": "off", "none": "off", "no": "off", "false": "off", "bogus": "auto",
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte("[general]\nimages = \""+in+"\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if c.General.Images != want {
			t.Errorf("images = %q: got %q, want %q", in, c.General.Images, want)
		}
		if !slices.Contains(ImageModes, c.General.Images) {
			t.Errorf("images = %q gives %q, which Setup does not list", in, c.General.Images)
		}
	}
}
