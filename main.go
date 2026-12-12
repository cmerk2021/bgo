// bgo: run and manage background tasks, each under a small supervisor process.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
)

const usageText = `usage: bgo <command> [args]

commands:
  spawn <name> <command...>  start a background task
  ls                         list tasks
  logs [-f] <name>           print a task's log (-f: follow)
  attach <name>              attach to the task's terminal (Ctrl+] detaches)
  stop <name>                SIGTERM, then SIGKILL after 5s
  kill <name>                SIGKILL immediately
  rm <name>                  delete an exited task
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "spawn":
		err = cmdSpawn(args)
	case "ls":
		err = cmdLs()
	case "logs":
		err = cmdLogs(args)
	case "attach":
		err = cmdAttach(args)
	case "stop":
		err = cmdStop(args)
	case "kill":
		err = cmdKill(args)
	case "rm":
		err = cmdRm(args)
	case "__supervise":
		err = supervise(args)
	case "help", "-h", "--help":
		fmt.Print(usageText)
	default:
		fmt.Fprintf(os.Stderr, "bgo: unknown command %q\n%s", cmd, usageText)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bgo:", err)
		os.Exit(1)
	}
}

func cmdSpawn(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: bgo spawn <name> <command...>")
	}
	name := args[0]
	if err := validName(name); err != nil {
		return err
	}
	if err := os.MkdirAll(baseDir(), 0o755); err != nil {
		return err
	}
	dir := taskDir(name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("name already in use: %s", name)
		}
		return err
	}
	fail := func(err error) error { os.RemoveAll(dir); return err }

	exe, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return fail(err)
	}
	defer devnull.Close()
	r, w, err := os.Pipe() // the supervisor reports startup on this pipe (fd 3)
	if err != nil {
		return fail(err)
	}
	defer r.Close()

	c := exec.Command(exe, append([]string{"__supervise", name}, args[1:]...)...)
	c.Stdin, c.Stdout, c.Stderr = devnull, devnull, devnull
	c.ExtraFiles = []*os.File{w}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		w.Close()
		return fail(err)
	}
	w.Close()
	c.Process.Release()

	line, _ := bufio.NewReader(r).ReadString('\n')
	line = strings.TrimSpace(line)
	switch {
	case line == "ok":
		fmt.Println(name)
		return nil
	case strings.HasPrefix(line, "error: "):
		return fail(errors.New(strings.TrimPrefix(line, "error: ")))
	default:
		return fail(errors.New("supervisor failed to start"))
	}
}

func cmdLs() error {
	entries, err := os.ReadDir(baseDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var states []*State
	for _, e := range entries {
		if st, err := loadState(e.Name()); err == nil {
			states = append(states, st)
		}
	}
	sort.Slice(states, func(i, j int) bool { return states[i].Started.Before(states[j].Started) })

	tw := tabwriter.NewWriter(os.Stdout, 0, 8, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATUS\tPID\tSTARTED")
	for _, st := range states {
		pid := "-"
		if st.isRunning() {
			pid = fmt.Sprint(st.ChildPID)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", st.Name, st.statusString(), pid, st.Started.Format("2006-01-02 15:04:05"))
	}
	return tw.Flush()
}

func cmdLogs(args []string) error {
	follow, name := false, ""
	for _, a := range args {
		switch {
		case a == "-f":
			follow = true
		case name == "":
			name = a
		default:
			return errors.New("usage: bgo logs [-f] <name>")
		}
	}
	if name == "" {
		return errors.New("usage: bgo logs [-f] <name>")
	}
	if _, err := loadState(name); err != nil {
		return err
	}
	f, err := os.Open(logPath(name))
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.Copy(os.Stdout, f); err != nil {
		return err
	}
	for follow { // runs until Ctrl+C kills the process
		time.Sleep(200 * time.Millisecond)
		if _, err := io.Copy(os.Stdout, f); err != nil {
			return err
		}
	}
	return nil
}

func cmdStop(args []string) error {
	st, err := taskArg(args, "stop")
	if err != nil {
		return err
	}
	if !st.isRunning() {
		return fmt.Errorf("task is not running: %s", st.Name)
	}
	syscall.Kill(-st.ChildPID, syscall.SIGTERM)
	if waitStopped(st.Name, 5*time.Second) {
		return nil
	}
	syscall.Kill(-st.ChildPID, syscall.SIGKILL)
	if !waitStopped(st.Name, 3*time.Second) {
		return fmt.Errorf("task did not stop: %s", st.Name)
	}
	return nil
}

func cmdKill(args []string) error {
	st, err := taskArg(args, "kill")
	if err != nil {
		return err
	}
	if !st.isRunning() {
		return fmt.Errorf("task is not running: %s", st.Name)
	}
	return syscall.Kill(-st.ChildPID, syscall.SIGKILL)
}

func cmdRm(args []string) error {
	st, err := taskArg(args, "rm")
	if err != nil {
		return err
	}
	if st.isRunning() {
		return fmt.Errorf("task is running, stop it first: %s", st.Name)
	}
	return os.RemoveAll(taskDir(st.Name))
}

// taskArg parses a single <name> argument and loads that task's state.
func taskArg(args []string, cmd string) (*State, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("usage: bgo %s <name>", cmd)
	}
	return loadState(args[0])
}

func waitStopped(name string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if st, err := loadState(name); err != nil || !st.isRunning() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}
