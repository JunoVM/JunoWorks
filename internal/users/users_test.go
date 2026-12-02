// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

package users

import (
	"path/filepath"
	"testing"
)

func TestAddRemove(t *testing.T) {
	f := File{Path: filepath.Join(t.TempDir(), "sub", "users.json")}
	tok, err := f.Add("alice", Operator)
	if err != nil || len(tok) != 64 {
		t.Fatal(tok, err)
	}
	if _, err := f.Add("alice", Admin); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := f.Add("bad/name", Admin); err == nil {
		t.Fatal("bad name accepted")
	}
	if _, err := f.Add("bob", "root"); err == nil {
		t.Fatal("bad role accepted")
	}
	us, _ := f.Load()
	if len(us) != 1 || us[0].Hash != Hash(tok) || us[0].Hash == tok {
		t.Fatalf("%+v", us)
	}
	if err := f.Remove("alice"); err != nil {
		t.Fatal(err)
	}
	if us, _ := f.Load(); len(us) != 0 {
		t.Fatalf("%+v", us)
	}
	if f.Remove("alice") == nil {
		t.Fatal("removed twice")
	}
}
