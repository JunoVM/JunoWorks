// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package store

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/JunoVM/junoworks/internal/model"
)

func TestAtomicAndPerms(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st.PutRun(model.Run{ID: "000000000001", Workflow: strings.Repeat("x", i+1)})
		}(i)
	}
	wg.Wait()
	r, err := st.Run("000000000001")
	if err != nil || r.Workflow == "" {
		t.Fatalf("%v %+v", err, r)
	}
	ents, _ := os.ReadDir(filepath.Join(st.Root, "runs", "000000000001"))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".tmp") {
			t.Fatalf("leftover %s", e.Name())
		}
	}
	fi, _ := os.Stat(filepath.Join(st.Root, "runs", "000000000001", "run.json"))
	di, _ := os.Stat(filepath.Join(st.Root, "runs"))
	if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
		t.Fatalf("modes %v %v", fi.Mode(), di.Mode())
	}
}

func TestPathTraversalAndTornLine(t *testing.T) {
	st, _ := Open(t.TempDir())
	if _, err := st.Project("../x"); err != ErrNotFound {
		t.Fatal(err)
	}
	if st.AppendLog("../../etc", "a", []byte("x")) == nil || st.SetLog("000000000001", "../a", nil) == nil {
		t.Fatal("bad names accepted")
	}
	st.AppendEvent("000000000001", model.Event{Type: "run", Msg: "a"})
	f, _ := os.OpenFile(filepath.Join(st.Root, "runs", "000000000001", "events.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"seq":2,"ty`) // torn write
	f.Close()
	ev, err := st.Events("000000000001")
	if err != nil || len(ev) != 1 {
		t.Fatalf("%v %v", err, ev)
	}
}
