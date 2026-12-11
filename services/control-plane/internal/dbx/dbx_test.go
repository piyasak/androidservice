package dbx

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestOpenAcceptsRLSRole(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set (integration tests need PostgreSQL; see README)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open as NOSUPERUSER NOBYPASSRLS role: %v", err)
	}
	d.Close()
}

// TEST_UNSAFE_DATABASE_URL points at a superuser or BYPASSRLS role (CI uses the service container's postgres superuser).
func TestOpenRefusesRLSBypassRole(t *testing.T) {
	url := os.Getenv("TEST_UNSAFE_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_UNSAFE_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, err := Open(ctx, url)
	if err == nil {
		d.Close()
		t.Fatal("Open accepted a role that bypasses RLS")
	}
	if !errors.Is(err, ErrUnsafeRole) {
		t.Fatalf("want ErrUnsafeRole, got %v", err)
	}
	t.Log(err)
}
