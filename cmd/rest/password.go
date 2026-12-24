package main

import (
	"errors"
	"fmt"
	"os"
	"os/signal"

	"golang.org/x/term"
)

// passwordAsker is ask, or nil if there's no terminal to ask in
func passwordAsker(ask func() (string, error)) func() (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	return ask
}

func askPassword() (string, error) {
	return readPassword("password: ")
}

// askNewPassword asks for it twice
func askNewPassword() (string, error) {
	password, err := readPassword("password for the env: ")
	if err != nil {
		return "", err
	}
	again, err := readPassword("again: ")
	if err != nil {
		return "", err
	}
	if password != again {
		return "", errors.New("the passwords aren't the same")
	}
	return password, nil
}

func readPassword(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	state, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	// ctrl-c while it's read would leave the terminal w/o echo
	interrupt, done := make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(interrupt, os.Interrupt)
	defer func() {
		signal.Stop(interrupt)
		close(done)
	}()
	go func() {
		select {
		case <-interrupt:
			_ = term.Restore(fd, state)
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		case <-done:
		}
	}()
	fmt.Fprint(os.Stderr, prompt)
	password, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	return string(password), err
}
