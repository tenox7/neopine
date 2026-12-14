package auth

import "github.com/tenox7/neopine/internal/config"

// NeoPine's own OAuth clients, set when NeoPine is built (Makefile, oauth.mk,
// -ldflags -X). With one, the user only signs in with the browser and sets
// no client ID. A desktop client's secret is not secret (Google says so):
// it can be in the binary. An account's oauth_client_id overrides these.
var (
	GoogleClientID     string
	GoogleClientSecret string
	MicrosoftClientID  string
)

// Builtin tells if this NeoPine has its own client for the provider.
func Builtin(provider string) bool {
	id, _ := builtin(provider)
	return id != ""
}

func builtin(provider string) (id, secret string) {
	switch provider {
	case "google":
		return GoogleClientID, GoogleClientSecret
	case "microsoft":
		return MicrosoftClientID, ""
	}
	return "", ""
}

// withClient returns the account with a client ID: its own, else NeoPine's.
func withClient(acct *config.Account) *config.Account {
	if acct.OAuthClientID != "" {
		return acct
	}
	c := *acct
	c.OAuthClientID, c.OAuthClientSecret = builtin(acct.OAuthProvider)
	return &c
}
