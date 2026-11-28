//go:build unix

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shermanhuman/cartographer/internal/rebuild"
	"github.com/shermanhuman/cartographer/internal/store"
)

// SIGTERM to `cartographer mcp` mid-rebuild ends the server at once and
// leaves the rebuild, a detached child, to finish and import (#8).
func TestMCPSignalLeavesRebuildRunning(t *testing.T) {
	_, repo, ws := localWorkspace(t)
	db := filepath.Join(t.TempDir(), "carto.db")
	cli(t, db, "build", "--local", "--import", "--workspace", ws)
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "ahead")
	head := gitIn(t, repo, "rev-parse", "HEAD")
	started := filepath.Join(t.TempDir(), "started")
	toml, _ := os.ReadFile(filepath.Join(ws, "cartographer.toml"))
	os.WriteFile(filepath.Join(ws, "cartographer.toml"), bytes.Replace(toml, []byte(`["cat", "`), []byte(`["sh", "-c", "touch '`+started+`'; sleep 3; cat \"$0\"", "`), 1), 0o644)
	register(t, ws)
	realChild(t)

	self, _ := os.Executable()
	cmd := exec.Command(self, "mcp", "--db", db, "--no-pull")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "CARTOGRAPHER_TEST_CLI=1", "CARTOGRAPHER_NO_REBUILD=")
	stdin, _ := cmd.StdinPipe()
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.Discard, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	begun := time.Now()
	io.WriteString(stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"map_status","arguments":{}}}
`)
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
	}
	if _, err := os.Stat(started); err != nil {
		t.Fatalf("the rebuild's plugin never started; stderr:\n%s", stderr.String())
	}
	d := rebuild.Dir{Path: filepath.Dir(db)}
	cmd.Process.Signal(syscall.SIGTERM)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatalf("mcp did not exit after SIGTERM; stderr:\n%s", stderr.String())
	}
	if _, running := d.Running("mini"); !running {
		t.Fatal("the rebuild stopped with the server")
	}
	settle(t, d, "mini", begun)
	if st := d.Status("mini"); st != "" {
		t.Fatalf("the rebuild failed after the server exited: %s", st)
	}
	s, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t.Chdir(repo)
	if _, rep, err := newSession(&common{db: db}, s, nil).Query(context.Background()); err != nil || rep == nil || len(rep.Repos) == 0 || rep.Repos[0].Revision != head {
		t.Errorf("no snapshot of the new commit: %v %+v", err, rep.Repos)
	}
}

// A second Ctrl-C exits at once and takes the plugins with it: their
// process groups (which no longer get the terminal's signals) are killed,
// even a plugin that ignores SIGTERM.
func TestSecondInterruptKillsThePlugins(t *testing.T) {
	_, _, ws := localWorkspace(t)
	gpid := filepath.Join(t.TempDir(), "grandchild")
	toml, _ := os.ReadFile(filepath.Join(ws, "cartographer.toml"))
	os.WriteFile(filepath.Join(ws, "cartographer.toml"), bytes.Replace(toml, []byte(`["cat", "`), []byte(`["sh", "-c", "trap '' TERM; sleep 600 & echo $! > '`+gpid+`'; wait", "`), 1), 0o644)
	db := filepath.Join(t.TempDir(), "carto.db")
	self, _ := os.Executable()
	cmd := exec.Command(self, "build", "--local", "--import", "--workspace", ws, "--db", db)
	cmd.Env = append(os.Environ(), "CARTOGRAPHER_TEST_CLI=1")
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.Discard, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var pid int
	for deadline := time.Now().Add(20 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(gpid)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if pid == 0 {
		t.Fatalf("the plugin never started; stderr:\n%s", stderr.String())
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	cmd.Process.Signal(os.Interrupt)
	time.Sleep(500 * time.Millisecond) // the plugin ignores the group's SIGTERM
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("the TERM-ignoring plugin died on the first interrupt")
	}
	cmd.Process.Signal(os.Interrupt)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("the second interrupt did not exit")
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
	}
	t.Errorf("plugin %d survived the second interrupt", pid)
}

// SIGTERM to `cartographer extract scip` (a cancelled build) stops the
// indexer and removes the index's temporary directory.
func TestExtractSignalRemovesItsTempDir(t *testing.T) {
	bin, tmp, root := t.TempDir(), t.TempDir(), t.TempDir()
	started := filepath.Join(t.TempDir(), "started")
	os.WriteFile(filepath.Join(bin, "scip-go"), []byte("#!/bin/sh\ntouch '"+started+"'\nexec sleep 600\n"), 0o755)
	os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n"), 0o644)
	self, _ := os.Executable()
	cmd := exec.Command(self, "extract", "scip", "--lang", "go", "--repo", "x", "--root", root)
	cmd.Env = append(os.Environ(), "CARTOGRAPHER_TEST_CLI=1", "TMPDIR="+tmp, "PATH="+bin+":/usr/bin:/bin")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the indexer never started")
		}
	}
	cmd.Process.Signal(syscall.SIGTERM)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		t.Fatal("extract did not exit after SIGTERM")
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "cartographer-scip-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}
