package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// runLog is DIR/.neopine-backup/runs.log: one line for each run, so a
// person (and the BACKUP screen) can see when the last backup was made.
const runLog = stateDir + "/runs.log"

// LastRun is one line of the run log.
type LastRun struct {
	Time     time.Time `json:"time"`
	Status   string    `json:"status"` // ok | errors | stopped
	New      int       `json:"new"`
	Bytes    int64     `json:"bytes"`
	Messages int       `json:"messages"`
	Folders  int       `json:"folders"`
	Accounts int       `json:"accounts"`
	Errors   int       `json:"errors"`
}

func (r *run) logRun(stopped error) {
	l := LastRun{Time: time.Now().UTC().Truncate(time.Second), Status: "ok", New: r.res.New, Bytes: r.res.Bytes,
		Messages: r.res.Messages, Folders: r.res.Folders, Accounts: r.res.Accounts, Errors: r.res.Errors}
	switch {
	case stopped != nil:
		l.Status = "stopped"
	case r.res.Errors > 0:
		l.Status = "errors"
	}
	line, err := json.Marshal(l)
	if err != nil {
		return
	}
	w, err := r.f.Append(runLog)
	if err != nil {
		return
	}
	_, _ = w.Write(append(line, '\n'))
	_ = w.Close()
}

// Info tells about the backup in dir without changing it.
type Info struct {
	Exists bool
	Format string
	Last   *LastRun // the last run; nil when the log has none
}

// tailSize: the last run is in this much of the end of the log.
const tailSize = 4096

// Stat looks at the backup folder dir. A folder with no backup, or one
// that cannot be read, gives Exists = false.
func Stat(dir string) Info {
	var info Info
	if dir == "" {
		return info
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return info
	}
	defer root.Close()
	data, err := root.ReadFile(filepath.FromSlash(metaFile))
	if err != nil {
		return info
	}
	var m meta
	if !unsealJSON(data, &m) || !slices.Contains(Formats(), m.Format) {
		return info
	}
	info.Exists, info.Format = true, m.Format
	f, err := root.Open(filepath.FromSlash(runLog))
	if err != nil {
		return info
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > tailSize {
		if _, err := f.Seek(-tailSize, 2); err != nil {
			return info
		}
	}
	tail := make([]byte, tailSize)
	n, err := f.Read(tail)
	if n == 0 && err != nil && !errors.Is(err, os.ErrClosed) {
		return info
	}
	lines := bytes.Split(bytes.TrimRight(tail[:n], "\n"), []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		var l LastRun
		if json.Unmarshal(lines[i], &l) == nil && !l.Time.IsZero() {
			info.Last = &l
			break
		}
	}
	return info
}
