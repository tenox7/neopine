package pst

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestSamples reads real .pst files: NEOPINE_TEST_PST_DIR names their
// folder. It reads every folder and every message, and prints the
// counts, to compare with another PST reader. NEOPINE_TEST_PST_SHOW=1
// prints a line for each message.
func TestSamples(t *testing.T) {
	dir := os.Getenv("NEOPINE_TEST_PST_DIR")
	if dir == "" {
		t.Skip("NEOPINE_TEST_PST_DIR is not set")
	}
	show := os.Getenv("NEOPINE_TEST_PST_SHOW") != ""
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	sort.Strings(files)
	for _, name := range files {
		f, err := Open(name)
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(name), err)
			continue
		}
		fmt.Printf("== %s: %s\n", filepath.Base(name), f.Kind())
		folders, err := f.Folders()
		if err != nil {
			t.Errorf("%s: folders: %v", filepath.Base(name), err)
		}
		for _, fo := range folders {
			list, err := f.Messages(fo.ID)
			if err != nil && fo.Count > 0 {
				t.Errorf("%s: %s: %v", filepath.Base(name), fo.Name, err)
			}
			text, html, atts, bytes, bad := 0, 0, 0, 0, 0
			for _, s := range list {
				m, err := f.Message(s.ID)
				if err != nil {
					bad++
					if show {
						fmt.Printf("     %#x %q: %v\n", s.ID, s.Subject, err)
					}
					continue
				}
				if m.Text != "" {
					text++
				}
				if m.HTML != "" {
					html++
				}
				atts += len(m.Attachments)
				for _, a := range m.Attachments {
					bytes += len(a.Data)
				}
				if show {
					fmt.Printf("     %#x %s %q from %q <%s> to %d, %d+%d chars, %d att, headers %d %s\n", s.ID, s.Date.Format("2006-01-02"), m.Subject, m.From.Name, m.From.Email,
						len(m.Recipients), len(m.Text), len(m.HTML), len(m.Attachments), len(m.Headers), strings.Join(m.Problems, "; "))
				}
			}
			fmt.Printf("  %-28q %-16s count %4d unread %3d: listed %4d, text %4d, html %4d, attachments %3d (%d bytes), bad %d\n",
				fo.Name, fo.Class, fo.Count, fo.Unread, len(list), text, html, atts, bytes, bad)
		}
		f.Close()
	}
}
