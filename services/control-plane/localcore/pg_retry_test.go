package localcore

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
)

// newFailingRepo serves 503 for every binary request and counts them.
func newFailingRepo(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func testEP(t *testing.T, repo, dir string) (*embeddedpostgres.EmbeddedPostgres, string) {
	t.Helper()
	bin, data, run, cache := pgPaths(dir)
	port, err := freeLoopbackPort()
	if err != nil {
		t.Fatal(err)
	}
	cfg := embeddedpostgres.DefaultConfig().Version(pgVersion).Port(port).
		BinariesPath(bin).DataPath(data).RuntimePath(run).CachePath(cache).
		BinaryRepositoryURL(repo).Logger(io.Discard)
	return embeddedpostgres.NewDatabase(cfg), bin
}

func shortRetry(t *testing.T) {
	t.Helper()
	a, b := fetchAttempts, fetchBackoff
	fetchAttempts, fetchBackoff = 3, 10*time.Millisecond
	t.Cleanup(func() { fetchAttempts, fetchBackoff = a, b })
}

func TestStartRetriesFailedDownload(t *testing.T) {
	shortRetry(t)
	repo, hits := newFailingRepo(t)
	ep, bin := testEP(t, repo.URL, t.TempDir())
	if err := startWithFetchRetry(context.Background(), ep, bin); err == nil {
		t.Fatal("expected an error from an unavailable repository")
	}
	if got := hits.Load(); got != 3 {
		t.Fatalf("download attempts = %d, want 3", got)
	}
}

func TestStartDoesNotRetryOnceBinariesExist(t *testing.T) {
	shortRetry(t)
	repo, hits := newFailingRepo(t)
	dir := t.TempDir()
	ep, bin := testEP(t, repo.URL, dir)
	// Binaries "installed": a failure now is not a download failure and must not be retried.
	if err := os.MkdirAll(filepath.Dir(pgCtl(bin)), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{pgCtl(bin), filepath.Join(bin, "bin", "pg_ctl")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := startWithFetchRetry(context.Background(), ep, bin); err == nil {
		t.Fatal("expected an error: the fake binaries cannot run")
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("download attempts = %d, want 0", got)
	}
}

func TestStartRetryHonoursContext(t *testing.T) {
	shortRetry(t)
	fetchBackoff = time.Hour
	repo, hits := newFailingRepo(t)
	ep, bin := testEP(t, repo.URL, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := startWithFetchRetry(ctx, ep, bin)
	if err == nil || ctx.Err() == nil {
		t.Fatalf("expected the context deadline to end the retry, got %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("download attempts = %d, want 1", got)
	}
}
