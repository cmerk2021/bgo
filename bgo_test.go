package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var bin string

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "bgo-test")
	bin = filepath.Join(dir, "bgo")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		os.Stderr.Write(out)
		os.Exit(1)
	}
	os.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func bgo(args ...string) (string, error) {
	out, err := exec.Command(bin, args...).CombinedOutput()
	return string(out), err
}

// spawn starts a task and arranges for it to be killed and removed afterwards.
func spawn(t *testing.T, name string, cmd ...string) {
	t.Helper()
	if out, err := bgo(append([]string{"spawn", name}, cmd...)...); err != nil {
		t.Fatalf("spawn: %v: %s", err, out)
	}
	t.Cleanup(func() { bgo("kill", name); waitLs(nil, name, "d ("); bgo("rm", name) })
}

// waitLs polls ls until name's row contains want; returns the row.
func waitLs(t *testing.T, name, want string) string {
	var row string
	for i := 0; i < 100; i++ {
		out, _ := bgo("ls")
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, name+" ") {
				row = l
			}
		}
		if strings.Contains(row, want) || (t == nil && row == "") {
			return row
		}
		time.Sleep(50 * time.Millisecond)
	}
	if t != nil {
		t.Fatalf("ls row for %s never contained %q: %q", name, want, row)
	}
	return row
}

func TestSpawnShowsRunning(t *testing.T) {
	spawn(t, "run", "sleep", "1000")
	waitLs(t, "run", "running")
}

func TestExitCodes(t *testing.T) {
	spawn(t, "ok", "sh", "-c", "exit 0")
	spawn(t, "bad", "sh", "-c", "exit 3")
	waitLs(t, "ok", "exited (0)")
	waitLs(t, "bad", "exited (3)")
}

func TestDuplicateName(t *testing.T) {
	spawn(t, "dup", "sleep", "1000")
	out, err := bgo("spawn", "dup", "sleep", "1000")
	if err == nil || !strings.Contains(out, "name already in use") {
		t.Fatalf("want 'name already in use' failure, got err=%v out=%q", err, out)
	}
}

func TestRm(t *testing.T) {
	spawn(t, "rm1", "sleep", "1000")
	waitLs(t, "rm1", "running")
	if _, err := bgo("rm", "rm1"); err == nil {
		t.Fatal("rm of running task should fail")
	}
	bgo("kill", "rm1")
	waitLs(t, "rm1", "signaled (SIGKILL)")
	if out, err := bgo("rm", "rm1"); err != nil {
		t.Fatalf("rm of exited task: %v: %s", err, out)
	}
	if out, _ := bgo("ls"); strings.Contains(out, "rm1") {
		t.Fatalf("rm1 still listed: %s", out)
	}
}

func TestStopHandlesSIGTERM(t *testing.T) {
	spawn(t, "term", "sh", "-c", `trap 'exit 0' TERM; while :; do sleep 0.1; done`)
	waitLs(t, "term", "running")
	time.Sleep(200 * time.Millisecond) // let the trap install
	if out, err := bgo("stop", "term"); err != nil {
		t.Fatalf("stop: %v: %s", err, out)
	}
	waitLs(t, "term", "exited (0)")
}
