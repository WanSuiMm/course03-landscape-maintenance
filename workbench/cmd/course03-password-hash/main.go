package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

func passwordHash(in io.Reader, out io.Writer) error {
	value, err := io.ReadAll(io.LimitReader(in, 75))
	if err != nil || len(value) == 75 {
		return errors.New("read one password from standard input (12 to 72 bytes)")
	}
	password := strings.TrimSuffix(strings.TrimSuffix(string(value), "\n"), "\r")
	if len(password) < 12 || len(password) > 72 || strings.ContainsAny(password, "\r\n\x00") {
		return errors.New("password must be a single line of 12 to 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return errors.New("bcrypt hashing failed")
	}
	_, err = fmt.Fprintln(out, string(hash))
	return err
}

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "provide a password through standard input, not as an argument")
		os.Exit(2)
	}
	if err := passwordHash(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
