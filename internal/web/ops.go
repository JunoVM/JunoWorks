// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package web

import (
	"errors"
	"os"
	"strings"

	"github.com/JunoVM/junoworks/internal/model"
	"github.com/JunoVM/junoworks/internal/store"
)

func (s *Server) saveProject(u *principal, p model.Project, create bool) error {
	if err := p.Validate(); err != nil {
		return bad("%v", err)
	}
	if st, err := os.Stat(p.Workspace); err != nil || !st.IsDir() {
		return bad("workspace %s is not a directory", p.Workspace)
	}
	if p.Policy != "" {
		if st, err := os.Stat(p.Policy); err != nil || !st.Mode().IsRegular() {
			return bad("policy %s is not a readable file", p.Policy)
		}
	}
	_, err := u.St.Project(p.Name)
	switch {
	case err == nil && create:
		return &httpErr{409, "project " + p.Name + " exists"}
	case errors.Is(err, store.ErrNotFound) && !create:
		return store.ErrNotFound
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return err
	}
	return u.St.PutProject(p)
}

func (s *Server) deleteProject(p *principal, name string) error {
	ws, err := p.St.Workflows()
	if err != nil {
		return err
	}
	for _, w := range ws {
		if w.Project == name {
			return &httpErr{409, "workflow " + w.Name + " still uses this project"}
		}
	}
	return p.St.DeleteProject(name)
}

// saveWorkflow parses and stores a workflow text. With expect set the name in
// the text must match it.
func (s *Server) saveWorkflow(p *principal, text, expect string, create bool) (model.Workflow, error) {
	w, err := model.ParseWorkflow(text)
	if err != nil {
		return model.Workflow{}, bad("%v", err)
	}
	if expect != "" && w.Name != expect {
		return model.Workflow{}, bad("the workflow name cannot change here (file says %q)", w.Name)
	}
	proj, err := p.St.Project(w.Project)
	if err != nil {
		return model.Workflow{}, bad("unknown project %q", w.Project)
	}
	for _, st := range w.Steps {
		for _, o := range st.Options {
			if _, err := model.CheckOption(o, proj.Secrets); err != nil {
				return model.Workflow{}, bad("step %s: %v", st.Name, err)
			}
		}
	}
	_, err = p.St.Workflow(w.Name)
	switch {
	case err == nil && create:
		return model.Workflow{}, &httpErr{409, "workflow " + w.Name + " exists"}
	case errors.Is(err, store.ErrNotFound) && !create:
		return model.Workflow{}, store.ErrNotFound
	}
	if err := p.St.PutWorkflow(*w); err != nil {
		return model.Workflow{}, err
	}
	return *w, nil
}

func splitWords(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' })
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// tailLog returns at most n bytes from the end, as valid UTF-8.
func tailLog(b []byte, n int) string {
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return strings.ToValidUTF8(string(b), "?")
}
