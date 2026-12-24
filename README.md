# NeoPine

A modern terminal email client that looks  like [Pine](https://en.wikipedia.org/wiki/Pine_(email_client)) and [Alpine](https://en.wikipedia.org/wiki/Alpine_(email_client)).

![NeoPine in kitty: the index with the folder pane and the preview, and messages with pictures](docs/demo.gif)

Supported on MacOS, Linux, BSD, Windows, AIX, Solaris, Plan9.

## Running

Download a binary from [Releases](https://github.com/tenox7/neopine/releases).

Debian, Ubuntu:

```
sudo curl -fsSL -o /etc/apt/sources.list.d/tenox7.sources https://tenox7.github.io/apt/tenox7.sources
sudo apt update && sudo apt install neopine
```

Fedora, RHEL:

```
sudo curl -fsSL -o /etc/yum.repos.d/tenox7.repo https://tenox7.github.io/yum/tenox7.repo
sudo dnf install neopine
```

macOS, with Homebrew:

```
brew install tenox7/tap/neopine
```

If you have Go:

```
go run github.com/tenox7/neopine/cmd/neopine@latest
```


## Images

Pictures of a message show in its text. `V`, then Return on a picture, shows it in full size.

| Terminal | Protocol | In the text | Full size |
|---|---|---|---|
| kitty, Ghostty | kitty graphics | real pictures | yes |
| Konsole | kitty graphics | half blocks | yes |
| iTerm2, WezTerm | iTerm2 inline images | half blocks | yes |
| Windows Terminal (1.22 or later), foot, mlterm, Contour, xterm (`-ti vt340`), others with sixel | sixel | half blocks | yes |
| all others | none | half blocks | external viewer |

Half blocks are coarse pictures made of colored characters.
NeoPine asks the terminal which protocol it has. To set it by hand: `images = "kitty"`, `"sixel"`, `"iterm"` or `"external"` in the config. `images = "off"`: no pictures.
NeoPine for Windows does not ask the terminal: set `images = "sixel"` in Windows Terminal.
