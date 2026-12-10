package execx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func fake(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fake")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunPassesArgvWithoutShell(t *testing.T) {
	r := &Runner{Paths: map[string]string{"echoargs": fake(t, `for a in "$@"; do printf '[%s]' "$a"; done`)}}
	res, err := r.Run(context.Background(), "echoargs", "a b", "$(id)", ";rm -rf /")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(res.Stdout); got != "[a b][$(id)][;rm -rf /]" {
		t.Fatalf("argv not preserved literally: %q", got)
	}
}

func TestRunRejectsUnlisted(t *testing.T) {
	r := NewRunner([]string{"definitely-not-a-binary-xyz"}, nil)
	if _, err := r.Run(context.Background(), "sh", "-c", "id"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("expected ErrNotAllowed, got %v", err)
	}
}

func TestRunRejectsControlChars(t *testing.T) {
	r := &Runner{Paths: map[string]string{"x": fake(t, "true")}}
	if _, err := r.Run(context.Background(), "x", "a\nb"); err == nil {
		t.Fatal("expected rejection of newline argument")
	}
}

func TestRunNonZeroExit(t *testing.T) {
	r := &Runner{Paths: map[string]string{"x": fake(t, "echo boom >&2; exit 3")}}
	res, err := r.Run(context.Background(), "x")
	if err == nil || res.ExitCode != 3 {
		t.Fatalf("expected exit 3 error, got %v %d", err, res.ExitCode)
	}
}
