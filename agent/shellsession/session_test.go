package shellsession

import (
	"bytes"
	"io"
	"runtime"
	"strings"
	"testing"
)

type nopWriteCloser struct {
	bytes.Buffer
	closed bool
}

func (n *nopWriteCloser) Close() error {
	n.closed = true
	return nil
}

func TestSessionWrapperMethods(t *testing.T) {
	in := &nopWriteCloser{}
	out := io.NopCloser(strings.NewReader("hello-pty"))
	var resized [2]uint16
	closed := false

	sess := &Session{
		input:  in,
		output: out,
		resize: func(rows, cols uint16) error {
			resized = [2]uint16{rows, cols}
			return nil
		},
		close: func() error {
			closed = true
			return nil
		},
	}

	if _, err := sess.Write([]byte("ls\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if in.String() != "ls\n" {
		t.Fatalf("written = %q, want %q", in.String(), "ls\n")
	}

	buf := make([]byte, 16)
	n, err := sess.Read(buf)
	if err != nil && err != io.EOF {
		t.Fatalf("Read: %v", err)
	}
	if string(buf[:n]) != "hello-pty" {
		t.Fatalf("read = %q, want %q", string(buf[:n]), "hello-pty")
	}

	if err := sess.Resize(40, 120); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if resized != [2]uint16{40, 120} {
		t.Fatalf("resized = %v, want [40 120]", resized)
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !closed {
		t.Fatal("expected close hook to be called")
	}

	// Nil callbacks on zero-value Session are safe no-ops.
	empty := &Session{}
	if err := empty.Resize(24, 80); err != nil {
		t.Fatalf("empty Resize: %v", err)
	}
	if err := empty.Close(); err != nil {
		t.Fatalf("empty Close: %v", err)
	}
}

func TestShellCommandAndNewCommand(t *testing.T) {
	shell, args := shellCommand()
	if shell == "" {
		t.Fatal("shellCommand returned empty path")
	}
	if runtime.GOOS != "windows" && len(args) != 0 {
		t.Fatalf("unexpected non-windows shell args: %v", args)
	}
	cmd := newCommand()
	if cmd == nil || cmd.Path == "" {
		t.Fatalf("newCommand returned invalid cmd: %#v", cmd)
	}
}
