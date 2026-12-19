package signin

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// ErrCancelled means the owner ended the sign-in before it finished.
var ErrCancelled = errors.New("sign-in cancelled")

// prompter asks the owner one question per line.
type prompter struct {
	in  *bufio.Reader
	out io.Writer
	// raw is the terminal the answers come from, if they do; secrets are then read
	// without echo.
	raw *os.File
}

// ask shows label and returns the answer.
func (p *prompter) ask(ctx context.Context, label string) ([]byte, error) {
	return p.read(ctx, label, false)
}

// askSecret shows label and returns the answer, without echoing it on a terminal.
func (p *prompter) askSecret(ctx context.Context, label string) ([]byte, error) {
	return p.read(ctx, label, true)
}

func (p *prompter) read(ctx context.Context, label string, secret bool) ([]byte, error) {
	fmt.Fprintf(p.out, "%s: ", label)
	type answer struct {
		b   []byte
		err error
	}
	done := make(chan answer, 1)
	go func() {
		if secret && p.raw != nil && term.IsTerminal(int(p.raw.Fd())) {
			b, err := term.ReadPassword(int(p.raw.Fd()))
			fmt.Fprintln(p.out)
			done <- answer{b, err}
			return
		}
		line, err := p.in.ReadString('\n')
		if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
			done <- answer{nil, err}
			return
		}
		done <- answer{[]byte(strings.TrimRight(line, "\r\n")), nil}
	}()
	select {
	case <-ctx.Done():
		fmt.Fprintln(p.out)
		return nil, ErrCancelled
	case a := <-done:
		if errors.Is(a.err, io.EOF) {
			fmt.Fprintln(p.out)
			return nil, ErrCancelled
		}
		if a.err != nil {
			return nil, fmt.Errorf("read %s: %w", strings.ToLower(label), a.err)
		}
		return a.b, nil
	}
}
