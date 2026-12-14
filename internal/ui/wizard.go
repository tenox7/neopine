package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/discover"
)

// The add-account wizard asks one thing at a time on the prompt line:
// the email address, then it looks up the servers (known providers, the
// domain's autoconfig, Thunderbird's ISP database, MX, DNS SRV, a guess)
// and shows what it found. After the account connects, the folder roles
// screen makes the user confirm Sent, Drafts and Trash.

type discoveredMsg struct {
	acct *config.Account
	res  *discover.Result
	err  error
}

// addAccountWizard asks how to add the account: step by step, or all
// settings on one screen.
func addAccountWizard(a *App) tea.Cmd {
	a.Choose("Add an account:", []Key{K("W", "Wizard"), K("F", "Full form")}, func(a *App, k string) tea.Cmd {
		if k == "f" {
			a.Push(newAccountForm(&config.Account{}, nil))
			a.Status("Set email, then F finds the servers. S saves")
			return nil
		}
		return wizardStart(a)
	})
	a.prompt.Default = "w"
	return nil
}

// wizardStart asks one question at a time.
func wizardStart(a *App) tea.Cmd {
	c := &config.Account{}
	a.Choose("Account type (E: give the email address, NeoPine finds the servers; L: Unix mail, as Pine):", []Key{
		K("E", "Email"), K("L", "Local"), K("M", "Maildir"), K("D", "Demo"),
	}, func(a *App, k string) tea.Cmd {
		switch k {
		case "d":
			c.Type, c.Email = "demo", "you@neopine.example"
			return wizardName(a, c)
		case "l":
			return wizardLocal(a, c)
		case "m":
			c.Type = "maildir"
			a.Input("Maildir path: ", "~/Maildir", func(a *App, v string) tea.Cmd {
				c.Path = strings.TrimSpace(v)
				a.Input("Email address: ", "", func(a *App, v string) tea.Cmd {
					c.Email = strings.TrimSpace(v)
					a.Input("SMTP server for sending (host:port, empty: none): ", "", func(a *App, v string) tea.Cmd {
						c.SMTP = strings.TrimSpace(v)
						if c.SMTP != "" {
							return wizardPassword(a, c)
						}
						return wizardName(a, c)
					})
					return nil
				})
				return nil
			})
			return nil
		}
		return wizardEmail(a, c)
	})
	a.prompt.Default = "e"
	return nil
}

// wizardLocal sets up local mail as Pine reads it: the system mailbox
// and a folder directory, sent with sendmail or an SMTP server.
func wizardLocal(a *App, c *config.Account) tea.Cmd {
	c.Type = "local"
	spool := local.SystemMailbox()
	a.Input("System mailbox (INBOX): ", spool, func(a *App, v string) tea.Cmd {
		if v = strings.TrimSpace(v); v != spool {
			c.InboxPath = v
		}
		a.Input("Folder directory: ", "~/mail", func(a *App, v string) tea.Cmd {
			c.Path = strings.TrimSpace(v)
			a.Input("Email address: ", config.LocalAddress(), func(a *App, v string) tea.Cmd {
				c.Email = strings.TrimSpace(v)
				a.Input("SMTP server for sending (host:port, empty: sendmail): ", "", func(a *App, v string) tea.Cmd {
					c.SMTP = strings.TrimSpace(v)
					if c.SMTP != "" {
						return wizardPassword(a, c)
					}
					return wizardName(a, c)
				})
				return nil
			})
			return nil
		})
		return nil
	})
	return nil
}

func wizardEmail(a *App, c *config.Account) tea.Cmd {
	a.Input("Email address: ", "", func(a *App, v string) tea.Cmd {
		c.Email = strings.TrimSpace(v)
		at := strings.LastIndex(c.Email, "@")
		if at <= 0 || at == len(c.Email)-1 {
			a.Error("%q is not an email address", c.Email)
			return nil
		}
		domain := c.Email[at+1:]
		a.Status("Looking up mail servers for %s...", domain)
		send := a.send
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			f := &discover.Finder{Progress: func(step string) {
				if send != nil {
					send(statusMsg{text: step + "..."})
				}
			}}
			res, err := f.Find(ctx, c.Email)
			return discoveredMsg{acct: c, res: res, err: err}
		}
	})
	return nil
}

// handleDiscovered shows what the lookup found and lets the user take it
// or type the servers.
func (a *App) handleDiscovered(m discoveredMsg) tea.Cmd {
	c := m.acct
	if m.err != nil || m.res == nil {
		c.Type = "imap"
		a.Choose(fmt.Sprintf("No server settings found for %s. Type them:", c.Email),
			[]Key{K("W", "Step by step"), K("F", "Full form")}, func(a *App, k string) tea.Cmd {
				if k == "f" {
					a.Push(newAccountForm(c, nil))
					return nil
				}
				return wizardServers(a, c)
			})
		return nil
	}
	r := m.res
	switch r.Type {
	case "gmail", "outlook", "fastmail", "icloud":
		c.Type = r.Type
		c.ApplyPreset()
		desc := map[string]string{"gmail": "Google (Gmail)", "outlook": "Microsoft 365 / Outlook", "fastmail": "Fastmail", "icloud": "iCloud"}[r.Type]
		a.Choose(fmt.Sprintf("Found %s (%s). Use it?", desc, r.Source), []Key{K("Y", "Yes"), K("E", "Edit all")}, func(a *App, k string) tea.Cmd {
			if k == "e" {
				a.Push(newAccountForm(c, nil))
				return nil
			}
			if r.Type == "gmail" || r.Type == "outlook" {
				return wizardSignIn(a, c)
			}
			return wizardPassword(a, c)
		})
		a.prompt.Default = "y"
		return nil
	}
	c.Type = "imap"
	c.IMAP, c.IMAPTLS, c.SMTP, c.SMTPTLS, c.Username, c.Auth = r.IMAP, r.IMAPTLS, r.SMTP, r.SMTPTLS, r.Username, r.Auth
	smtp := "SMTP not found"
	if r.SMTP != "" {
		smtp = fmt.Sprintf("SMTP %s (%s)", r.SMTP, r.SMTPTLS)
	}
	a.Choose(fmt.Sprintf("Found (%s): IMAP %s (%s), %s. Use these?", r.Source, r.IMAP, r.IMAPTLS, smtp),
		[]Key{K("Y", "Yes"), K("E", "Edit all")}, func(a *App, k string) tea.Cmd {
			if k == "e" {
				a.Push(newAccountForm(c, nil))
				return nil
			}
			if c.SMTP == "" {
				return wizardServers(a, c)
			}
			if c.Auth == "oauth2" {
				a.Error("This server wants OAuth2 sign-in, which NeoPine knows only for Google and Microsoft. Using a password")
				c.Auth = "password"
			}
			return wizardPassword(a, c)
		})
	a.prompt.Default = "y"
	return nil
}

// wizardServers asks for the servers, filled with what is known.
func wizardServers(a *App, c *config.Account) tea.Cmd {
	domain := c.Email[strings.LastIndex(c.Email, "@")+1:]
	c.Auth = "password"
	a.Input("IMAP server (host:port; 993 = TLS, 143 = STARTTLS): ", firstNonEmpty(c.IMAP, "imap."+domain+":993"), func(a *App, v string) tea.Cmd {
		c.IMAP = strings.TrimSpace(v)
		return askSecurity(a, "IMAP", c.IMAP, "993", "143", &c.IMAPTLS, func(a *App) tea.Cmd {
			a.Input("SMTP server (host:port; 465 = TLS, 587 = STARTTLS): ", firstNonEmpty(c.SMTP, "smtp."+domain+":587"), func(a *App, v string) tea.Cmd {
				c.SMTP = strings.TrimSpace(v)
				return askSecurity(a, "SMTP", c.SMTP, "465", "587", &c.SMTPTLS, func(a *App) tea.Cmd {
					a.Input("User name: ", firstNonEmpty(c.Username, c.Email), func(a *App, v string) tea.Cmd {
						c.Username = strings.TrimSpace(v)
						return wizardPassword(a, c)
					})
					return nil
				})
			})
			return nil
		})
	})
	return nil
}

// askSecurity asks for TLS when the port does not say it.
func askSecurity(a *App, what, addr, tlsPort, startPort string, dst *string, next func(a *App) tea.Cmd) tea.Cmd {
	port := addr[strings.LastIndex(addr, ":")+1:]
	switch port {
	case tlsPort, startPort:
		*dst = ""
		return next(a)
	}
	a.Choose(fmt.Sprintf("Connection security for %s on port %s:", what, port),
		[]Key{K("T", "TLS"), K("S", "STARTTLS"), K("N", "None")}, func(a *App, k string) tea.Cmd {
			*dst = map[string]string{"t": "tls", "s": "starttls", "n": "none"}[k]
			return next(a)
		})
	a.prompt.Default = "t"
	return nil
}

func wizardSignIn(a *App, c *config.Account) tea.Cmd {
	a.Choose("Sign in how?", []Key{K("B", "Browser"), K("P", "App password")}, func(a *App, k string) tea.Cmd {
		if k == "p" {
			c.Auth = "password"
			return wizardPassword(a, c)
		}
		c.Auth = "oauth2"
		if auth.Builtin(c.OAuthProvider) {
			return wizardDelete(a, c)
		}
		if c.OAuthProvider == "google" || c.OAuthProvider == "microsoft" {
			a.Push(newOAuthGuide(c.OAuthProvider, func(a *App, id, secret string) tea.Cmd {
				c.OAuthClientID, c.OAuthClientSecret = id, secret
				return wizardDelete(a, c)
			}))
			return nil
		}
		label := "OAuth client ID (Google Cloud > Credentials > Desktop app): "
		if c.OAuthProvider == "microsoft" {
			label = "OAuth client ID (Azure > App registrations, public client): "
		}
		a.Input(label, "", func(a *App, v string) tea.Cmd {
			c.OAuthClientID = strings.TrimSpace(v)
			a.Input("OAuth client secret (empty if none): ", "", func(a *App, v string) tea.Cmd {
				c.OAuthClientSecret = strings.TrimSpace(v)
				return wizardDelete(a, c)
			})
			return nil
		})
		return nil
	})
	a.prompt.Default = "b"
	return nil
}

// wizardPassword asks for the password itself, hidden. NeoPine keeps it
// for the session and saves it in the keychain once the login works.
// A password command (password_cmd) is set in the account form.
func wizardPassword(a *App, c *config.Account) tea.Cmd {
	note := "NeoPine saves the password in the system keychain after the login works. " +
		"To use a password command (password_cmd) instead, leave this empty and set it in the account form."
	if !config.Bool(a.cfg.General.Keyring, true) {
		note = "The keychain is off: NeoPine keeps the password until you quit."
	}
	p := a.Input("Password (Return: ask when connecting): ", "", func(a *App, v string) tea.Cmd {
		if v != "" {
			if a.pendingPW == nil {
				a.pendingPW = map[*config.Account]string{}
			}
			a.pendingPW[c] = v
		}
		return wizardDelete(a, c)
	})
	p.Input.Mask = true
	p.Note = note
	return nil
}

// wizardDelete asks what D does in this account. Moving to Trash is the
// default and the safe choice.
func wizardDelete(a *App, c *config.Account) tea.Cmd {
	a.Choose("What should D (delete) do?", []Key{
		K("T", "Move to Trash"), K("M", "Mark only"), K("R", "Remove now"),
	}, func(a *App, k string) tea.Cmd {
		c.DeleteModel = map[string]string{"t": config.DeleteTrash, "m": config.DeleteMark, "r": config.DeleteRemove}[k]
		return wizardName(a, c)
	})
	a.prompt.Default = "t"
	return nil
}

func wizardName(a *App, c *config.Account) tea.Cmd {
	dflt := c.Email
	if c.Type == "demo" {
		dflt = "Demo"
	}
	a.Input("Name for this account: ", dflt, func(a *App, v string) tea.Cmd {
		c.Name = strings.TrimSpace(v)
		return wizardFinish(a, c)
	})
	return nil
}

func wizardFinish(a *App, c *config.Account) tea.Cmd {
	c.ApplyPreset()
	if a.cfg.Account(c.Name) != nil {
		c.Name = c.Name + " (2)"
	}
	return a.addAccount(c)
}
