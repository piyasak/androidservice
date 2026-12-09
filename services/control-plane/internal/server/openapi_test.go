package server

import (
	"bufio"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/piyasak/androidservice/services/control-plane/internal/config"
)

// TestOpenAPICoversRoutes keeps packages/contracts/openapi.yaml in step with the real router:
// every registered method+path must be documented, and every documented one must exist.
func TestOpenAPICoversRoutes(t *testing.T) {
	s := &Server{cfg: &config.Config{}, metrics: newMetrics()}
	routes, ok := s.Handler().(chi.Routes)
	if !ok {
		t.Fatal("Handler is not a chi router")
	}
	actual := map[string]bool{}
	_ = chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = strings.TrimSuffix(strings.ReplaceAll(route, "/*/", "/"), "/*")
		if route == "" || route == "/" || method == http.MethodHead || method == http.MethodOptions {
			return nil
		}
		if route == "/metrics" && method != http.MethodGet {
			return nil // r.Handle registers every method; only GET is meaningful
		}
		actual[method+" "+route] = true
		return nil
	})

	f, err := os.Open("../../../../packages/contracts/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pathRe := regexp.MustCompile(`^  (/[^:]*):\s*$`)
	opRe := regexp.MustCompile(`^    (get|post|put|patch|delete):`)
	documented := map[string]bool{}
	var cur string
	inPaths := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "paths:":
			inPaths = true
		case inPaths && len(line) > 0 && line[0] != ' ':
			inPaths = false
		case inPaths && pathRe.MatchString(line):
			cur = pathRe.FindStringSubmatch(line)[1]
		case inPaths && cur != "" && opRe.MatchString(line):
			documented[strings.ToUpper(opRe.FindStringSubmatch(line)[1])+" "+cur] = true
		}
	}
	if len(documented) < 50 {
		t.Fatalf("parsed only %d operations from openapi.yaml", len(documented))
	}
	var missing, extra []string
	for k := range actual {
		if !documented[k] {
			missing = append(missing, k)
		}
	}
	for k := range documented {
		if !actual[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("openapi.yaml out of sync with router\nundocumented: %v\nnot routed: %v", missing, extra)
	}
	t.Logf("%d operations documented and routed", len(actual))
}
