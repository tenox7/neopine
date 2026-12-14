// Package osopen opens files and web links in other programs: the
// system's opener (open, xdg-open, the Windows shell) or a command the
// user chose, such as "open -a Preview".
package osopen

import (
	"os"
	"os/exec"
	"runtime"
)

// System is the name of the system's opener, for messages.
func System() string {
	switch runtime.GOOS {
	case "darwin":
		return "open"
	case "windows":
		return "the Windows shell"
	}
	return "xdg-open"
}

// Command builds the command that opens target. command, when set, is a
// shell command; target is added to it as one quoted argument.
func Command(target, command string) *exec.Cmd {
	switch {
	case command != "" && runtime.GOOS == "windows":
		return exec.Command("cmd", "/c", command+` "`+target+`"`)
	case command != "":
		return exec.Command("sh", "-c", command+` "$1"`, "sh", target)
	case runtime.GOOS == "darwin":
		return exec.Command("open", target)
	case runtime.GOOS == "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	}
	return exec.Command("xdg-open", target)
}

// Open opens target and does not wait for the program to end. The
// program's output does not go to the terminal the UI draws on.
func Open(target, command string) error {
	c := Command(target, command)
	if devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0); err == nil {
		c.Stdin, c.Stdout, c.Stderr = devnull, devnull, devnull
		defer devnull.Close()
	}
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait() // reap the child
	return nil
}
