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

func bootstrap(ctx context.Context, cfg config.Config, username string, input *os.File, output io.Writer) error {
	password, err := readPassword(input, output)
	if err != nil {
		return err
	}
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

func readPassword(input *os.File, output io.Writer) (string, error) {
	fd := int(input.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReaderSize(input, auth.MaxPasswordBytes+2).ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			return "", fmt.Errorf("password must be at most %d UTF-8 bytes", auth.MaxPasswordBytes)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return "", errors.New("cannot read password")
		}
		if stripped, ok := bytes.CutSuffix(line, []byte("\n")); ok {
			line = bytes.TrimSuffix(stripped, []byte("\r"))
		}
		return string(line), nil
	}

	fmt.Fprintf(output, "Password (at least %d characters): ", auth.MinPasswordCharacters)
	password, err := term.ReadPassword(fd)
	fmt.Fprintln(output)
	if err != nil {
		return "", errors.New("cannot read password")
	}
	defer clear(password)
	fmt.Fprint(output, "Confirm password: ")
	confirmation, err := term.ReadPassword(fd)
	fmt.Fprintln(output)
	if err != nil {
		return "", errors.New("cannot read password confirmation")
	}
	defer clear(confirmation)
	if !bytes.Equal(password, confirmation) {
		return "", errors.New("passwords do not match")
	}
	return string(password), nil
}
