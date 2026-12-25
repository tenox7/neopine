// Package config loads and saves NeoPine's TOML configuration
// (~/.config/neopine/config.toml by default).
package config

import (
	"bytes"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is the whole configuration file.
type Config struct {
	General     General         `toml:"general"`
	Theme       ThemeOverride   `toml:"theme"`
	Accounts    []*Account      `toml:"account"`
	Filters     []DisplayFilter `toml:"display_filter"`
	SendFilters []SendFilter    `toml:"send_filter"`
	Hooks       []Hook          `toml:"hook"`
	Commands    []Command       `toml:"command"`

	path string `toml:"-"`
}

// General holds options that are not per account.
type General struct {
	PersonalName  string `toml:"personal_name"`
	UI            string `toml:"ui"`             // auto | modern | alpine | vt
	Emoji         *bool  `toml:"emoji"`          // nil = from the UI mode
	Mouse         *bool  `toml:"mouse"`          // nil = on, except vt
	Images        string `toml:"images"`         // ImageModes: auto | sixel | kitty | iterm | external | off
	Charset       string `toml:"charset"`        // terminal charset: auto (the locale) | utf-8 | ascii | latin1 | koi8-r...
	Editor        string `toml:"editor"`         // alt editor (^_), default $VISUAL/$EDITOR
	SignatureFile string `toml:"signature_file"` // default ~/.signature
	FillColumn    int    `toml:"fill_column"`    // composer wrap column
	// AutoJustify: the composer lays the paragraph out again as the user
	// writes in it: words move to the next line and back (default on).
	// Off: a word that does not fit starts a new line, as in pico, and
	// ^J justifies.
	AutoJustify *bool `toml:"auto_justify"`
	// SpellCheck: the composer marks the words the spell checker of the
	// computer (aspell, or hunspell) does not know, while the user
	// writes (default on). SpellLang: the dictionary, as "en_GB" or
	// "pl"; "" = the checker chooses, from the locale.
	SpellCheck *bool  `toml:"spell_check"`
	SpellLang  string `toml:"spell_lang"`

	// PGP: "off" turns PGP off; else NeoPine uses gpg when it is
	// installed (GPGProgram: its path; "" = gpg, else gpg2). PGPSign:
	// every message is signed, unless G in the send question says no.
	PGP        string `toml:"pgp"`
	GPGProgram string `toml:"gpg_program"`
	PGPSign    *bool  `toml:"pgp_sign"`

	// AttachReminder: ^X asks first when the text says "attached" (or
	// another of AttachWords) and the message has no file (default on).
	// AttachWords: a word of the text that begins with one of these;
	// empty = NeoPine's list (several languages).
	AttachReminder *bool    `toml:"attach_reminder"`
	AttachWords    []string `toml:"attach_words"`

	CheckInterval int    `toml:"check_interval"` // seconds between new-mail checks
	AddressBook   string `toml:"address_book"`   // default ~/.addressbook (Alpine format)
	SaveDir       string `toml:"save_dir"`       // where attachments go
	ConfirmQuit   *bool  `toml:"confirm_quit"`
	ExpungeOnQuit string `toml:"expunge_on_quit"` // no | ask | yes (default no): only mail marked deleted in this session, never Trash
	DeleteModel   string `toml:"delete_model"`    // trash | mark | remove (default trash), see DeleteModels
	// EmptyTrashOnQuit removes everything in Trash at quit: no | ask | yes (default no).
	EmptyTrashOnQuit string `toml:"empty_trash_on_quit"`
	// UndoSeconds: D (to Trash) and M (to a folder) hide the mail at once
	// and move it this many seconds after the last D, V or U, so U can
	// undo. Default 60; 0 = move at once, no undo.
	UndoSeconds *int `toml:"undo_seconds"`
	// UndoSendSeconds: ^X (Send) closes the composer at once and sends
	// the message this many seconds later, so U can take it back.
	// Default 10; 0 = send at once, no undo.
	UndoSendSeconds *int `toml:"undo_send_seconds"`
	// ConfirmCount: removing more messages than this for good needs the
	// count typed, not one key (default 20).
	ConfirmCount int `toml:"confirm_count"`
	// KeepRemoved keeps a copy of mail removed for good, in
	// DataDir()/removed (default on). KeepRemovedDays: how long (default
	// 30; -1 = for ever).
	KeepRemoved     *bool  `toml:"keep_removed"`
	KeepRemovedDays int    `toml:"keep_removed_days"`
	Keyring         *bool  `toml:"keyring"`      // keep typed passwords in the system keychain (default on)
	Cache           *bool  `toml:"cache"`        // keep IMAP mail on disk for speed and offline reading (default on)
	ShowHTML        string `toml:"html"`         // text | prefer-text | prefer-html
	BrowserCommand  string `toml:"browser"`      // opens URLs and OAuth pages
	ImageViewer     string `toml:"image_viewer"` // opens images, e.g. "open -a Preview"; default: the system's opener
	// WebImages: pictures of HTML mail that are on the web. Loading one
	// tells its server that the mail was read. always (default) | ask (a
	// key loads those of the open message) | never.
	WebImages string `toml:"web_images"`
	// ImageZoom: the size of the pictures in the message text, in
	// percent. 100 (default): one pixel of the picture is one pixel of
	// the screen. The [ and ] keys change it while NeoPine runs.
	ImageZoom int `toml:"image_zoom"`
	// LinkLength: a web address in the message text shows its site and
	// this many characters more, then "...". The link opens whole.
	// Default 20; 0 = every address shows whole.
	LinkLength *int `toml:"link_length"`
	// BackupDir: where B (main menu) and "neopine backup" put the copies
	// of all mail; default DataDir()/backup. BackupFormat: eml (default)
	// or a mailbox format (maildir, mbox, ...). A backup keeps the format
	// it was made with.
	BackupDir    string `toml:"backup_dir"`
	BackupFormat string `toml:"backup_format"`
	// Preview: the index shows the text of the selected message below
	// the list (a preview pane). Default off.
	Preview *bool `toml:"preview"`
	// PreviewSide: where the preview is: "below" the list of messages
	// (default), or at its "right" (three columns, with two lines for a
	// message). The ~ key in the index changes it.
	PreviewSide string `toml:"preview_side"`
	// FolderPane: the index shows the folders in a column at the left.
	// Default off. The \ key in the index changes it.
	FolderPane *bool `toml:"folder_pane"`
	// FolderWidth, ListWidth, ListRows: the sizes of the panes of the
	// index. The mouse sets them: it moves the lines between the panes.
	// 0 (default) = NeoPine chooses. FolderWidth: the columns of the
	// folder pane. ListWidth: the columns of the list of messages with
	// the preview at its right. ListRows: the rows of the list with the
	// preview below it.
	FolderWidth int `toml:"folder_width"`
	ListWidth   int `toml:"list_width"`
	ListRows    int `toml:"list_rows"`
	// MessageNumbers: the index shows the number of each message, as
	// Pine does. Default off: no command takes a number, and the title
	// bar shows the place in the folder.
	MessageNumbers *bool `toml:"message_numbers"`
	// NameWidth: the columns of the sender's name in the index (the
	// format with one line for a message). 0 (default) = NeoPine
	// chooses. The ( and ) keys in the index and the mouse set it.
	NameWidth     int    `toml:"name_width"`
	DateFormat    string `toml:"date_format"`    // index date format, Go layout
	SortOrder     string `toml:"sort"`           // arrival | date | subject | from | size | thread (reverse- prefix)
	InitialScreen string `toml:"initial_screen"` // main | index | folders
	Debug         string `toml:"debug_log"`      // file for protocol debug logs
}

// ThemeOverride is the [theme] table: the colors the user chose for the
// things on the screen (the modern look). A key is a thing and "_fg" (the
// text) or "_bg" (behind it): title_fg, select_bg, quote1_fg... The Kolor
// screen of Setup lists them and writes them. A value is a color name
// (red, bright-blue, default, or a color of the modern look as orange:
// ui.lookColors), a number of the terminal's 256 colors, or
// "#rrggbb".
type ThemeOverride map[string]string

// UnmarshalTOML takes a color written as a number without quotes
// (title_fg = 12) too. A value that is no text and no number is left out.
func (t *ThemeOverride) UnmarshalTOML(v any) error {
	table, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("[theme] must be a table of colors, as title_fg = \"red\"")
	}
	out := ThemeOverride{}
	for k, val := range table {
		switch x := val.(type) {
		case string:
			out[k] = x
		case int64:
			out[k] = strconv.FormatInt(x, 10)
		}
	}
	*t = out
	return nil
}

// Account is one mail account: a store and a transport.
type Account struct {
	Name     string `toml:"name"`
	Type     string `toml:"type"` // imap | gmail | outlook | local | maildir | pst | demo
	Email    string `toml:"email"`
	FullName string `toml:"full_name"` // overrides general.personal_name

	// Store (IMAP).
	IMAP     string `toml:"imap"`     // host:port; port 993 = TLS, 143 = STARTTLS
	IMAPTLS  string `toml:"imap_tls"` // tls | starttls | none (default from port)
	Username string `toml:"username"` // default: email
	Path     string `toml:"path"`     // maildir root (maildir), folder collection (local, default ~/mail), Outlook data file (pst)

	// Local mail (type = local), as in Pine.
	InboxPath    string `toml:"inbox_path"`    // system mailbox; default $MAIL, else /var/mail/USER
	FolderFormat string `toml:"folder_format"` // format of new folders: mbox (default), mmdf, mbx, mix, mh, mx, tenex, mtx, maildir

	// Transport.
	SMTP     string `toml:"smtp"` // host:port; 465 = TLS, 587 = STARTTLS
	SMTPTLS  string `toml:"smtp_tls"`
	SMTPUser string `toml:"smtp_username"` // default: username
	Sendmail string `toml:"sendmail"`      // use this command instead of SMTP

	// Authentication.
	Auth              string   `toml:"auth"`           // password | oauth2
	Password          string   `toml:"password"`       // discouraged: plain text
	PasswordCmd       string   `toml:"password_cmd"`   // e.g. "pass show mail/work"
	OAuthProvider     string   `toml:"oauth_provider"` // google | microsoft | custom
	OAuthClientID     string   `toml:"oauth_client_id"`
	OAuthClientSecret string   `toml:"oauth_client_secret"`
	OAuthAuthURL      string   `toml:"oauth_auth_url"`  // custom provider
	OAuthTokenURL     string   `toml:"oauth_token_url"` // custom provider
	OAuthScopes       []string `toml:"oauth_scopes"`
	OAuthTenant       string   `toml:"oauth_tenant"` // microsoft: common | organizations | <id>

	// Folders. Empty means detect from special-use flags, else defaults.
	Inbox       string `toml:"inbox"`
	Sent        string `toml:"sent_folder"`
	Drafts      string `toml:"drafts_folder"`
	Trash       string `toml:"trash_folder"`
	Archive     string `toml:"archive_folder"`
	Junk        string `toml:"junk_folder"`
	SaveDefault string `toml:"save_folder"` // default folder of V (Move; Pine: Save), Alpine "saved-messages"

	// DeleteModel overrides general.delete_model for this account.
	DeleteModel string `toml:"delete_model"`
	// EmptyTrashOnQuit overrides general.empty_trash_on_quit.
	EmptyTrashOnQuit string `toml:"empty_trash_on_quit"`
	// WatchFolders are checked for new mail besides the inbox.
	WatchFolders []string `toml:"watch_folders"`

	Signature string `toml:"signature_file"`
	Insecure  bool   `toml:"insecure_skip_verify"`
}

// DisplayFilter runs a command over message text that matches a trigger,
// like Alpine's display-filters.
type DisplayFilter struct {
	Match   string `toml:"match"`   // substring or /regexp/
	Command string `toml:"command"` // text on stdin, replacement on stdout
}

// SendFilter runs a command over the body before sending (Alpine's
// sending-filters), offered as a choice when sending.
type SendFilter struct {
	Name    string `toml:"name"`
	Command string `toml:"command"`
}

// Hook runs a command on an event (new_mail, sent, startup, quit).
type Hook struct {
	Event   string `toml:"event"`
	Command string `toml:"command"`
}

// Command binds a key to an external program. With pipe=true the current
// message is written to its stdin.
type Command struct {
	Key         string `toml:"key"`
	Context     string `toml:"context"` // index | view | any
	Label       string `toml:"label"`
	Command     string `toml:"command"`
	Pipe        bool   `toml:"pipe"`
	Interactive bool   `toml:"interactive"` // gives the program the terminal
}

// Dir is NeoPine's config directory.
func Dir() string {
	if d := os.Getenv("NEOPINE_CONFIG_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "neopine")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "neopine")
}

// DataDir is where NeoPine keeps data that is not a cache, such as copies
// of removed mail: $NEOPINE_DATA_DIR, else $NEOPINE_CONFIG_DIR (so a test
// config keeps its data with it), else $XDG_DATA_HOME/neopine, else
// ~/.local/share/neopine.
func DataDir() string {
	if d := os.Getenv("NEOPINE_DATA_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("NEOPINE_CONFIG_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "neopine")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "neopine")
}

// DefaultPath is the default config file.
// CacheDir is where NeoPine keeps cached mail: $NEOPINE_CACHE_DIR, else
// $XDG_CACHE_HOME/neopine, else the system cache folder.
func CacheDir() string {
	if d := os.Getenv("NEOPINE_CACHE_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "neopine")
	}
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "neopine")
	}
	return filepath.Join(Dir(), "cache")
}

func DefaultPath() string { return filepath.Join(Dir(), "config.toml") }

// Load reads a config file. A missing file gives the defaults.
func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultPath()
	}
	c := &Config{path: path}
	data, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return nil, err
	default:
		if _, err := toml.Decode(string(data), c); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	c.applyDefaults()
	return c, nil
}

// Path is the file the config came from.
func (c *Config) Path() string { return c.path }

// Exists reports whether the config file is on disk.
func (c *Config) Exists() bool {
	_, err := os.Stat(c.path)
	return err == nil
}

// Save writes the config, keeping a backup of the old file.
func (c *Config) Save() error {
	path := c.path
	// A symlink (dotfiles) stays: write the file it points to.
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("# NeoPine configuration - see README.md for every option\n\n")
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(c); err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil {
		_ = os.WriteFile(path+".bak", old, 0o600)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// The limits of image_zoom, in percent.
const (
	MinImageZoom = 25
	MaxImageZoom = 400
)

// ImageModes are the values of images. auto, sixel, kitty and iterm are
// the ways a terminal shows a picture (auto: the best one it has).
// external: the full-size view of a picture is in another program
// (image_viewer); the pictures in the text of a message stay. off: no
// pictures at all, in the text or in the terminal, and none is loaded.
var ImageModes = []string{"auto", "sixel", "kitty", "iterm", "external", "off"}

// WebImageModes are the values of web_images.
var WebImageModes = []string{"always", "ask", "never"}

func (c *Config) applyDefaults() {
	g := &c.General
	if g.UI == "" {
		g.UI = "auto"
	}
	switch g.Images = strings.ToLower(strings.TrimSpace(g.Images)); g.Images {
	case "none", "no", "false":
		g.Images = "off"
	}
	if !slices.Contains(ImageModes, g.Images) {
		g.Images = "auto" // also a value Setup could not show or change
	}
	if !slices.Contains(WebImageModes, g.WebImages) {
		g.WebImages = "always"
	}
	if g.ImageZoom == 0 {
		g.ImageZoom = 100
	}
	g.ImageZoom = max(MinImageZoom, min(g.ImageZoom, MaxImageZoom))
	if g.FillColumn <= 0 {
		g.FillColumn = 72
	}
	if g.CheckInterval <= 0 {
		g.CheckInterval = 120
	}
	if g.ExpungeOnQuit == "" {
		g.ExpungeOnQuit = "no"
	}
	if g.EmptyTrashOnQuit == "" {
		g.EmptyTrashOnQuit = "no"
	}
	if g.ConfirmCount <= 0 {
		g.ConfirmCount = 20
	}
	if g.KeepRemovedDays == 0 {
		g.KeepRemovedDays = 30
	}
	if g.DeleteModel == "" {
		g.DeleteModel = DeleteTrash
	}
	if g.ShowHTML == "" {
		g.ShowHTML = "prefer-text"
	}
	if g.SortOrder == "" {
		g.SortOrder = "arrival"
	}
	if g.InitialScreen == "" {
		g.InitialScreen = "main"
	}
	for _, a := range c.Accounts {
		a.ApplyPreset()
	}
}

// What D (delete) does, as in Thunderbird.
const (
	// DeleteTrash moves the message to the Trash folder. In the Trash
	// folder D marks it; X then removes it for good.
	DeleteTrash = "trash"
	// DeleteMark flags the message \Deleted (Pine); X removes it.
	DeleteMark = "mark"
	// DeleteRemove removes the message for good at once, after a question.
	DeleteRemove = "remove"
)

// DeleteModels lists the delete models, safest first.
var DeleteModels = []string{DeleteTrash, DeleteMark, DeleteRemove}

// EmptyTrashFor returns empty_trash_on_quit of an account: no, ask or yes.
func (c *Config) EmptyTrashFor(a *Account) string {
	acct := ""
	if a != nil { // as DeleteModelFor
		acct = a.EmptyTrashOnQuit
	}
	for _, v := range []string{acct, c.General.EmptyTrashOnQuit} {
		switch v {
		case "no", "ask", "yes":
			return v
		}
	}
	return "no"
}

// DefaultUndoSeconds is how long a move waits when undo_seconds is not set.
const DefaultUndoSeconds = 60

// UndoWait returns how many seconds D and V wait before the mail moves
// (undo_seconds). 0 = no wait, no undo.
func (c *Config) UndoWait() int {
	p := c.General.UndoSeconds
	if p == nil {
		return DefaultUndoSeconds
	}
	return min(max(0, *p), 3600)
}

// DefaultUndoSendSeconds is how long a sent message waits when
// undo_send_seconds is not set. MaxUndoSendSeconds is its limit.
const (
	DefaultUndoSendSeconds = 10
	MaxUndoSendSeconds     = 300
)

// SendWait returns how many seconds a sent message waits before it goes
// to the server (undo_send_seconds). 0 = no wait, no undo.
func (c *Config) SendWait() int {
	p := c.General.UndoSendSeconds
	if p == nil {
		return DefaultUndoSendSeconds
	}
	return min(max(0, *p), MaxUndoSendSeconds)
}

// MaxNameWidth is the largest name_width Setup takes. The index gives
// the name less when the line has no room for it.
const MaxNameWidth = 200

// DefaultLinkLength is link_length when it is not set. MaxLinkLength is
// its limit.
const (
	DefaultLinkLength = 20
	MaxLinkLength     = 2000
)

// LinkLen returns how many characters of a web address the message text
// shows after its site (link_length). 0 = the whole address.
func (c *Config) LinkLen() int {
	p := c.General.LinkLength
	if p == nil {
		return DefaultLinkLength
	}
	return min(max(0, *p), MaxLinkLength)
}

// LocalTrashPrefix in trash_folder puts deleted mail in a folder of the
// local account: "local:Trash" is ~/mail/Trash.
const LocalTrashPrefix = "local:"

// DeleteModelFor returns the delete model of an account.
func (c *Config) DeleteModelFor(a *Account) string {
	for _, m := range DeleteModels {
		if a != nil && a.DeleteModel == m {
			return m
		}
	}
	for _, m := range DeleteModels {
		if c.General.DeleteModel == m {
			return m
		}
	}
	return DeleteTrash
}

// ApplyPreset fills in server settings for well known providers.
func (a *Account) ApplyPreset() {
	if a.Type == "" {
		a.Type = "imap"
	}
	switch a.Type {
	case "gmail":
		def(&a.IMAP, "imap.gmail.com:993")
		def(&a.SMTP, "smtp.gmail.com:587")
		def(&a.Auth, "oauth2")
		def(&a.OAuthProvider, "google")
		// No folder names: Gmail translates them ("[Gmail]/Gesendet").
		// The server marks them (SPECIAL-USE); the user confirms them.
	case "outlook", "office365", "microsoft":
		def(&a.IMAP, "outlook.office365.com:993")
		def(&a.SMTP, "smtp.office365.com:587")
		def(&a.Auth, "oauth2")
		def(&a.OAuthProvider, "microsoft")
	case "fastmail":
		def(&a.IMAP, "imap.fastmail.com:993")
		def(&a.SMTP, "smtp.fastmail.com:465")
	case "icloud":
		def(&a.IMAP, "imap.mail.me.com:993")
		def(&a.SMTP, "smtp.mail.me.com:587")
	case "pst":
		// An Outlook data file: the account has the name of the file.
		if a.Name == "" && a.Path != "" {
			a.Name = strings.TrimSuffix(filepath.Base(a.Path), filepath.Ext(a.Path))
		}
	case "local":
		// Pine's folders and names.
		def(&a.Path, "~/mail")
		def(&a.Sent, "sent-mail")
		def(&a.Drafts, "postponed-msgs")
		def(&a.Trash, "Trash")
		def(&a.SaveDefault, "saved-messages")
		def(&a.Email, LocalAddress())
		if a.SMTP == "" {
			def(&a.Sendmail, "/usr/sbin/sendmail -oi")
		}
	}
	def(&a.Auth, "password")
	def(&a.Username, a.Email)
	def(&a.SMTPUser, a.Username)
	def(&a.Inbox, "INBOX")
	if a.Name == "" {
		a.Name = a.Email
		if a.Name == "" {
			a.Name = a.Type
		}
	}
}

func def(s *string, v string) {
	if *s == "" {
		*s = v
	}
}

// Bool reads an optional bool with a default.
func Bool(p *bool, dflt bool) bool {
	if p == nil {
		return dflt
	}
	return *p
}

// LocalAddress is user@host, the address of local mail.
func LocalAddress() string {
	name := os.Getenv("USER")
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
		if i := strings.LastIndexAny(name, `\/`); i >= 0 { // Windows: DOMAIN\user
			name = name[i+1:]
		}
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "localhost"
	}
	return name + "@" + host
}

// ExpandHome expands only a leading ~ (a folder name: "$" in it is a
// letter, not a variable).
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	return p
}

// Expand expands a leading ~ and environment variables in a path.
func Expand(p string) string {
	if p == "" {
		return p
	}
	p = os.ExpandEnv(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[1:])
	}
	return p
}

// Account returns the account with the given name.
func (c *Config) Account(name string) *Account {
	for _, a := range c.Accounts {
		if a.Name == name {
			return a
		}
	}
	return nil
}
