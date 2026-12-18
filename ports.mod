// go.mod for the aix and plan9 programs (make ports, and the build "ports" in .goreleaser.yaml):
//   go build -modfile=ports.mod ./cmd/neopine
// It is go.mod with forks of the libraries that do not build for these systems yet.
// After a change of go.mod: copy go.mod here, keep these lines and the replace block,
// then run: go mod tidy -modfile=ports.mod
module github.com/tenox7/neopine

go 1.27.4

require (
	charm.land/bubbletea/v2 v2.2.0
	charm.land/lipgloss/v2 v2.1.1
	github.com/BurntSushi/toml v1.6.0
	github.com/charmbracelet/colorprofile v0.4.3
	github.com/charmbracelet/x/ansi v0.12.0
	github.com/emersion/go-message v0.18.2
	github.com/emersion/go-sasl v0.0.0-20241020182733-b788ff22d5a6
	github.com/emersion/go-smtp v0.26.0
	github.com/mattn/go-sixel v0.0.14
	github.com/rivo/uniseg v0.4.8-0.20261110175422-3a370411ca06
	github.com/zalando/go-keyring v0.2.8
	go.etcd.io/bbolt v1.5.1
	golang.org/x/net v0.64.0
	golang.org/x/oauth2 v0.38.0
	golang.org/x/sys v0.51.0
	golang.org/x/term v0.48.0
	golang.org/x/text v0.44.0
)

require (
	github.com/bits-and-blooms/bitset v1.24.6 // indirect
	github.com/charmbracelet/ultraviolet v0.0.0-20261204153200-39a299002c94 // indirect
	github.com/charmbracelet/x/exp/golden v0.1.0 // indirect
	github.com/charmbracelet/x/term v0.2.2 // indirect
	github.com/charmbracelet/x/termios v0.1.1 // indirect
	github.com/charmbracelet/x/windows v0.2.2 // indirect
	github.com/clipperhouse/displaywidth v0.11.0 // indirect
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/lucasb-eyer/go-colorful v1.4.1 // indirect
	github.com/mattn/go-runewidth v0.0.31 // indirect
	github.com/muesli/cancelreader v0.2.2 // indirect
	github.com/soniakeys/quant v1.0.0 // indirect
	github.com/xo/terminfo v1.0.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)

replace (
	charm.land/bubbletea/v2 => github.com/tenox7/bubbletea/v2 v2.0.0-20261217092552-93e0885e9bca
	github.com/charmbracelet/ultraviolet => github.com/tenox7/ultraviolet v0.0.0-20261217092552-b104589a5bc7
	github.com/charmbracelet/x/term => github.com/tenox7/x/term v0.0.0-20261217092552-170e395423a4
	github.com/charmbracelet/x/termios => github.com/tenox7/x/termios v0.0.0-20261215091207-d04202431435
	go.etcd.io/bbolt => github.com/tenox7/bbolt v0.0.0-20261218020835-de31ae60e63c
)
