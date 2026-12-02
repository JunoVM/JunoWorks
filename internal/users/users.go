// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

// Package users keeps the accounts of a multi-user junoworks: a name, a role
// and the hash of an API token. Every user owns a private data tree.
package users

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/JunoVM/junoworks/internal/model"
)

// Roles, weakest first.
const (
	Viewer   = "viewer"   // read only
	Operator = "operator" // also start, cancel and decide runs
	Admin    = "admin"    // also manage projects, workflows and users
)

// RoleRank orders roles; unknown roles rank 0 (no access).
func RoleRank(r string) int {
	switch r {
	case Viewer:
		return 1
	case Operator:
		return 2
	case Admin:
		return 3
	}
	return 0
}

// User is one account. Hash is the hex SHA-256 of the token.
type User struct {
	Name string `json:"name"`
	Role string `json:"role"`
	Hash string `json:"hash"`
	// Display is a free-form label; Disabled blocks every login.
	Display  string `json:"display,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// Hash returns the stored form of a token.
func Hash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// File is the users database, a JSON file.
type File struct{ Path string }

// Load reads all users; a missing file is an empty list.
func (f File) Load() ([]User, error) {
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var us []User
	if err := json.Unmarshal(b, &us); err != nil {
		return nil, fmt.Errorf("%s: %v", f.Path, err)
	}
	return us, nil
}

func (f File) save(us []User) error {
	sort.Slice(us, func(i, j int) bool { return us[i].Name < us[j].Name })
	b, _ := json.MarshalIndent(us, "", "  ")
	tmp := f.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.Path)
}

// Add creates a user and returns the new token, shown once.
func (f File) Add(name, role string) (string, error) {
	if !model.ValidName(name) {
		return "", fmt.Errorf("bad user name %q", name)
	}
	if RoleRank(role) == 0 {
		return "", fmt.Errorf("bad role %q (viewer, operator, admin)", role)
	}
	us, err := f.Load()
	if err != nil {
		return "", err
	}
	for _, u := range us {
		if u.Name == name {
			return "", fmt.Errorf("user %s exists", name)
		}
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b)
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return "", err
	}
	return tok, f.save(append(us, User{Name: name, Role: role, Hash: Hash(tok)}))
}

// Remove deletes a user; the user's data tree is left in place.
func (f File) Remove(name string) error {
	us, err := f.Load()
	if err != nil {
		return err
	}
	for i, u := range us {
		if u.Name == name {
			return f.save(append(us[:i], us[i+1:]...))
		}
	}
	return fmt.Errorf("no user %s", name)
}

// Update changes one user under fn and saves the file.
func (f File) Update(name string, fn func(*User)) error {
	us, err := f.Load()
	if err != nil {
		return err
	}
	for i := range us {
		if us[i].Name == name {
			fn(&us[i])
			return f.save(us)
		}
	}
	return fmt.Errorf("no user %s", name)
}

// NewToken makes a fresh random token.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
