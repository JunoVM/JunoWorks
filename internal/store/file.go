// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JunoVM/junoworks/internal/model"
)

// MaxLog caps one step log on disk; the head is kept.
const MaxLog = 4 << 20

// File is the JSON-file Store. Layout under Root:
//
//	projects/NAME.json   workflows/NAME.wf   audit.jsonl
//	runs/ID/run.json  events.jsonl  logs/STEP.log  artifacts/STEP/...
type File struct {
	Root string
	mu   sync.Mutex
}

// DefaultRoot is $XDG_DATA_HOME/junoworks, else ~/.local/share/junoworks.
func DefaultRoot() (string, error) {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "junoworks"), nil
	}
	if h := os.Getenv("HOME"); h != "" {
		return filepath.Join(h, ".local/share/junoworks"), nil
	}
	return "", fmt.Errorf("no data directory (set XDG_DATA_HOME or HOME)")
}

// Open creates the tree (0700) and returns the store.
func Open(root string) (*File, error) {
	f := &File{Root: root}
	for _, d := range []string{"", "projects", "workflows", "runs"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			return nil, err
		}
	}
	return f, nil
}

func (f *File) p(parts ...string) string { return filepath.Join(append([]string{f.Root}, parts...)...) }

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// writeAtomic writes via a temp file in the same directory, fsync, rename.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	syncDir(dir)
	return nil
}

func appendSync(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	fh, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	if _, err := fh.Write(data); err != nil {
		return err
	}
	return fh.Sync()
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func okName(n string) error {
	if !model.ValidName(n) {
		return fmt.Errorf("bad name %q", n)
	}
	return nil
}

func okRun(id, step string) error {
	if !model.ValidRunID(id) {
		return fmt.Errorf("bad run id %q", id)
	}
	if step != "" && !model.ValidStep(step) {
		return fmt.Errorf("bad step name %q", step)
	}
	return nil
}

func (f *File) Projects() ([]model.Project, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []model.Project
	ents, err := os.ReadDir(f.p("projects"))
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var p model.Project
		if readJSON(f.p("projects", e.Name()), &p) == nil {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *File) Project(name string) (model.Project, error) {
	var p model.Project
	if err := okName(name); err != nil {
		return p, ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return p, readJSON(f.p("projects", name+".json"), &p)
}

func (f *File) PutProject(p model.Project) error {
	if err := okName(p.Name); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	f.mu.Lock()
	defer f.mu.Unlock()
	return writeAtomic(f.p("projects", p.Name+".json"), b)
}

func (f *File) DeleteProject(name string) error {
	if err := okName(name); err != nil {
		return ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.Remove(f.p("projects", name+".json")); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	syncDir(f.p("projects"))
	return nil
}

func (f *File) Workflows() ([]model.Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []model.Workflow
	ents, err := os.ReadDir(f.p("workflows"))
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".wf") {
			continue
		}
		if w, err := f.readWF(strings.TrimSuffix(e.Name(), ".wf")); err == nil {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *File) readWF(name string) (model.Workflow, error) {
	b, err := os.ReadFile(f.p("workflows", name+".wf"))
	if os.IsNotExist(err) {
		return model.Workflow{}, ErrNotFound
	}
	if err != nil {
		return model.Workflow{}, err
	}
	w, err := model.ParseWorkflow(string(b))
	if err != nil {
		return model.Workflow{}, err
	}
	return *w, nil
}

func (f *File) Workflow(name string) (model.Workflow, error) {
	if err := okName(name); err != nil {
		return model.Workflow{}, ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readWF(name)
}

func (f *File) PutWorkflow(w model.Workflow) error {
	if err := w.Validate(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return writeAtomic(f.p("workflows", w.Name+".wf"), []byte(w.Text))
}

func (f *File) DeleteWorkflow(name string) error {
	if err := okName(name); err != nil {
		return ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.Remove(f.p("workflows", name+".wf")); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	syncDir(f.p("workflows"))
	return nil
}

func (f *File) PutRun(r model.Run) error {
	if err := okRun(r.ID, ""); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	f.mu.Lock()
	defer f.mu.Unlock()
	return writeAtomic(f.p("runs", r.ID, "run.json"), b)
}

func (f *File) Run(id string) (model.Run, error) {
	var r model.Run
	if err := okRun(id, ""); err != nil {
		return r, ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return r, readJSON(f.p("runs", id, "run.json"), &r)
}

func (f *File) Runs() ([]model.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ents, err := os.ReadDir(f.p("runs"))
	if err != nil {
		return nil, err
	}
	var out []model.Run
	for _, e := range ents {
		var r model.Run
		if model.ValidRunID(e.Name()) && readJSON(f.p("runs", e.Name(), "run.json"), &r) == nil {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

func (f *File) AppendEvent(runID string, e model.Event) (model.Event, error) {
	if err := okRun(runID, ""); err != nil {
		return e, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	path := f.p("runs", runID, "events.jsonl")
	n := 0
	if b, err := os.ReadFile(path); err == nil {
		n = bytes.Count(b, []byte("\n"))
	}
	e.Seq = n + 1
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	b, _ := json.Marshal(e)
	return e, appendSync(path, append(b, '\n'))
}

func readLines[T any](path string) ([]T, error) {
	fh, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	var out []T
	sc := bufio.NewScanner(fh)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var v T
		if json.Unmarshal(sc.Bytes(), &v) == nil { // a torn last line is dropped
			out = append(out, v)
		}
	}
	return out, sc.Err()
}

func (f *File) Events(runID string) ([]model.Event, error) {
	if err := okRun(runID, ""); err != nil {
		return nil, ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return readLines[model.Event](f.p("runs", runID, "events.jsonl"))
}

func (f *File) AppendLog(runID, step string, data []byte) error {
	if err := okRun(runID, step); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	path := f.p("runs", runID, "logs", step+".log")
	if st, err := os.Stat(path); err == nil && st.Size() >= MaxLog {
		return nil
	}
	return appendSync(path, data)
}

func (f *File) SetLog(runID, step string, data []byte) error {
	if err := okRun(runID, step); err != nil {
		return err
	}
	if len(data) > MaxLog {
		data = data[:MaxLog]
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return writeAtomic(f.p("runs", runID, "logs", step+".log"), data)
}

func (f *File) Log(runID, step string) ([]byte, error) {
	if err := okRun(runID, step); err != nil {
		return nil, ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	b, err := os.ReadFile(f.p("runs", runID, "logs", step+".log"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	return b, err
}

func (f *File) AppendTranscript(runID, step string, line []byte) error {
	if err := okRun(runID, step); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	path := f.p("runs", runID, "transcripts", step+".jsonl")
	if st, err := os.Stat(path); err == nil && st.Size() >= MaxLog {
		return nil
	}
	return appendSync(path, append(bytes.TrimRight(line, "\n"), '\n'))
}

func (f *File) Transcript(runID, step string) ([]byte, error) {
	if err := okRun(runID, step); err != nil {
		return nil, ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	b, err := os.ReadFile(f.p("runs", runID, "transcripts", step+".jsonl"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	return b, err
}

func (f *File) ArtifactDir(runID, step string) (string, error) {
	if err := okRun(runID, step); err != nil || step == "" {
		return "", fmt.Errorf("bad run or step")
	}
	d := f.p("runs", runID, "artifacts", step)
	return d, os.MkdirAll(d, 0o700)
}

func (f *File) AppendAudit(e model.AuditEntry) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	b, _ := json.Marshal(e)
	f.mu.Lock()
	defer f.mu.Unlock()
	return appendSync(f.p("audit.jsonl"), append(b, '\n'))
}

func (f *File) Audit() ([]model.AuditEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return readLines[model.AuditEntry](f.p("audit.jsonl"))
}

var _ Store = (*File)(nil)
