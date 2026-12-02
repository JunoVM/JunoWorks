// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later

// Command junoworks is the web app for projects and workflows on juno.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/JunoVM/junoworks/internal/engine"
	"github.com/JunoVM/junoworks/internal/store"
	"github.com/JunoVM/junoworks/internal/supervisor"
	"github.com/JunoVM/junoworks/internal/users"
	"github.com/JunoVM/junoworks/internal/web"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "run":
		err = runCmd(os.Args[2:])
	case "user":
		err = userCmd(os.Args[2:])
	case "token":
		err = tokenCmd()
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "junoworks:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: junoworks serve [--port N] [--listen ADDR] [--data DIR] [--parallel N]\n"+
		"       junoworks run [--no-wait] WORKFLOW\n       junoworks token\n"+
		"       junoworks user add|rm|list [--data DIR] [NAME [viewer|operator|admin]]")
	os.Exit(2)
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	port := fs.Int("port", 8787, "TCP port on 127.0.0.1 (0 picks one)")
	listen := fs.String("listen", "", "explicit HOST:PORT; refused unless 127.0.0.1 (or -insecure-remote)")
	data := fs.String("data", "", "data directory (default $XDG_DATA_HOME/junoworks)")
	remote := fs.Bool("insecure-remote", false, "allow -listen on a non-loopback address")
	jsock := fs.String("junocode", "", "junocode socket for agent steps (default the user's daemon)")
	jbin := fs.String("junocode-bin", "", "junocode binary: start and supervise a daemon for the owner (unless -junocode is set) and one per tenant user")
	stable := fs.Bool("stable-token", os.Getenv("JUNOWORKS_STABLE_TOKEN") == "1", "keep the login token across restarts (stored 0600 in the data dir)")
	par := fs.Int("parallel", 4, "concurrent cell steps")
	fs.Parse(args)

	root := *data
	if root == "" {
		var err error
		if root, err = store.DefaultRoot(); err != nil {
			return err
		}
	}
	st, err := store.Open(root)
	if err != nil {
		return err
	}
	var sup *supervisor.Supervisor
	if *jbin != "" {
		sup = &supervisor.Supervisor{Bin: *jbin}
		defer sup.Stop()
		if *jsock == "" {
			// the owner's daemon: config under DATA/owner/juno/config/junocode/config
			if *jsock, err = sup.Start(os.Getenv("USER"), filepath.Join(root, "owner"), os.Environ()); err != nil {
				return err
			}
		}
	}
	eng := engine.New(engine.Config{Store: st, MaxParallel: *par, JunocodeSock: *jsock})
	if err := eng.Recover(); err != nil {
		return fmt.Errorf("recover: %v", err)
	}
	auth := web.NewAuth()
	if *stable {
		tok, err := web.StableToken(root)
		if err != nil {
			return err
		}
		auth = web.NewAuthToken(tok)
	}
	rdir, err := web.RuntimeDir()
	if err != nil {
		return err
	}
	tokPath, err := web.WriteToken(rdir, auth.Token)
	if err != nil {
		return err
	}
	srv, err := web.New(st, eng, auth)
	if err != nil {
		return err
	}
	srv.UsersPath = filepath.Join(root, "users.json")
	var tenants []*engine.Engine
	if err := addTenants(root, *par, auth, srv, &tenants, sup); err != nil {
		return err
	}

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	if *listen != "" {
		addr = *listen
		if *remote {
			log.Printf("WARNING: listening on %s: the token is the only protection and traffic is unencrypted", addr)
		}
	}
	tl, err := web.Listen(addr, *remote)
	if err != nil {
		return err
	}
	srv.AllowAddr(tl.Addr())

	sock := filepath.Join(rdir, "sock")
	os.Remove(sock)
	ul, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	os.Chmod(sock, 0o600)
	ul = web.PeerListener(ul)

	tsrv := &http.Server{Handler: srv.Handler(false), ReadHeaderTimeout: 10 * time.Second}
	usrv := &http.Server{Handler: srv.Handler(true), ReadHeaderTimeout: 10 * time.Second}
	go tsrv.Serve(tl)
	go usrv.Serve(ul)
	fmt.Printf("listening on http://%s\n", tl.Addr())
	fmt.Printf("token: %s\n", auth.Token)
	fmt.Printf("open: http://%s/login?token=%s\n", tl.Addr(), auth.Token)
	fmt.Printf("token file: %s\nsocket: %s\n", tokPath, sock)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	eng.Shutdown(30 * time.Second)
	for _, t := range tenants {
		t.Shutdown(30 * time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tsrv.Shutdown(ctx)
	usrv.Shutdown(ctx)
	if sup != nil {
		sup.Stop()
	}
	os.Remove(sock)
	return nil
}

// addTenants gives every configured user a private store, a private juno
// state tree (XDG dirs) and an engine of their own.
func addTenants(root string, par int, auth *web.Auth, srv *web.Server, engs *[]*engine.Engine, sup *supervisor.Supervisor) error {
	us, err := users.File{Path: filepath.Join(root, "users.json")}.Load()
	if err != nil {
		return err
	}
	for _, u := range us {
		if u.Name == srv.User {
			return fmt.Errorf("user %s is the server owner", u.Name)
		}
		base := filepath.Join(root, "tenants", u.Name)
		st, err := store.Open(filepath.Join(base, "data"))
		if err != nil {
			return err
		}
		env := tenantEnv(filepath.Join(base, "juno"))
		for _, d := range []string{"data", "state", "config", "cache"} {
			if err := os.MkdirAll(filepath.Join(base, "juno", d), 0o700); err != nil {
				return err
			}
		}
		jsock := filepath.Join(base, "junocode.sock")
		if sup != nil {
			if jsock, err = sup.Start(u.Name, base, os.Environ()); err != nil {
				return err
			}
		}
		eng := engine.New(engine.Config{Store: st, MaxParallel: par, Env: env, JunocodeSock: jsock})
		if err := eng.Recover(); err != nil {
			return fmt.Errorf("recover %s: %v", u.Name, err)
		}
		auth.AddUser(u.Name, u.Role, u.Hash)
		auth.SetDisplay(u.Name, u.Display, u.Disabled)
		srv.AddTenant(u.Name, st, eng)
		*engs = append(*engs, eng)
	}
	return nil
}

func tenantEnv(dir string) []string {
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "XDG_") {
			env = append(env, e)
		}
	}
	return append(env, "XDG_DATA_HOME="+dir+"/data", "XDG_STATE_HOME="+dir+"/state",
		"XDG_CONFIG_HOME="+dir+"/config", "XDG_CACHE_HOME="+dir+"/cache")
}

func userCmd(args []string) error {
	fs := flag.NewFlagSet("user", flag.ExitOnError)
	data := fs.String("data", "", "data directory (default $XDG_DATA_HOME/junoworks)")
	if len(args) < 1 {
		usage()
	}
	fs.Parse(args[1:])
	root := *data
	if root == "" {
		var err error
		if root, err = store.DefaultRoot(); err != nil {
			return err
		}
	}
	f := users.File{Path: filepath.Join(root, "users.json")}
	switch args[0] {
	case "add":
		if fs.NArg() != 2 {
			usage()
		}
		tok, err := f.Add(fs.Arg(0), fs.Arg(1))
		if err != nil {
			return err
		}
		fmt.Println("token:", tok)
		fmt.Println("restart the server to load the user")
	case "rm":
		if fs.NArg() != 1 {
			usage()
		}
		return f.Remove(fs.Arg(0))
	case "list":
		us, err := f.Load()
		if err != nil {
			return err
		}
		for _, u := range us {
			fmt.Printf("%s\t%s\n", u.Name, u.Role)
		}
	default:
		usage()
	}
	return nil
}

func tokenCmd() error {
	rdir, err := web.RuntimeDir()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(rdir, "token"))
	if err != nil {
		return fmt.Errorf("no token (is the server running?): %v", err)
	}
	fmt.Print(string(b))
	return nil
}

func unixClient() (*http.Client, error) {
	rdir, err := web.RuntimeDir()
	if err != nil {
		return nil, err
	}
	sock := filepath.Join(rdir, "sock")
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}}, nil
}

func call(c *http.Client, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, "http://junoworks"+path, rd)
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the server socket: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		json.Unmarshal(b, &e)
		return fmt.Errorf("%s: %s", resp.Status, e.Error)
	}
	return json.Unmarshal(b, out)
}

type stepInfo struct {
	Name, Kind, State, Error string
	Exit                     int
}

func runCmd(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	nowait := fs.Bool("no-wait", false, "print the run id and return")
	fs.Parse(args)
	if fs.NArg() != 1 {
		usage()
	}
	c, err := unixClient()
	if err != nil {
		return err
	}
	var run struct {
		ID, State string
		Steps     []stepInfo
	}
	if err := call(c, "POST", "/api/workflows/"+fs.Arg(0)+"/run", nil, &run); err != nil {
		return err
	}
	fmt.Println("run", run.ID)
	if *nowait {
		return nil
	}
	seen := map[string]string{}
	for {
		time.Sleep(400 * time.Millisecond)
		if err := call(c, "GET", "/api/runs/"+run.ID, nil, &run); err != nil {
			return err
		}
		for _, s := range run.Steps {
			if seen[s.Name] == s.State {
				continue
			}
			seen[s.Name] = s.State
			fmt.Printf("  %-20s %s", s.Name, s.State)
			if s.Error != "" {
				fmt.Printf(" (%s)", s.Error)
			}
			fmt.Println()
			if s.State == "waiting" {
				fmt.Println("    approve it in the web UI")
			}
			if s.Kind == "cell" && (s.State == "succeeded" || s.State == "failed") {
				var l struct{ Log string }
				if call(c, "GET", "/api/runs/"+run.ID+"/steps/"+s.Name+"/log", nil, &l) == nil && l.Log != "" {
					fmt.Println(indent(l.Log))
				}
			}
		}
		switch run.State {
		case "running":
			continue
		case "succeeded":
			fmt.Println("run succeeded")
			return nil
		default:
			return fmt.Errorf("run %s", run.State)
		}
	}
}

func indent(s string) string {
	return "    | " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n    | ")
}
