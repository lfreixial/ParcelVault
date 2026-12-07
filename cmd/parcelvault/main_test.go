package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// Lets tests run the real command in a child process, for example on a terminal.
	if os.Getenv("PARCELVAULT_TEST_RUN_CLI") == "1" {
		main()
	}
	os.Exit(m.Run())
}

func TestUsage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"--help"}, 0},
		{[]string{"-h"}, 0},
		{[]string{"help"}, 0},
		{[]string{"bootstrap"}, 2},
		{[]string{"bootstrap", "a", "b"}, 2},
		{[]string{"serve"}, 2},
	} {
		var stdout, stderr bytes.Buffer
		code := cli(t.Context(), tc.args, nil, &stdout, &stderr)
		output := stdout.String() + stderr.String()
		if code != tc.code || !strings.HasPrefix(output, "Usage:") || strings.Contains(output, `"level"`) {
			t.Fatalf("%q exited %d with %q, want %d and plain usage", tc.args, code, output, tc.code)
		}
		if (tc.code == 0) != (stdout.Len() > 0) {
			t.Fatalf("%q wrote usage to the wrong stream", tc.args)
		}
	}
}

func TestBootstrapCommand(t *testing.T) {
	isolateConfig(t)
	t.Setenv("PARCELVAULT_SQLITE_PATH", filepath.Join(t.TempDir(), "parcelvault.db"))
	password := "fixture-password-value"
	run := func(input string) (int, string) {
		t.Helper()
		stdin := pipeInput(t, input)
		var stdout, stderr bytes.Buffer
		code := cli(t.Context(), []string{"bootstrap", "local-user"}, stdin, &stdout, &stderr)
		if strings.Contains(stderr.String(), password) {
			t.Fatal("bootstrap output contained the password")
		}
		return code, stderr.String()
	}

	if code, out := run("short\n"); code != 1 || out != "parcelvault: invalid account input: password must contain at least 15 characters\n" {
		t.Fatalf("short password exited %d with %q", code, out)
	}
	if code, out := run(password + "\r\n"); code != 0 || out != "First account created.\n" {
		t.Fatalf("bootstrap exited %d with %q", code, out)
	}
	if code, out := run(password + "\n"); code != 1 || out != "parcelvault: an account has already been bootstrapped\n" {
		t.Fatalf("second bootstrap exited %d with %q", code, out)
	}
}

func TestBootstrapInterruptedWhileReadingStdin(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	isolateConfig(t)
	t.Setenv("PARCELVAULT_SQLITE_PATH", filepath.Join(t.TempDir(), "parcelvault.db"))
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	var stdout, stderr bytes.Buffer
	if code := cli(ctx, []string{"bootstrap", "local-user"}, read, &stdout, &stderr); code != 130 || stderr.String() != "parcelvault: interrupted\n" {
		t.Fatalf("interrupted bootstrap exited %d with %q", code, stderr.String())
	}
}

func pipeInput(t *testing.T, input string) *os.File {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { read.Close() })
	if _, err := write.WriteString(input); err != nil {
		t.Fatal(err)
	}
	write.Close()
	return read
}

// isolateConfig keeps a developer's own configuration out of the test.
func isolateConfig(t *testing.T) {
	t.Helper()
	for _, name := range []string{"PARCELVAULT_CONFIG_FILE", "PARCELVAULT_DATABASE_DRIVER", "PARCELVAULT_POSTGRES_DSN"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
}
