# NeoPine's own OAuth clients

Gmail and Microsoft sign-in need an OAuth client: an app ID that Google or Microsoft gives to NeoPine.
Thunderbird has one from Mozilla. NeoPine needs its own.
The person who builds NeoPine makes it once. Users then only sign in with the browser.
Without one, NeoPine's account wizard shows these steps, and the user makes a client of their own.

Put the IDs in `oauth.mk` (git ignores it), then run `make`:

```
NEOPINE_GOOGLE_ID     = 1234-abcd.apps.googleusercontent.com
NEOPINE_GOOGLE_SECRET = GOCSPX-...
NEOPINE_MICROSOFT_ID  = 00000000-0000-0000-0000-000000000000
```

A desktop client's secret is not secret: Google says so. It is in the binary.
An account's `oauth_client_id` in config.toml overrides the built-in one.

## Google

1. Make a project, "NeoPine": https://console.cloud.google.com/projectcreate
2. Enable the Gmail API: https://console.cloud.google.com/apis/library/gmail.googleapis.com
3. Branding: app name "NeoPine", your support address: https://console.cloud.google.com/auth/branding
4. Audience: External, then "Publish app": https://console.cloud.google.com/auth/audience
   In "Testing", the sign-in stops after 7 days.
5. Data Access: add the scope `https://mail.google.com/`: https://console.cloud.google.com/auth/scopes
6. Clients > Create client > Desktop app. Copy the ID and the secret: https://console.cloud.google.com/auth/clients/create

The app is not verified. At sign-in Google says "Google hasn't verified this app":
push Advanced, then "Go to NeoPine".

The 100-account limit: at most 100 different Google accounts can ever sign in with this client.
One Gmail address counts once, on any number of computers. The count never goes back to 0.
For more, Google must verify NeoPine, with a paid security check each year.

## Microsoft

1. [entra.microsoft.com](https://entra.microsoft.com) > App registrations > New registration. It needs a free Azure account.
2. Name "NeoPine". Accounts: "any organizational directory and personal Microsoft accounts".
3. Redirect URI: "Public client/native (mobile & desktop)", `http://localhost`.
4. Authentication: "Allow public client flows" = Yes.
5. Copy the Application (client) ID. There is no secret.
