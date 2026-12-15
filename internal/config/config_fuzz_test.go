package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

var configSeeds = []string{
	"",
	"[general]\nfill_column = -5\ncheck_interval = 0\nconfirm_count = -1\nkeep_removed_days = 0\n",
	"[[account]]\nname = \"w\"\ntype = \"gmail\"\nemail = \"a@b\"\n[[account]]\ntype = \"local\"\n",
	"account = [{}, {type = \"outlook\"}]\n",
	"[general]\ndelete_model = \"destroy\"\nempty_trash_on_quit = \"maybe\"\nemoji = true\n[[account]]\ndelete_model = \"remove\"\n",
	"[general]\npersonal_name = \"\\u001b[31m\\u0000x\\\"\\\\\"\nui = '''multi\nline'''\n",
	"[[display_filter]]\nmatch = \"/x/\"\n[[hook]]\nevent = \"x\"\n[[command]]\nkey = \"\"\npipe = true\n",
	"[theme]\naccent = 12\n",
	"[general\n",
	"a = 1\na = 2\n",
	"[[account]]\n[account.x]\ny = 1\n",
	"[[account]]\nwatch_folders = [\"a\", 1]\noauth_scopes = []\n",
	"general = 5\n",
	"[general]\nfill_column = 99999999999999999999\n",
}

func FuzzConfig(f *testing.F) {
	// Never the user's config, cache or data.
	dir := f.TempDir()
	f.Setenv("NEOPINE_CONFIG_DIR", dir)
	f.Setenv("NEOPINE_CACHE_DIR", dir)
	f.Setenv("NEOPINE_DATA_DIR", dir)
	for _, s := range configSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data string) {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(path)
		if err != nil {
			return // a bad file is an error, not a panic
		}
		checkSane(t, c)
		if err := c.Save(); err != nil {
			t.Fatalf("Save: %v", err)
		}
		c2, err := Load(path)
		if err != nil {
			saved, _ := os.ReadFile(path)
			t.Fatalf("Load of a saved config: %v\n%s", err, saved)
		}
		if !reflect.DeepEqual(c, c2) {
			saved, _ := os.ReadFile(path)
			t.Fatalf("Save/Load changed the config:\n%+v\n%+v\n%s", c, c2, saved)
		}
	})
}

// checkSane checks what the rest of NeoPine relies on after Load.
func checkSane(t *testing.T, c *Config) {
	t.Helper()
	g := c.General
	if g.FillColumn <= 0 || g.CheckInterval <= 0 || g.ConfirmCount <= 0 || g.KeepRemovedDays == 0 {
		t.Fatalf("bad defaults: %+v", g)
	}
	for _, a := range c.Accounts {
		if a == nil {
			t.Fatal("nil account")
		}
		if !slices.Contains(DeleteModels, c.DeleteModelFor(a)) {
			t.Fatalf("delete model %q", c.DeleteModelFor(a))
		}
		if v := c.EmptyTrashFor(a); v != "no" && v != "ask" && v != "yes" {
			t.Fatalf("empty_trash_on_quit %q", v)
		}
		if a.Type == "" || a.Name == "" || a.Inbox == "" || a.Auth == "" {
			t.Fatalf("account without defaults: %+v", a)
		}
		_ = Expand(a.Path)
		_ = Expand(a.InboxPath)
		_ = c.Account(a.Name)
	}
	if v := c.EmptyTrashFor(nil); v != "no" && v != "ask" && v != "yes" {
		t.Fatalf("empty_trash_on_quit %q", v)
	}
	if !slices.Contains(DeleteModels, c.DeleteModelFor(nil)) {
		t.Fatal("bad delete model")
	}
}
