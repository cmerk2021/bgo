package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// State is persisted as state.json in the task directory.
type State struct {
	Name          string     `json:"name"`
	Command       []string   `json:"command"`
	SupervisorPID int        `json:"supervisor_pid"`
	ChildPID      int        `json:"child_pid"`
	Started       time.Time  `json:"started"`
	Status        string     `json:"status"` // running | exited | signaled
	ExitCode      int        `json:"exit_code,omitempty"`
	Signal        string     `json:"signal,omitempty"`
	Ended         *time.Time `json:"ended,omitempty"`
}

func baseDir() string {
	if x := os.Getenv("XDG_STATE_HOME"); x != "" {
		return filepath.Join(x, "bgo")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "bgo")
}

func taskDir(name string) string   { return filepath.Join(baseDir(), name) }
func statePath(name string) string { return filepath.Join(taskDir(name), "state.json") }
func logPath(name string) string   { return filepath.Join(taskDir(name), "output.log") }
func sockPath(name string) string  { return filepath.Join(taskDir(name), "sock") }

func validName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return fmt.Errorf("invalid task name: %q", name)
	}
	return nil
}

func loadState(name string) (*State, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(statePath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no such task: %s", name)
	} else if err != nil {
		return nil, err
	}
	st := &State{}
	if err := json.Unmarshal(b, st); err != nil {
		return nil, fmt.Errorf("corrupt state for %s: %w", name, err)
	}
	return st, nil
}

// writeState replaces state.json atomically so readers never see a partial file.
func writeState(st *State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := statePath(st.Name) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, statePath(st.Name))
}

func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// isRunning treats a task marked running whose PIDs are both dead as exited.
func (s *State) isRunning() bool {
	return s.Status == "running" && (alive(s.SupervisorPID) || alive(s.ChildPID))
}

func (s *State) statusString() string {
	switch {
	case s.isRunning():
		return "running"
	case s.Status == "signaled":
		return fmt.Sprintf("signaled (%s)", s.Signal)
	case s.Status == "exited":
		return fmt.Sprintf("exited (%d)", s.ExitCode)
	default: // stale: supervisor died without recording an outcome
		return "exited (?)"
	}
}

var signalNames = map[syscall.Signal]string{
	syscall.SIGHUP: "SIGHUP", syscall.SIGINT: "SIGINT", syscall.SIGQUIT: "SIGQUIT",
	syscall.SIGILL: "SIGILL", syscall.SIGABRT: "SIGABRT", syscall.SIGBUS: "SIGBUS",
	syscall.SIGFPE: "SIGFPE", syscall.SIGKILL: "SIGKILL", syscall.SIGUSR1: "SIGUSR1",
	syscall.SIGSEGV: "SIGSEGV", syscall.SIGUSR2: "SIGUSR2", syscall.SIGPIPE: "SIGPIPE",
	syscall.SIGALRM: "SIGALRM", syscall.SIGTERM: "SIGTERM",
}

func signalName(s syscall.Signal) string {
	if n, ok := signalNames[s]; ok {
		return n
	}
	return fmt.Sprintf("signal %d", int(s))
}
