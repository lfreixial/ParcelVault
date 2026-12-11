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

	return readTerminalPassword(ctx, input, output)
}

func readTerminalPassword(ctx context.Context, input *os.File, output io.Writer) (password string, err error) {
	fd := int(input.Fd())
	// Disable echo before starting any goroutine or displaying the prompt, so
	// cancellation cannot restore the terminal while a read is still setting it up.
	state, err := term.MakeRaw(fd)
	if err != nil {
		return "", errors.New("cannot prepare terminal for password input")
	}
	defer func() {
		if restoreErr := term.Restore(fd, state); restoreErr != nil && err == nil {
			password, err = "", errors.New("cannot restore terminal")
		}
	}()
	terminal := term.NewTerminal(passwordTerminal{input, output}, "")
	prompt := func(message string) ([]byte, error) {
		value, err := interruptible(ctx, func() ([]byte, error) {
			value, err := terminal.ReadPassword(message)
			return []byte(value), err
		})
		if err != nil {
			fmt.Fprint(output, "\r\n")
		}
		return value, err
	}
	first, err := prompt(fmt.Sprintf("Password (at least %d characters): ", auth.MinPasswordCharacters))
	if err != nil {
		return "", readError(err, "cannot read password")
	}
	confirmation, err := prompt("Confirm password: ")
	if err != nil {
		return "", readError(err, "cannot read password confirmation")
	}
	if !bytes.Equal(first, confirmation) {
		return "", errors.New("passwords do not match")
	}
	return string(first), nil
}

type passwordTerminal struct {
	io.Reader
	io.Writer
}

func (t passwordTerminal) Read(buf []byte) (int, error) {
	n, err := t.Reader.Read(buf)
	// In raw mode Ctrl-C arrives as input. Distinguish it from EOF.
	if bytes.IndexByte(buf[:n], 0x03) >= 0 {
		return 0, errInterrupted
	}
	return n, err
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
