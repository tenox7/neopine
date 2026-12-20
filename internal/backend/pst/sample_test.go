package pst

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/msg"
)

// TestSamples reads real Outlook data files through the store:
// NEOPINE_TEST_PST_DIR names their folder. Every message is made and
// parsed. With NEOPINE_TEST_PST_OUT=FILE it writes a line for each
// message (folder, subject, the hashes of its attachments), to compare
// with another PST reader.
func TestSamples(t *testing.T) {
	dir := os.Getenv("NEOPINE_TEST_PST_DIR")
	if dir == "" {
		t.Skip("NEOPINE_TEST_PST_DIR is not set")
	}
	var lines []string
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	sort.Strings(files)
	ctx := context.Background()
	for _, name := range files {
		st, err := New(&config.Account{Name: "t", Type: "pst", Path: name}, backend.Env{})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Connect(ctx); err != nil {
			t.Errorf("%s: %v", filepath.Base(name), err)
			continue
		}
		folders, err := st.Folders(ctx)
		if err != nil {
			t.Fatal(err)
		}
		total, size := 0, 0
		for _, fo := range folders {
			state, err := st.Open(ctx, fo.Name)
			if err != nil {
				t.Errorf("%s %s: %v", filepath.Base(name), fo.Name, err)
				continue
			}
			envs, err := st.Envelopes(ctx, fo.Name, state.UIDs)
			if err != nil || len(envs) != len(state.UIDs) {
				t.Errorf("%s %s: %d envelopes of %d: %v", filepath.Base(name), fo.Name, len(envs), len(state.UIDs), err)
			}
			for _, uid := range state.UIDs {
				m, err := st.Fetch(ctx, fo.Name, uid)
				if err != nil {
					t.Errorf("%s %s %d: %v", filepath.Base(name), fo.Name, uid, err)
					continue
				}
				total++
				size += len(m.Raw)
				p, _ := msg.Parse(m.Raw, msg.Options{})
				var sums []string
				for _, a := range p.Attachments {
					if a.Type == "message/rfc822" {
						sums = append(sums, "message")
						continue
					}
					sum := sha256.Sum256(a.Body)
					sums = append(sums, fmt.Sprintf("%x", sum[:6]))
				}
				sort.Strings(sums)
				body := ""
				if part := firstText(p.Root); part != nil {
					sum := sha256.Sum256([]byte(strings.Join(strings.Fields(string(part.Body)), " ")))
					body = fmt.Sprintf("%x", sum[:6])
				}
				lines = append(lines, fmt.Sprintf("%s\t%s\t%s\t%s\t%s", filepath.Base(name), fo.Leaf(), strings.Join(strings.Fields(p.Subject), " "), strings.Join(sums, ","), body))
			}
		}
		fmt.Printf("%-18s %3d folders, %5d messages, %9d bytes as mail\n", filepath.Base(name), len(folders), total, size)
		st.Close()
	}
	if out := os.Getenv("NEOPINE_TEST_PST_OUT"); out != "" {
		sort.Strings(lines)
		os.WriteFile(out, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	}
}

// firstText is the first text/plain part that is not an attachment.
func firstText(p *msg.Part) *msg.Part {
	if p == nil {
		return nil
	}
	if p.Type == "text/plain" && p.Disposition != "attachment" {
		return p
	}
	for _, c := range p.Children {
		if t := firstText(c); t != nil {
			return t
		}
	}
	return nil
}
