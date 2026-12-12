package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// supervise runs the task in a PTY, logs its output, serves attach clients,
// records the outcome, and exits. fd 3 is a pipe back to `bgo spawn`.
func supervise(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: bgo __supervise <name> <command...>")
	}
	syscall.CloseOnExec(3) // don't leak the report pipe into the task
	report := os.NewFile(3, "report")
	reported := false
	ready := func(err error) {
		if reported {
			return
		}
		reported = true
		if err != nil {
			fmt.Fprintln(report, "error:", err)
		} else {
			fmt.Fprintln(report, "ok")
		}
		report.Close()
	}
	err := runTask(args[0], args[1:], ready)
	ready(err)
	return err
}

func runTask(name string, argv []string, ready func(error)) error {
	logf, err := os.OpenFile(logPath(name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	ln, err := net.Listen("unix", sockPath(name))
	if err != nil {
		return err
	}
	defer ln.Close()

	c := exec.Command(argv[0], argv[1:]...) // pty.Start gives it a new session and process group
	ptmx, err := pty.Start(c)
	if err != nil {
		return err
	}
	st := &State{
		Name: name, Command: argv, SupervisorPID: os.Getpid(), ChildPID: c.Process.Pid,
		Started: time.Now(), Status: "running",
	}
	if err := writeState(st); err != nil {
		syscall.Kill(-st.ChildPID, syscall.SIGKILL)
		return err
	}
	ready(nil)

	var (
		mu     sync.Mutex
		client net.Conn // the single attached client, if any
	)

	// Pump PTY output to the log and to the attached client.
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		buf := make([]byte, 32<<10)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				logf.Write(buf[:n])
				mu.Lock()
				if client != nil {
					client.SetWriteDeadline(time.Now().Add(time.Second))
					if _, werr := client.Write(buf[:n]); werr != nil {
						client.Close()
						client = nil
					}
				}
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	// Accept attach clients, one at a time.
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			ack := byte('B') // busy
			if client == nil {
				ack, client = 'K', conn
			}
			conn.Write([]byte{ack})
			mu.Unlock()
			if ack == 'B' {
				conn.Close()
				continue
			}
			go func() {
				serveClient(conn, ptmx)
				mu.Lock()
				if client == conn {
					client = nil
				}
				mu.Unlock()
				conn.Close()
			}()
		}
	}()

	c.Wait()
	select { // let the pump drain remaining output
	case <-pumpDone:
	case <-time.After(time.Second):
	}
	ptmx.Close()

	end := time.Now()
	st.Ended = &end
	if ws, ok := c.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		st.Status, st.Signal = "signaled", signalName(ws.Signal())
	} else {
		st.Status, st.ExitCode = "exited", c.ProcessState.ExitCode()
	}
	err = writeState(st)

	mu.Lock()
	if client != nil {
		client.Close()
	}
	mu.Unlock()
	return err
}

// Attach protocol. Server sends 'K' (ok) or 'B' (busy), then raw PTY output.
// Client sends frames: type byte, uint16 length, payload.
//
//	'd' payload is stdin bytes; 'r' payload is rows, cols as two uint16s.
func writeFrame(w io.Writer, typ byte, payload []byte) error {
	b := make([]byte, 3, 3+len(payload))
	b[0] = typ
	binary.BigEndian.PutUint16(b[1:], uint16(len(payload)))
	_, err := w.Write(append(b, payload...))
	return err
}

func serveClient(conn net.Conn, ptmx *os.File) {
	hdr := make([]byte, 3)
	for {
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		p := make([]byte, binary.BigEndian.Uint16(hdr[1:]))
		if _, err := io.ReadFull(conn, p); err != nil {
			return
		}
		switch hdr[0] {
		case 'd':
			ptmx.Write(p)
		case 'r':
			if len(p) == 4 {
				pty.Setsize(ptmx, &pty.Winsize{Rows: binary.BigEndian.Uint16(p), Cols: binary.BigEndian.Uint16(p[2:])})
			}
		}
	}
}
