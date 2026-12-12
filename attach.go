package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/creack/pty"
)

const detachKey = 0x1d // Ctrl+]

func cmdAttach(args []string) error {
	st, err := taskArg(args, "attach")
	if err != nil {
		return err
	}
	if !st.isRunning() {
		fmt.Fprintln(os.Stderr, "task is not running")
		os.Exit(1)
	}
	conn, err := net.Dial("unix", sockPath(st.Name))
	if err != nil {
		return err
	}
	defer conn.Close()
	ack := make([]byte, 1)
	if _, err := io.ReadFull(conn, ack); err != nil {
		return errors.New("task is not running")
	}
	if ack[0] == 'B' {
		return errors.New("another client is already attached")
	}

	fd := os.Stdin.Fd()
	old, err := makeRaw(fd)
	if err != nil {
		return errors.New("stdin is not a terminal")
	}
	defer setTermios(fd, old)

	sendSize := func() {
		if ws, err := pty.GetsizeFull(os.Stdin); err == nil {
			p := make([]byte, 4)
			binary.BigEndian.PutUint16(p, ws.Rows)
			binary.BigEndian.PutUint16(p[2:], ws.Cols)
			writeFrame(conn, 'r', p)
		}
	}
	sendSize()
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	go func() {
		for range winch {
			sendSize()
		}
	}()

	var detached atomic.Bool
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if i := bytes.IndexByte(buf[:n], detachKey); i >= 0 {
				if i > 0 {
					writeFrame(conn, 'd', buf[:i])
				}
				detached.Store(true)
				conn.Close()
				return
			}
			if n > 0 {
				writeFrame(conn, 'd', buf[:n])
			}
			if err != nil {
				conn.Close()
				return
			}
		}
	}()

	io.Copy(os.Stdout, conn) // returns when the task exits or we detach
	setTermios(fd, old)
	if detached.Load() {
		fmt.Println("\n[detached]")
	} else {
		fmt.Println("\n[task exited]")
	}
	return nil
}

func ioctl(fd, req uintptr, t *syscall.Termios) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(t))); e != 0 {
		return e
	}
	return nil
}

func setTermios(fd uintptr, t *syscall.Termios) error { return ioctl(fd, syscall.TCSETS, t) }

// makeRaw puts the terminal in raw mode and returns the previous settings.
func makeRaw(fd uintptr) (*syscall.Termios, error) {
	old := &syscall.Termios{}
	if err := ioctl(fd, syscall.TCGETS, old); err != nil {
		return nil, err
	}
	raw := *old
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN], raw.Cc[syscall.VTIME] = 1, 0
	return old, setTermios(fd, &raw)
}
