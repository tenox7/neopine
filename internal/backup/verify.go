package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// Check is what Verify found.
type Check struct {
	Dir      string
	Format   string
	Accounts int
	Folders  int
	Copies   int // copies the state tells about
	Missing  int // copies that are not in the backup any more
	Changed  int // copies whose content is not what was written
	Extra    int // messages in the backup that the state does not know
	// Problems are the faults, one line each.
	Problems []string
}

// OK tells whether the backup holds all it should.
func (c *Check) OK() bool { return c.Missing == 0 && c.Changed == 0 && len(c.Problems) == 0 }

func (c *Check) problem(format string, args ...any) {
	if len(c.Problems) < maxProblems {
		c.Problems = append(c.Problems, fmt.Sprintf(format, args...))
	}
}

// Verify reads the backup in o.Dir and compares every copy with what the
// state says was written. It uses no network and changes nothing.
func Verify(ctx context.Context, o Options) (*Check, error) {
	o.Format = ""
	r, err := open(o, false)
	if err != nil {
		return nil, err
	}
	defer r.close()
	c := &Check{Dir: r.res.Dir, Format: r.format}
	accts, err := r.f.ReadDir(stateDir)
	if err != nil {
		return nil, err
	}
	sort.Slice(accts, func(i, j int) bool { return accts[i].Name() < accts[j].Name() })
	for _, a := range accts {
		if !a.IsDir() || !validComponent(a.Name()) {
			continue
		}
		if _, err := r.f.Lstat(path.Join(stateDir, a.Name(), "account.json")); err != nil {
			continue
		}
		c.Accounts++
		files, err := r.f.ReadDir(path.Join(stateDir, a.Name()))
		if err != nil {
			c.problem("%s: %v", a.Name(), err)
			continue
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Name() < files[j].Name() })
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return c, err
			}
			if !strings.HasSuffix(f.Name(), stateSuffix) || isTemp(f.Name()) {
				continue
			}
			r.verifyFolder(c, a.Name(), path.Join(stateDir, a.Name(), f.Name()))
		}
	}
	return c, ctx.Err()
}

func (r *run) verifyFolder(c *Check, acctDir, file string) {
	data, err := r.f.ReadFile(file)
	if err != nil {
		c.problem("%s: %v", file, err)
		return
	}
	h, _, ok := readHeader(data)
	if !ok {
		c.problem("%s: the state file is damaged (the next backup makes it again, when the folder is still on the server)", file)
		return
	}
	st := parseFolderState(data, h.Folder, file)
	where := acctDir + ": " + h.Folder
	c.Folders++
	c.Copies += st.copies
	if st.dirty {
		// A line that does not pass its check, or half a line at the
		// end: the copies told after it are not known.
		c.problem("%s: a part of the state file %s is damaged (the next backup makes it again, when the folder is still on the server)", where, file)
	}
	bx, err := r.w.open(path.Join(acctDir, st.path), false)
	if errors.Is(err, fs.ErrNotExist) {
		if st.copies > 0 {
			c.Missing += st.copies
			c.problem("%s: the mailbox is gone (%d messages)", where, st.copies)
		}
		return
	}
	if err != nil {
		c.Missing += st.copies
		c.problem("%s: the mailbox cannot be read (%d messages): %v", where, st.copies, err)
		return
	}
	defer bx.close()
	names, named, err := bx.names()
	if err != nil {
		c.Missing += st.copies
		c.problem("%s: the mailbox cannot be read (%d messages): %v", where, st.copies, err)
		return
	}
	missing, changed, extra := 0, 0, 0
	if named {
		on := map[string]bool{}
		for _, n := range names {
			on[n] = true
			id, known := st.files[n]
			if !known {
				extra++
				continue
			}
			raw, err := bx.read(n)
			if err != nil {
				c.problem("%s: %s: %v", where, n, err)
				changed++
				continue
			}
			if id != badID && exactID(raw) != id {
				changed++
				c.problem("%s: %s is not the message that was written", where, n)
			}
		}
		for n := range st.files {
			if !on[n] {
				missing++
			}
		}
	} else {
		have := map[string]int{}
		total := 0
		unread := 0
		err := bx.all(func(raw []byte, err error) error {
			if err != nil {
				unread++
			}
			have[copyID(raw, err)]++
			total++
			return nil
		})
		if unread > 0 {
			c.problem("%s: %d messages cannot be read (the mailbox is damaged)", where, unread)
		}
		if err != nil {
			c.Missing += st.copies
			c.problem("%s: the mailbox cannot be read (%d messages): %v", where, st.copies, err)
			return
		}
		matched := 0
		for id, n := range st.have {
			got := min(have[id], n)
			matched += got
			missing += n - got
		}
		extra = total - matched
		if missing > 0 && extra > 0 {
			// A message that changed is one that is missing and one
			// that nobody knows.
			n := min(missing, extra)
			changed, missing, extra = n, missing-n, extra-n
		}
	}
	if missing > 0 {
		c.problem("%s: %d messages are missing", where, missing)
	}
	if changed > 0 && !named {
		c.problem("%s: %d messages are not what was written", where, changed)
	}
	c.Missing += missing
	c.Changed += changed
	c.Extra += extra
}
