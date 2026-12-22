package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// RolesScreen makes the user confirm which folders NeoPine uses for sent
// mail, drafts, deleted mail, archive and junk. Each one starts with what
// the server says (SPECIAL-USE), else a guess from the folder names.
type RolesScreen struct {
	baseScreen
	ac    *Account
	rows  []roleRow
	sel   int
	model string
}

type roleRow struct {
	role     mail.Role
	label    string
	required bool
	folder   string // "" = none
	how      string // where the choice came from
}

func newRolesScreen(ac *Account, model string) *RolesScreen {
	s := &RolesScreen{ac: ac, model: model}
	cfg := ac.Cfg
	for _, r := range []struct {
		role     mail.Role
		label    string
		cur      string
		required bool
	}{
		{mail.RoleSent, "Sent", cfg.Sent, true},
		{mail.RoleDrafts, "Drafts", cfg.Drafts, true},
		{mail.RoleTrash, "Trash", cfg.Trash, model == config.DeleteTrash},
		{mail.RoleArchive, "Archive", cfg.Archive, false},
		{mail.RoleJunk, "Junk", cfg.Junk, false},
	} {
		row := roleRow{role: r.role, label: r.label, required: r.required}
		if _, ok := ac.FolderInfo(r.cur); r.cur != "" && ok {
			row.folder, row.how = r.cur, "set in the config"
		} else {
			row.folder, row.how = detectRole(ac.Folders, r.role)
			if r.cur != "" {
				row.how = fmt.Sprintf("config said %q, which is not on the server; %s", r.cur, row.how)
			}
		}
		s.rows = append(s.rows, row)
	}
	return s
}

// detectRole finds the folder for a role: the server's word first, then
// a name guess.
func detectRole(folders []mail.Folder, role mail.Role) (string, string) {
	for _, f := range folders {
		if f.Role == role && f.RoleSure {
			return f.Name, "the server marks it " + roleAttr(role)
		}
	}
	for _, f := range folders {
		if f.Role == role && !f.NoSelect {
			return f.Name, "guessed from the name: check it"
		}
	}
	return "", "not found"
}

// roleAttr is the SPECIAL-USE mark (RFC 6154) the server puts on a
// folder with this role, as \Sent.
func roleAttr(role mail.Role) string {
	r := string(role)
	if r == "" {
		return ""
	}
	return `\` + strings.ToUpper(r[:1]) + r[1:]
}

// needsRoles tells whether an account must confirm its folders: an IMAP
// account without Sent, Drafts or Trash in the config.
func needsRoles(c *config.Account) bool {
	switch c.Type {
	case "demo", "maildir", "local", "pst", emlType:
		return false
	}
	return c.Sent == "" || c.Drafts == "" || c.Trash == ""
}

// rolesMissing says which configured role folder is not on the server
// ("" when all are there).
func rolesMissing(ac *Account) string {
	if len(ac.Folders) == 0 || ac.Cfg.Type == "local" {
		return "" // local: NeoPine makes them at first use, as Pine
	}
	for _, r := range []struct{ what, name string }{{"Sent", ac.Cfg.Sent}, {"Drafts", ac.Cfg.Drafts}, {"Trash", ac.Cfg.Trash}} {
		if r.name == "" || strings.HasPrefix(r.name, config.LocalTrashPrefix) {
			continue // local:Trash is in the local account
		}
		if _, ok := ac.FolderInfo(r.name); !ok {
			return fmt.Sprintf("%s folder %q is not on the server", r.what, r.name)
		}
	}
	return ""
}

func (s *RolesScreen) Title() string      { return "FOLDER ROLES" }
func (s *RolesScreen) Info(a *App) string { return s.ac.Name() }
func (s *RolesScreen) Help() string       { return helpRoles }

func (s *RolesScreen) Keys(a *App) []Key {
	return []Key{
		K("?", "Help"), K("Ret", "Change"), K("P", "Prev"), K("N", "Next"),
		K("A", "Accept"), K("+", "Create"), K("-", "None"), K("T", "DelModel"),
		K("^C", "Later"),
	}
}

func (s *RolesScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	row := &s.rows[s.sel]
	switch k {
	case "up", "p", "k", "ctrl+p":
		s.sel = max(0, s.sel-1)
	case "down", "n", "j", "ctrl+n", "tab":
		s.sel = min(len(s.rows)-1, s.sel+1)
	case "enter", ">":
		a.Push(newFolderPicker(s.ac, func(a *App, name string) tea.Cmd {
			row.folder, row.how = name, "chosen by you"
			return nil
		}))
	case "-":
		if row.required {
			a.Error("%s folder is needed. Choose one or create it with +", row.label)
			return nil, true
		}
		row.folder, row.how = "", "none"
	case "+":
		a.Input(fmt.Sprintf("Create folder for %s: ", row.label), row.label, func(a *App, v string) tea.Cmd {
			name := strings.TrimSpace(v)
			if name == "" {
				return nil
			}
			ac := s.ac
			return func() tea.Msg {
				ctx, cancel := ctxT()
				defer cancel()
				err := ac.Store.CreateFolder(ctx, name)
				return roleFolderMsg{s: s, row: row, name: name, err: err}
			}
		})
	case "t":
		a.Choose("What should D (delete) do in "+s.ac.Name()+"?", []Key{
			K("T", "Move to Trash"), K("M", "Mark only"), K("R", "Remove now"),
		}, func(a *App, k string) tea.Cmd {
			s.model = map[string]string{"t": config.DeleteTrash, "m": config.DeleteMark, "r": config.DeleteRemove}[k]
			s.rows[2].required = s.model == config.DeleteTrash
			return nil
		})
	case "a":
		return s.accept(a), true
	case "ctrl+c", "e", "<", "esc":
		s.ac.rolesAsked = true
		a.Pop()
		a.Status("Folders of %s not saved. Setup > Accounts > F sets them", s.ac.Name())
	default:
		return nil, false
	}
	return nil, true
}

type roleFolderMsg struct {
	s    *RolesScreen
	row  *roleRow
	name string
	err  error
}

func (s *RolesScreen) Update(a *App, m tea.Msg) tea.Cmd {
	if m, ok := m.(roleFolderMsg); ok && m.s == s {
		if m.err != nil {
			a.Error("Create %q: %v", m.name, m.err)
			return nil
		}
		m.row.folder, m.row.how = m.name, "created by you"
		a.Status("Folder %q created", m.name)
		return a.foldersCmd(s.ac)
	}
	return nil
}

func (s *RolesScreen) accept(a *App) tea.Cmd {
	for _, r := range s.rows {
		if r.required && r.folder == "" {
			a.Error("%s folder is needed. Choose one (Return) or create it (+)", r.label)
			return nil
		}
	}
	c := s.ac.Cfg
	set := map[mail.Role]*string{mail.RoleSent: &c.Sent, mail.RoleDrafts: &c.Drafts, mail.RoleTrash: &c.Trash,
		mail.RoleArchive: &c.Archive, mail.RoleJunk: &c.Junk}
	for _, r := range s.rows {
		*set[r.role] = r.folder
	}
	c.DeleteModel = s.model
	if err := a.cfg.Save(); err != nil {
		a.Error("Saving the config: %v", err)
		return nil
	}
	s.ac.mustCheckRoles, s.ac.rolesAsked = false, true
	a.Pop()
	a.Status("Folders of %s saved", s.ac.Name())
	return nil
}

func (s *RolesScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	if i := ev.Y - 5; i >= 0 && i < len(s.rows) {
		s.sel = i
		if ev.Kind == MouseDouble {
			_, _ = s.HandleKey(a, "enter", tea.KeyPressMsg{})
		}
	}
	return nil
}

func (s *RolesScreen) View(a *App, w, h int) []string {
	th := a.th
	c := s.ac.Cfg
	out := []string{
		"",
		"  " + th.Section.Render(th.T(fmt.Sprintf("Special folders of %s <%s>", c.Name, c.Email))),
		"  " + th.Dim.Render(th.T("NeoPine puts mail in these folders. Check each one: a wrong Trash hides deleted mail.")),
		"",
		th.Dim.Render(msg.Pad(fmt.Sprintf("    %-9s %-28s %s", "Role", "Folder", "How NeoPine knows"), w)),
	}
	for i, r := range s.rows {
		name := r.folder
		if name == "" {
			name = "(none)"
		}
		need := " "
		if r.required {
			need = "*"
		}
		line := fmt.Sprintf("  %s %-9s %-28s %s", need, r.label, msg.Truncate(th.T(name), 28, th.Icons.More), r.how)
		line = msg.Truncate(th.T(line), w, th.Icons.More)
		if i == s.sel {
			line = th.Selected.Render(msg.Pad(line, w))
		} else if r.folder == "" && r.required {
			line = th.Error.Render(line)
		}
		out = append(out, line)
	}
	what := map[string]string{
		config.DeleteTrash:  "moves the message to Trash. In Trash, D marks it and X removes it for good",
		config.DeleteMark:   "marks the message deleted (Pine). X removes it for good, after a question",
		config.DeleteRemove: "removes the message for good at once, after a question",
	}[s.model]
	out = append(out, "",
		"  "+th.T("* = needed."),
		"  "+msg.Truncate(th.T("D (delete) "+what+". T changes it."), w-2, th.Icons.More),
		"",
		"  "+th.Dim.Render(th.T("Return picks a folder, + creates one, A saves.")))
	return out
}
