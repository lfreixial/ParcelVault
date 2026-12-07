package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/lfreixial/ParcelVault/internal/auth"
	"github.com/lfreixial/ParcelVault/internal/config"
	"golang.org/x/term"
)

var errInterrupted = errors.New("interrupted")

func bootstrap(ctx context.Context, username string, input *os.File, output io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	password, err := readPassword(ctx, input, output)
	if err != nil {
		return err
	}
	// Reject bad input before opening the database, which may run migrations.
	if err := auth.ValidateCredentials(username, password); err != nil {
		return err
	}
	db, err := openDatabase(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	write, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := auth.Bootstrap(write, db, username, password); err != nil {
		return err
	}
	fmt.Fprintln(output, "First account created.")
	return nil
}

func readPassword(ctx context.Context, input *os.File, output io.Writer) (string, error) {
	fd := int(input.Fd())
	if !term.IsTerminal(fd) {
		line, err := interruptible(ctx, func() ([]byte, error) {
			return bufio.NewReaderSize(input, auth.MaxPasswordBytes+2).ReadSlice('\n')
		})
		if errors.Is(err, bufio.ErrBufferFull) {
			return "", fmt.Errorf("password must be at most %d UTF-8 bytes", auth.MaxPasswordBytes)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return "", readError(err, "cannot read password")
		}
		if stripped, ok := bytes.CutSuffix(line, []byte("\n")); ok {
			line = bytes.TrimSuffix(stripped, []byte("\r"))
		}
		return string(line), nil
	}

	password, err := promptHidden(ctx, fd, output, fmt.Sprintf("Password (at least %d characters): ", auth.MinPasswordCharacters))
	if err != nil {
		return "", readError(err, "cannot read password")
	}
	confirmation, err := promptHidden(ctx, fd, output, "Confirm password: ")
	if err != nil {
		return "", readError(err, "cannot read password confirmation")
	}
	if !bytes.Equal(password, confirmation) {
		return "", errors.New("passwords do not match")
	}
	return string(password), nil
}

// promptHidden reads a line without echo. The process catches SIGINT, so
// term.ReadPassword would otherwise ignore Ctrl-C; on cancellation the
// terminal state is restored before returning.
func promptHidden(ctx context.Context, fd int, output io.Writer, prompt string) ([]byte, error) {
	state, err := term.GetState(fd)
	if err != nil {
		return nil, err
	}
	fmt.Fprint(output, prompt)
	value, err := interruptible(ctx, func() ([]byte, error) { return term.ReadPassword(fd) })
	if errors.Is(err, errInterrupted) {
		term.Restore(fd, state)
	}
	fmt.Fprintln(output)
	return value, err
}

// interruptible returns errInterrupted as soon as ctx is cancelled. The read
// keeps blocking in its goroutine, which is acceptable because the process
// exits right after an interrupted bootstrap.
func interruptible(ctx context.Context, read func() ([]byte, error)) ([]byte, error) {
	type result struct {
		value []byte
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := read()
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return nil, errInterrupted
	}
}

func readError(err error, message string) error {
	if errors.Is(err, errInterrupted) {
		return err
	}
	return errors.New(message)
}
