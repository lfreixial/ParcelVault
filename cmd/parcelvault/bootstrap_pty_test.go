//go:build linux

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestBootstrapPromptCtrlC runs bootstrap on a pseudo-terminal, presses Ctrl-C
// at the hidden prompt and checks that the command exits with echo restored.
func TestBootstrapPromptCtrlC(t *testing.T) {
	master, slave := openPTY(t)
	cmd := exec.Command(os.Args[0], "bootstrap", "local-user")
	isolateConfig(t)
	cmd.Env = append(os.Environ(),
		"PARCELVAULT_TEST_RUN_CLI=1",
		"PARCELVAULT_SQLITE_PATH="+filepath.Join(t.TempDir(), "parcelvault.db"))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })

	output := readUntil(t, master, []byte("Password (at least 15 characters): "))
	if _, err := master.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 130 {
			t.Fatalf("Ctrl-C exited with %v, want status 130", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("bootstrap ignored Ctrl-C at the password prompt; output so far %q", output)
	}
	termios, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	if termios.Lflag&unix.ECHO == 0 {
		t.Fatal("terminal echo was left disabled after Ctrl-C")
	}
}

func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skip("pseudo-terminals are unavailable:", err)
	}
	t.Cleanup(func() { master.Close() })
	// Use SyscallConn rather than Fd, which would switch the master to blocking
	// mode and make read deadlines ineffective.
	conn, err := master.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var ioctlErr error
	err = conn.Control(func(fd uintptr) {
		if ioctlErr = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); ioctlErr == nil {
			n, ioctlErr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
		}
	})
	if err != nil || ioctlErr != nil {
		t.Fatal(errors.Join(err, ioctlErr))
	}
	slave, err = os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { slave.Close() })
	return master, slave
}

func readUntil(t *testing.T, master *os.File, want []byte) []byte {
	t.Helper()
	var output []byte
	deadline := time.Now().Add(10 * time.Second)
	buf := make([]byte, 256)
	for !bytes.Contains(output, want) {
		if time.Now().After(deadline) {
			t.Fatalf("prompt did not appear; output so far %q", output)
		}
		master.SetReadDeadline(deadline)
		n, err := master.Read(buf)
		output = append(output, buf[:n]...)
		if err != nil && !bytes.Contains(output, want) {
			t.Fatalf("reading terminal output: %v; output so far %q", err, output)
		}
	}
	return output
}
