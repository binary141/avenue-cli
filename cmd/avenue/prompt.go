package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// errInputEnded is returned when input ends before a prompt is answered. Prompts
// retry on bad answers, so without this a closed stdin would loop forever.
var errInputEnded = errors.New("input ended before a value was entered")

// prompter reads answers to interactive prompts. Prompts are written to out
// (stderr) so that stdout carries only results.
type prompter struct {
	in  *bufio.Reader
	out io.Writer
	// tty is set when stdin is a terminal. Secrets are then read without echo.
	tty *os.File
}

// newPrompter reads answers from in and writes prompts to out.
func newPrompter(in io.Reader, out io.Writer) prompter {
	return prompter{in: bufio.NewReader(in), out: out, tty: terminalFile(in)}
}

// terminalFile returns r as an *os.File when it is a terminal, and nil otherwise.
func terminalFile(r io.Reader) *os.File {
	f, ok := r.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return nil
	}
	return f
}

// line prompts and returns the answer with surrounding whitespace removed.
func (p prompter) line(prompt string) (string, error) {
	_, _ = fmt.Fprint(p.out, prompt)
	raw, err := p.readLine()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(raw), nil
}

// secret prompts for a value that must not be shown. On a terminal nothing is
// echoed. Piped input is read as-is, so the value is never printed either way.
func (p prompter) secret(prompt string) (string, error) {
	_, _ = fmt.Fprint(p.out, prompt)
	if p.tty != nil {
		b, err := term.ReadPassword(int(p.tty.Fd()))
		_, _ = fmt.Fprintln(p.out)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	raw, err := p.readLine()
	if err != nil {
		return "", err
	}
	return strings.TrimRight(raw, "\r\n"), nil
}

// readLine reads one line, including a final line without a newline. Input that
// ends before any byte arrives is errInputEnded.
func (p prompter) readLine() (string, error) {
	line, err := p.in.ReadString('\n')
	if errors.Is(err, io.EOF) && line == "" {
		return "", errInputEnded
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return line, nil
}

// ask calls read until validate accepts the answer, printing each rejection.
// It returns read's error as soon as one occurs, such as at end of input.
func ask(read func(prompt string) (string, error), prompt string, out io.Writer, validate func(string) (string, error)) (string, error) {
	for {
		answer, err := read(prompt)
		if err != nil {
			return "", err
		}
		value, err := validate(answer)
		if err == nil {
			return value, nil
		}
		_, _ = fmt.Fprintln(out, err)
	}
}

// requireValue accepts any non-empty answer.
func requireValue(name string) func(string) (string, error) {
	return func(v string) (string, error) {
		if v == "" {
			return "", fmt.Errorf("%s is required", name)
		}
		return v, nil
	}
}
