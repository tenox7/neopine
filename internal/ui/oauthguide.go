package ui

import (
	"fmt"
	"regexp"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// oauthStep is one step of making an OAuth client, and its web page.
type oauthStep struct{ text, url string }

var googleSteps = []oauthStep{
	{`Make a project, e.g. "NeoPine". It stays selected at the top of each page.`,
		"https://console.cloud.google.com/projectcreate"},
	{`Turn on the Gmail API: push Enable.`,
		"https://console.cloud.google.com/apis/library/gmail.googleapis.com"},
	{`Branding: app name "NeoPine", your address as the support email.`,
		"https://console.cloud.google.com/auth/branding"},
	{`Audience: External. Then push "Publish app". (In "Testing" the sign-in stops after 7 days.)`,
		"https://console.cloud.google.com/auth/audience"},
	{`Data Access: "Add or remove scopes", add https://mail.google.com/ and save.`,
		"https://console.cloud.google.com/auth/scopes"},
	{`Clients: Create client, type "Desktop app". Copy the client ID and the client secret.`,
		"https://console.cloud.google.com/auth/clients/create"},
}

var microsoftSteps = []oauthStep{
	{`App registrations: New registration. It needs a free Azure account.`,
		"https://portal.azure.com/#view/Microsoft_AAD_RegisteredApps/ApplicationsListBlade"},
	{`Name "NeoPine". Account types: "any organizational directory and personal Microsoft accounts". Redirect URI: "Public client/native (mobile & desktop)", http://localhost. Push Register.`,
		""},
	{`Authentication: "Allow public client flows" = Yes. Save.`, ""},
	{`Overview: copy the "Application (client) ID". There is no secret.`, ""},
}

// OAuthGuide shows how to make an OAuth client for Google or Microsoft,
// then asks for its ID (and secret). Used when this NeoPine has none built in.
type OAuthGuide struct {
	*TextScreen
	provider string
	steps    []oauthStep
	done     func(a *App, id, secret string) tea.Cmd
}

func newOAuthGuide(provider string, done func(a *App, id, secret string) tea.Cmd) *OAuthGuide {
	s := &OAuthGuide{provider: provider, steps: googleSteps, done: done}
	who, title := "Google", "GMAIL SIGN-IN SETUP"
	if provider == "microsoft" {
		s.steps, who, title = microsoftSteps, "Microsoft", "MICROSOFT SIGN-IN SETUP"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Sign-in with the browser needs an OAuth client: an app ID from %s.\n", who)
	b.WriteString("This NeoPine has none built in. Make one now. You do it once: about 10 minutes.\n")
	b.WriteString("Push a step's number to open its page in the browser.\n\n")
	for i, st := range s.steps {
		fmt.Fprintf(&b, "%d  %s\n", i+1, st.text)
		if st.url != "" {
			fmt.Fprintf(&b, "   %s\n", st.url)
		}
		b.WriteString("\n")
	}
	if provider == "microsoft" {
		b.WriteString("Then push C and paste the client ID.\n")
	} else {
		b.WriteString("Then push C and paste the client ID and the client secret.\n\n")
		b.WriteString(`At sign-in Google says "Google hasn't verified this app". Push Advanced, then "Go to NeoPine". It is your own app.` + "\n")
	}
	s.TextScreen = newTextScreen(title, b.String())
	return s
}

func (s *OAuthGuide) Keys(a *App) []Key {
	return []Key{K("?", "Help"), K("<", "Cancel"), K("C", "Continue"),
		{Label: fmt.Sprintf("1-%d", len(s.steps)), Name: "Open page", Bind: "1"},
		K("-", "PrevPage"), K("Spc", "NextPage")}
}

func (s *OAuthGuide) Help() string { return helpOAuthGuide }

func (s *OAuthGuide) HandleKey(a *App, k string, m tea.KeyPressMsg) (tea.Cmd, bool) {
	switch {
	case k == "c":
		s.ask(a)
		return nil, true
	case k == "<" || k == "e" || k == "esc" || k == "left":
		a.Pop()
		a.Status("Cancelled")
		return nil, true
	case len(k) == 1 && k[0] >= '1' && k[0] <= '9':
		n := int(k[0] - '1')
		if n >= len(s.steps) {
			return nil, true
		}
		if u := s.steps[n].url; u != "" {
			return a.openURL(u), true
		}
		a.Status("Step %d is on the page of step %d", n+1, s.pageOf(n)+1)
		return nil, true
	}
	return s.TextScreen.HandleKey(a, k, m)
}

// pageOf finds the step whose page step n is on: the last one with a URL.
func (s *OAuthGuide) pageOf(n int) int {
	for n > 0 && s.steps[n].url == "" {
		n--
	}
	return n
}

var (
	googleID = regexp.MustCompile(`^[0-9]+-[0-9a-z]+\.apps\.googleusercontent\.com$`)
	azureID  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// ask asks for the client ID and secret, then closes the guide.
func (s *OAuthGuide) ask(a *App) {
	a.Input("Client ID: ", "", func(a *App, id string) tea.Cmd {
		id = strings.TrimSpace(id)
		switch {
		case s.provider == "google" && !googleID.MatchString(id):
			a.Status("A Google client ID ends in .apps.googleusercontent.com. Push C to try again")
			return nil
		case s.provider == "microsoft" && !azureID.MatchString(id):
			a.Status("A Microsoft client ID looks like 00000000-0000-0000-0000-000000000000. Push C to try again")
			return nil
		case s.provider == "microsoft":
			return s.finish(a, id, "")
		}
		a.Input("Client secret: ", "", func(a *App, secret string) tea.Cmd {
			secret = strings.TrimSpace(secret)
			if secret == "" {
				a.Status("Google needs the client secret too. Push C to try again")
				return nil
			}
			return s.finish(a, id, secret)
		})
		return nil
	})
}

func (s *OAuthGuide) finish(a *App, id, secret string) tea.Cmd {
	if a.top() == Screen(s) {
		a.Pop()
	}
	return s.done(a, id, secret)
}
