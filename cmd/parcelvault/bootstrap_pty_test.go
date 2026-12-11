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

func TestBootstrapTerminal(t *testing.T) {
	const password = "terminal-fixture-password"
	for _, tc := range []struct {
		name       string
		confirm    bool
		lastInput  string
		expectExit int
	}{
		{"interrupt password", false, "\x03", 130},
		{"interrupt confirmation", true, "\x03", 130},
		{"confirm password", true, password + "\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkBootstrapTerminal(t, password, tc.confirm, tc.lastInput, tc.expectExit)
		})
	}
}

func checkBootstrapTerminal(t *testing.T, password string, confirm bool, lastInput string, expectExit int) {
	t.Helper()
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
	t.Cleanup(func() { cmd.Process.Kill() })
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	readUntil(t, master, []byte("Password (at least 15 characters): "))
	if confirm {
		if _, err := master.WriteString(password + "\n"); err != nil {
			t.Fatal(err)
		}
		if output := readUntil(t, master, []byte("Confirm password: ")); bytes.Contains(output, []byte(password)) {
			t.Fatal("terminal echoed the password")
		}
	}
	if _, err := master.WriteString(lastInput); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if cmd.ProcessState.ExitCode() != expectExit {
			t.Fatalf("bootstrap exited with %v, want status %d", err, expectExit)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bootstrap did not exit after terminal input")
	}
	termios, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	if termios.Lflag&unix.ECHO == 0 {
		t.Fatal("terminal echo was left disabled")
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
