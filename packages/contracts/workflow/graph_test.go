package workflow

import (
	"strings"
	"testing"
)

func mustParse(t *testing.T, s string) Graph {
	t.Helper()
	g, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestSyntheticDemoIsValid(t *testing.T) {
	g := mustParse(t, SyntheticDemo)
	if issues := Validate(g); len(issues) > 0 {
		t.Fatalf("demo invalid: %v", issues)
	}
	if g.Trigger() != "start" || g.Successor("repeat", "body") != "add" {
		t.Fatal("navigation helpers broken")
	}
}

func expect(t *testing.T, g Graph, substr string) {
	t.Helper()
	for _, i := range Validate(g) {
		if strings.Contains(i.String(), substr) {
			return
		}
	}
	t.Fatalf("expected issue containing %q, got %v", substr, Validate(g))
}

func base() Graph {
	return Graph{SchemaVersion: 1, Nodes: []Node{{ID: "t", Type: "trigger_manual"}, {ID: "a", Type: "delay", Params: map[string]any{"ms": float64(10)}}},
		Edges: []Edge{{From: "t", To: "a"}}}
}

func TestValidatorRejections(t *testing.T) {
	g := base()
	g.Nodes = append(g.Nodes, Node{ID: "b", Type: "bogus"})
	expect(t, g, "unknown node type")

	g = base()
	g.Nodes[1].Params["ms"] = float64(MaxDelayMS + 1)
	expect(t, g, "between")

	g = base()
	g.Nodes[1].Params = nil
	expect(t, g, "ms required")

	g = base()
	g.Nodes = append(g.Nodes, Node{ID: "orphan", Type: "report", Params: map[string]any{"message": "x"}})
	expect(t, g, "unreachable")

	g = base()
	g.Nodes = append(g.Nodes, Node{ID: "b", Type: "report", Params: map[string]any{"message": "x"}})
	g.Edges = append(g.Edges, Edge{From: "a", To: "b"}, Edge{From: "b", To: "a"})
	expect(t, g, "cycle")

	g = base()
	g.Nodes = append(g.Nodes, Node{ID: "l", Type: "loop", Params: map[string]any{"max_iterations": float64(1000)}})
	g.Edges = append(g.Edges, Edge{From: "a", To: "l"}, Edge{From: "l", To: "a", Label: "body"})
	expect(t, g, "max_iterations must be between")

	g = base()
	g.Nodes = append(g.Nodes, Node{ID: "tap", Type: "tap", Params: map[string]any{"selector": map[string]any{"by": "id", "value": "x"}}, Retry: &Retry{MaxAttempts: 3}})
	g.Edges = append(g.Edges, Edge{From: "a", To: "tap"})
	expect(t, g, "retry_safe")

	g = base()
	g.Nodes = append(g.Nodes, Node{ID: "r", Type: "report", Params: map[string]any{"message": "{{inputs.missing}}"}})
	g.Edges = append(g.Edges, Edge{From: "a", To: "r"})
	expect(t, g, "undeclared input")

	g = base()
	g.Edges = append(g.Edges, Edge{From: "a", To: "t"})
	expect(t, g, "trigger cannot have incoming")

	g = base()
	g.Edges[0].Label = "true"
	expect(t, g, "not allowed")

	g = base()
	g.Nodes = append(g.Nodes, Node{ID: "s", Type: "type_secret", Params: map[string]any{"secret": "hunter2 is my password"}})
	g.Edges = append(g.Edges, Edge{From: "a", To: "s"})
	expect(t, g, "secret reference name")

	g = base()
	g.Nodes[1].Params["extra"] = "x"
	expect(t, g, "unknown parameter")

	if _, err := Parse([]byte(`{"schema_version":1,"nodes":[],"edges":[],"evil":1}`)); err == nil {
		t.Fatal("unknown top-level fields must be rejected")
	}
}

func TestInputsAndRender(t *testing.T) {
	g := mustParse(t, SyntheticDemo)
	in, issues := ResolveInputs(g, map[string]any{"username": "bob"})
	if len(issues) > 0 || in["username"] != "bob" || in["items"] != "3" {
		t.Fatal(in, issues)
	}
	if _, issues := ResolveInputs(g, map[string]any{"username": 5.0}); len(issues) == 0 {
		t.Fatal("type mismatch must be reported")
	}
	if _, issues := ResolveInputs(g, map[string]any{"nope": "x", "username": "a"}); len(issues) == 0 {
		t.Fatal("undeclared input must be reported")
	}
	if Render("hi {{inputs.username}}!", in) != "hi bob!" {
		t.Fatal("render")
	}
	g2 := Graph{SchemaVersion: 1, Inputs: []Input{{Name: "x", Type: "string", Required: true}}}
	if _, issues := ResolveInputs(g2, nil); len(issues) != 1 {
		t.Fatal("required input missing must be reported")
	}
}

func TestIdempotency(t *testing.T) {
	if IsIdempotent(Node{Type: "http_request", Params: map[string]any{"method": "POST"}}) {
		t.Fatal("POST must not be idempotent")
	}
	if !IsIdempotent(Node{Type: "wait_for"}) || IsIdempotent(Node{Type: "tap"}) {
		t.Fatal("idempotency table wrong")
	}
}

func TestNodeSpecsCoverCatalogue(t *testing.T) {
	ns := NodeSpecs()
	if len(ns) != len(NodeTypes()) {
		t.Fatalf("NodeSpecs has %d entries, NodeTypes %d", len(ns), len(NodeTypes()))
	}
	for _, s := range ns {
		if len(s.Labels) == 0 {
			t.Fatalf("%s has no edge labels", s.Type)
		}
		for _, p := range s.Params {
			if p.Kind == "" {
				t.Fatalf("%s.%s has no kind", s.Type, p.Name)
			}
		}
	}
}

func TestConditionSteps(t *testing.T) {
	g := Graph{SchemaVersion: 1, Nodes: []Node{{ID: "t", Type: "trigger_manual"},
		{ID: "n", Type: "set_network", Params: map[string]any{"profile": "3g"}},
		{ID: "b", Type: "set_battery", Params: map[string]any{"level": float64(15), "charging": false}},
		{ID: "l", Type: "set_location", Params: map[string]any{"lat": 13.7563, "lon": 100.5018}},
		{ID: "r", Type: "rotate", Params: map[string]any{"orientation": "landscape"}}},
		Edges: []Edge{{From: "t", To: "n"}, {From: "n", To: "b"}, {From: "b", To: "l"}, {From: "l", To: "r"}}}
	if issues := Validate(g); len(issues) != 0 {
		t.Fatal(issues)
	}
	g.Nodes[1].Params["profile"] = "5g"
	expect(t, g, "must be one of")
	g.Nodes[1].Params["profile"] = "3g"
	g.Nodes[3].Params["lat"] = 91.5
	expect(t, g, "lat must be between -90 and 90")
	g.Nodes[3].Params["lat"] = "north"
	expect(t, g, "lat must be a number")
	g.Nodes[3].Params["lat"] = 1.0
	g.Nodes[2].Params["level"] = float64(150)
	expect(t, g, "level must be between 0 and 100")
}
