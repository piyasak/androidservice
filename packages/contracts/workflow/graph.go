// Package workflow defines the versioned workflow graph and its validator (PRD §7, F07).
package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

// SchemaVersion of the graph format.
const SchemaVersion = 1

// Limits enforced by the validator and executor.
const (
	MaxNodes          = 200
	MaxLoopIterations = 100
	MaxDelayMS        = 600_000
	MaxWaitMS         = 120_000
	MaxRetryAttempts  = 5
	MaxStepBudget     = 2000 // executed steps per device per run
	MaxApprovalMS     = 86_400_000
)

// Graph is the JSON document stored in workflow_versions.graph.
type Graph struct {
	SchemaVersion int     `json:"schema_version"`
	Inputs        []Input `json:"inputs,omitempty"`
	Nodes         []Node  `json:"nodes"`
	Edges         []Edge  `json:"edges"`
}

// Input is a declared run input.
type Input struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // string, number, bool
	Required bool   `json:"required"`
	Default  any    `json:"default,omitempty"`
}

// Node is one step.
type Node struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	Params    map[string]any `json:"params,omitempty"`
	Retry     *Retry         `json:"retry,omitempty"`
	TimeoutMS int            `json:"timeout_ms,omitempty"`
	Position  *Position      `json:"position,omitempty"`
}

// Position is UI-only layout metadata.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Retry policy for a node.
type Retry struct {
	MaxAttempts int  `json:"max_attempts"`
	BackoffMS   int  `json:"backoff_ms"`
	RetrySafe   bool `json:"retry_safe"` // explicit opt-in for non-idempotent nodes
}

// Edge connects nodes. Label is next (default), true/false (condition), body/done (loop),
// approved/rejected (human_approval).
type Edge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
}

// Issue is one validation failure.
type Issue struct {
	NodeID  string `json:"node_id,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func (i Issue) String() string {
	return strings.TrimSpace(fmt.Sprintf("%s %s %s", i.NodeID, i.Field, i.Message))
}

type kind int

const (
	kString kind = iota
	kInt
	kBool
	kSelector
	kEnum
	kNumber // decimal, within min..max
)

type param struct {
	name     string
	k        kind
	required bool
	min, max int
	enum     []string
	maxLen   int
	allowTpl bool // may reference {{inputs.x}}
}

type nodeSpec struct {
	params     []param
	labels     []string // allowed outgoing edge labels
	idempotent bool
	trigger    bool
}

var reNodeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var rePackage = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$`)
var reTpl = regexp.MustCompile(`\{\{\s*inputs\.([a-zA-Z0-9_]+)\s*\}\}`)
var reSecretName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

var next = []string{"next"}

// specs is the node catalogue; editors fetch it via NodeSpecs (GET /api/v1/workflows/node-types).
var specs = map[string]nodeSpec{
	"trigger_manual":   {labels: next, idempotent: true, trigger: true},
	"trigger_schedule": {labels: next, idempotent: true, trigger: true},
	"device_start":     {labels: next, idempotent: true},
	"device_stop":      {labels: next, idempotent: true},
	"open_app":         {labels: next, idempotent: true, params: []param{{name: "package", k: kString, required: true, maxLen: 255}}},
	"stop_app":         {labels: next, idempotent: true, params: []param{{name: "package", k: kString, required: true, maxLen: 255}}},
	"tap":              {labels: next, params: []param{{name: "selector", k: kSelector, required: true}}},
	"swipe": {labels: next, params: []param{
		{name: "x1", k: kInt, required: true, min: 0, max: 10000}, {name: "y1", k: kInt, required: true, min: 0, max: 10000},
		{name: "x2", k: kInt, required: true, min: 0, max: 10000}, {name: "y2", k: kInt, required: true, min: 0, max: 10000},
		{name: "duration_ms", k: kInt, min: 0, max: 10000}}},
	"type_text":   {labels: next, params: []param{{name: "text", k: kString, required: true, maxLen: 256, allowTpl: true}, {name: "selector", k: kSelector}}},
	"type_secret": {labels: next, params: []param{{name: "secret", k: kString, required: true, maxLen: 64}, {name: "selector", k: kSelector}}},
	"key":         {labels: next, params: []param{{name: "key", k: kEnum, required: true, enum: []string{"back", "home", "enter", "recent", "del"}}}},
	"wait_for":    {labels: next, idempotent: true, params: []param{{name: "selector", k: kSelector, required: true}, {name: "timeout_ms", k: kInt, min: 100, max: MaxWaitMS}}},
	"screenshot":  {labels: next, idempotent: true, params: []param{{name: "label", k: kString, maxLen: 64}}},
	"assert": {labels: next, idempotent: true, params: []param{{name: "selector", k: kSelector, required: true},
		{name: "text_equals", k: kString, maxLen: 256, allowTpl: true}, {name: "text_contains", k: kString, maxLen: 256, allowTpl: true}, {name: "exists", k: kBool}}},
	"condition": {labels: []string{"true", "false"}, idempotent: true, params: []param{{name: "selector", k: kSelector, required: true},
		{name: "text_contains", k: kString, maxLen: 256, allowTpl: true}}},
	"loop":  {labels: []string{"body", "done"}, idempotent: true, params: []param{{name: "max_iterations", k: kInt, required: true, min: 1, max: MaxLoopIterations}}},
	"delay": {labels: next, idempotent: true, params: []param{{name: "ms", k: kInt, required: true, min: 1, max: MaxDelayMS}}},
	"http_request": {labels: next, params: []param{{name: "integration", k: kString, required: true, maxLen: 64},
		{name: "method", k: kEnum, required: true, enum: []string{"GET", "POST", "PUT"}}, {name: "path", k: kString, required: true, maxLen: 512, allowTpl: true},
		{name: "body", k: kString, maxLen: 4096, allowTpl: true}}},
	"human_approval": {labels: []string{"approved", "rejected"}, idempotent: true, params: []param{{name: "message", k: kString, required: true, maxLen: 500, allowTpl: true},
		{name: "timeout_ms", k: kInt, min: 1000, max: MaxApprovalMS}}},
	"report": {labels: next, idempotent: true, params: []param{{name: "message", k: kString, required: true, maxLen: 1000, allowTpl: true}}},
	// Device conditions (adapters.Conditions); the engine must list the condition in its capabilities.
	"set_network": {labels: next, idempotent: true, params: []param{{name: "profile", k: kEnum, required: true, enum: []string{"full", "lte", "3g", "edge", "offline"}}}},
	"set_battery": {labels: next, idempotent: true, params: []param{{name: "level", k: kInt, required: true, min: 0, max: 100}, {name: "charging", k: kBool}}},
	"set_location": {labels: next, idempotent: true, params: []param{{name: "lat", k: kNumber, required: true, min: -90, max: 90},
		{name: "lon", k: kNumber, required: true, min: -180, max: 180}}},
	"rotate": {labels: next, idempotent: true, params: []param{{name: "orientation", k: kEnum, required: true, enum: []string{"portrait", "landscape"}}}},
}

// NodeTypes returns the catalogue of node type names (sorted).
func NodeTypes() []string {
	out := make([]string, 0, len(specs))
	for k := range specs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// IsIdempotent reports whether a node type can be retried without explicit opt-in.
func IsIdempotent(n Node) bool {
	if n.Type == "http_request" {
		m, _ := n.Params["method"].(string)
		return m == "GET"
	}
	return specs[n.Type].idempotent
}

// Selector targets an element. Accessibility first, image second, coordinates last.
type Selector struct {
	By    string `json:"by"` // id, text, desc, image, coords
	Value string `json:"value,omitempty"`
	X     int    `json:"x,omitempty"`
	Y     int    `json:"y,omitempty"`
}

// ParseSelector reads a selector param.
func ParseSelector(v any) (Selector, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return Selector{}, err
	}
	var s Selector
	if err := json.Unmarshal(b, &s); err != nil {
		return Selector{}, fmt.Errorf("selector must be an object")
	}
	switch s.By {
	case "id", "text", "desc":
		if s.Value == "" || len(s.Value) > 256 {
			return s, fmt.Errorf("selector value required (1..256 chars)")
		}
	case "image":
		if s.Value == "" {
			return s, fmt.Errorf("image selector requires a template artifact id")
		}
	case "coords":
		if s.X < 0 || s.Y < 0 || s.X > 10000 || s.Y > 10000 {
			return s, fmt.Errorf("coordinates out of range")
		}
	default:
		return s, fmt.Errorf("selector.by must be id, text, desc, image or coords")
	}
	return s, nil
}

// Parse decodes a graph document strictly.
func Parse(b []byte) (Graph, error) {
	var g Graph
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&g); err != nil {
		return g, fmt.Errorf("invalid graph json: %w", err)
	}
	return g, nil
}

// Checksum is a stable content hash of the canonical graph JSON.
func Checksum(g Graph) string {
	b, _ := json.Marshal(g)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// AsNumber reads a decimal parameter value (JSON numbers decode as float64).
func AsNumber(v any) (float64, bool) { return asNumber(v) }

func asNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, !math.IsNaN(x) && !math.IsInf(x, 0)
	case int:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		if x != float64(int(x)) {
			return 0, false
		}
		return int(x), true
	case int:
		return x, true
	case json.Number:
		i, err := x.Int64()
		return int(i), err == nil
	}
	return 0, false
}

// Validate checks types, edges, reachability, bounded loops, retries and required inputs.
// Issues are returned in a stable order.
func Validate(g Graph) []Issue {
	out := validate(g)
	sort.SliceStable(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

func validate(g Graph) []Issue {
	var out []Issue
	add := func(node, field, f string, a ...any) { out = append(out, Issue{node, field, fmt.Sprintf(f, a...)}) }
	if g.SchemaVersion != SchemaVersion {
		add("", "schema_version", "must be %d", SchemaVersion)
	}
	if len(g.Nodes) == 0 {
		add("", "nodes", "graph has no nodes")
		return out
	}
	if len(g.Nodes) > MaxNodes {
		add("", "nodes", "at most %d nodes", MaxNodes)
		return out
	}
	inputs := map[string]Input{}
	for _, in := range g.Inputs {
		if !reNodeID.MatchString(in.Name) {
			add("", "inputs", "invalid input name %q", in.Name)
		}
		if in.Type != "string" && in.Type != "number" && in.Type != "bool" {
			add("", "inputs", "input %s has invalid type %q", in.Name, in.Type)
		}
		if _, dup := inputs[in.Name]; dup {
			add("", "inputs", "duplicate input %s", in.Name)
		}
		inputs[in.Name] = in
	}
	nodes := map[string]Node{}
	var trigger string
	for _, n := range g.Nodes {
		if !reNodeID.MatchString(n.ID) {
			add(n.ID, "id", "invalid node id")
			continue
		}
		if _, dup := nodes[n.ID]; dup {
			add(n.ID, "id", "duplicate node id")
			continue
		}
		nodes[n.ID] = n
		sp, ok := specs[n.Type]
		if !ok {
			add(n.ID, "type", "unknown node type %q", n.Type)
			continue
		}
		if sp.trigger {
			if trigger != "" {
				add(n.ID, "type", "only one trigger node allowed")
			}
			trigger = n.ID
		}
		known := map[string]bool{}
		for _, p := range sp.params {
			known[p.name] = true
			v, present := n.Params[p.name]
			if !present || v == nil {
				if p.required {
					add(n.ID, p.name, "required")
				}
				continue
			}
			switch p.k {
			case kString:
				s, ok := v.(string)
				if !ok {
					add(n.ID, p.name, "must be a string")
					continue
				}
				if p.required && strings.TrimSpace(s) == "" {
					add(n.ID, p.name, "required")
				}
				if p.maxLen > 0 && len(s) > p.maxLen {
					add(n.ID, p.name, "longer than %d", p.maxLen)
				}
				for _, m := range reTpl.FindAllStringSubmatch(s, -1) {
					if !p.allowTpl {
						add(n.ID, p.name, "templates not allowed here")
					} else if _, ok := inputs[m[1]]; !ok {
						add(n.ID, p.name, "references undeclared input %q", m[1])
					}
				}
			case kInt:
				i, ok := asInt(v)
				if !ok {
					add(n.ID, p.name, "must be an integer")
				} else if i < p.min || i > p.max {
					add(n.ID, p.name, "must be between %d and %d", p.min, p.max)
				}
			case kNumber:
				f, ok := asNumber(v)
				if !ok {
					add(n.ID, p.name, "must be a number")
				} else if f < float64(p.min) || f > float64(p.max) {
					add(n.ID, p.name, "must be between %d and %d", p.min, p.max)
				}
			case kBool:
				if _, ok := v.(bool); !ok {
					add(n.ID, p.name, "must be a boolean")
				}
			case kEnum:
				s, _ := v.(string)
				valid := false
				for _, e := range p.enum {
					if s == e {
						valid = true
					}
				}
				if !valid {
					add(n.ID, p.name, "must be one of %v", p.enum)
				}
			case kSelector:
				if _, err := ParseSelector(v); err != nil {
					add(n.ID, p.name, "%v", err)
				}
			}
		}
		for k := range n.Params {
			if !known[k] {
				add(n.ID, k, "unknown parameter")
			}
		}
		if (n.Type == "open_app" || n.Type == "stop_app") && n.Params["package"] != nil {
			if s, _ := n.Params["package"].(string); !rePackage.MatchString(s) {
				add(n.ID, "package", "invalid package name")
			}
		}
		if n.Type == "type_secret" {
			if s, _ := n.Params["secret"].(string); s != "" && !reSecretName.MatchString(s) {
				add(n.ID, "secret", "must be a secret reference name, not a value")
			}
		}
		if n.Retry != nil {
			if n.Retry.MaxAttempts < 1 || n.Retry.MaxAttempts > MaxRetryAttempts {
				add(n.ID, "retry.max_attempts", "must be between 1 and %d", MaxRetryAttempts)
			}
			if n.Retry.BackoffMS < 0 || n.Retry.BackoffMS > 60000 {
				add(n.ID, "retry.backoff_ms", "must be between 0 and 60000")
			}
			if n.Retry.MaxAttempts > 1 && !IsIdempotent(n) && !n.Retry.RetrySafe {
				add(n.ID, "retry", "non-idempotent node requires retry.retry_safe=true to retry")
			}
		}
		if n.TimeoutMS < 0 || n.TimeoutMS > MaxWaitMS*5 {
			add(n.ID, "timeout_ms", "out of range")
		}
	}
	if trigger == "" {
		add("", "nodes", "exactly one trigger node required")
	}
	// Edges.
	outLabels := map[string]map[string]string{}
	in := map[string]int{}
	for _, e := range g.Edges {
		from, ok1 := nodes[e.From]
		_, ok2 := nodes[e.To]
		if !ok1 || !ok2 {
			add(e.From, "edges", "edge %s->%s references unknown node", e.From, e.To)
			continue
		}
		label := e.Label
		if label == "" {
			label = "next"
		}
		sp := specs[from.Type]
		allowed := false
		for _, l := range sp.labels {
			if l == label {
				allowed = true
			}
		}
		if !allowed {
			add(e.From, "edges", "label %q not allowed for %s (allowed %v)", label, from.Type, sp.labels)
			continue
		}
		if outLabels[e.From] == nil {
			outLabels[e.From] = map[string]string{}
		}
		if _, dup := outLabels[e.From][label]; dup {
			add(e.From, "edges", "multiple %q edges", label)
			continue
		}
		if e.From == e.To {
			add(e.From, "edges", "self-loop not allowed; use a loop node")
			continue
		}
		outLabels[e.From][label] = e.To
		in[e.To]++
	}
	if trigger != "" && in[trigger] > 0 {
		add(trigger, "edges", "trigger cannot have incoming edges")
	}
	for id, n := range nodes {
		if n.Type == "loop" && outLabels[id]["body"] == "" {
			add(id, "edges", "loop requires a body edge")
		}
		if n.Type == "condition" && outLabels[id]["true"] == "" && outLabels[id]["false"] == "" {
			add(id, "edges", "condition requires a true or false edge")
		}
	}
	if len(out) > 0 {
		return out
	}
	// Reachability.
	seen := map[string]bool{}
	stack := []string{trigger}
	for len(stack) > 0 {
		c := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[c] {
			continue
		}
		seen[c] = true
		for _, t := range outLabels[c] {
			stack = append(stack, t)
		}
	}
	for id := range nodes {
		if !seen[id] {
			add(id, "", "node is unreachable from the trigger")
		}
	}
	// Cycles are allowed only as back-edges into a loop node from inside its body.
	back := map[[2]string]bool{}
	for id, n := range nodes {
		if n.Type != "loop" {
			continue
		}
		body := outLabels[id]["body"]
		reach := map[string]bool{}
		st := []string{body}
		for len(st) > 0 {
			c := st[len(st)-1]
			st = st[:len(st)-1]
			if c == id || reach[c] {
				continue
			}
			reach[c] = true
			for _, t := range outLabels[c] {
				st = append(st, t)
			}
		}
		for u := range reach {
			for _, t := range outLabels[u] {
				if t == id {
					back[[2]string{u, id}] = true
				}
			}
		}
	}
	indeg := map[string]int{}
	for id := range nodes {
		indeg[id] = 0
	}
	for u, ls := range outLabels {
		for _, t := range ls {
			if !back[[2]string{u, t}] {
				indeg[t]++
			}
		}
	}
	var q []string
	for id, d := range indeg {
		if d == 0 {
			q = append(q, id)
		}
	}
	visited := 0
	for len(q) > 0 {
		c := q[0]
		q = q[1:]
		visited++
		for _, t := range outLabels[c] {
			if back[[2]string{c, t}] {
				continue
			}
			indeg[t]--
			if indeg[t] == 0 {
				q = append(q, t)
			}
		}
	}
	if visited != len(nodes) {
		add("", "edges", "graph contains a cycle that does not go through a loop node body")
	}
	return out
}

// Successor returns the target of the labeled edge from node id ("" if none).
func (g Graph) Successor(id, label string) string {
	for _, e := range g.Edges {
		l := e.Label
		if l == "" {
			l = "next"
		}
		if e.From == id && l == label {
			return e.To
		}
	}
	return ""
}

// Node returns the node by id.
func (g Graph) Node(id string) (Node, bool) {
	for _, n := range g.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return Node{}, false
}

// Trigger returns the trigger node id.
func (g Graph) Trigger() string {
	for _, n := range g.Nodes {
		if specs[n.Type].trigger {
			return n.ID
		}
	}
	return ""
}

// ResolveInputs validates and completes run inputs against the declaration.
func ResolveInputs(g Graph, given map[string]any) (map[string]any, []Issue) {
	out := map[string]any{}
	var issues []Issue
	decl := map[string]bool{}
	for _, in := range g.Inputs {
		decl[in.Name] = true
		v, ok := given[in.Name]
		if !ok || v == nil {
			if in.Default != nil {
				out[in.Name] = in.Default
			} else if in.Required {
				issues = append(issues, Issue{Field: "inputs." + in.Name, Message: "required input missing"})
			}
			continue
		}
		okType := false
		switch in.Type {
		case "string":
			_, okType = v.(string)
		case "number":
			_, okType = v.(float64)
		case "bool":
			_, okType = v.(bool)
		}
		if !okType {
			issues = append(issues, Issue{Field: "inputs." + in.Name, Message: "must be " + in.Type})
			continue
		}
		out[in.Name] = v
	}
	for k := range given {
		if !decl[k] {
			issues = append(issues, Issue{Field: "inputs." + k, Message: "undeclared input"})
		}
	}
	return out, issues
}

// Render substitutes {{inputs.x}} templates.
func Render(s string, inputs map[string]any) string {
	return reTpl.ReplaceAllStringFunc(s, func(m string) string {
		k := reTpl.FindStringSubmatch(m)[1]
		if v, ok := inputs[k]; ok {
			return fmt.Sprint(v)
		}
		return ""
	})
}

// ParamSpec describes one node parameter for editors.
type ParamSpec struct {
	Name          string   `json:"name"`
	Kind          string   `json:"kind"` // string, int, bool, selector, enum
	Required      bool     `json:"required"`
	Min           int      `json:"min,omitempty"`
	Max           int      `json:"max,omitempty"`
	Enum          []string `json:"enum,omitempty"`
	MaxLen        int      `json:"max_len,omitempty"`
	AllowTemplate bool     `json:"allow_template,omitempty"`
}

// NodeSpec describes one node type for editors (the server remains the validator).
type NodeSpec struct {
	Type       string      `json:"type"`
	Labels     []string    `json:"labels"`
	Idempotent bool        `json:"idempotent"`
	Trigger    bool        `json:"trigger"`
	Params     []ParamSpec `json:"params"`
}

var kindNames = map[kind]string{kString: "string", kInt: "int", kBool: "bool", kSelector: "selector", kEnum: "enum", kNumber: "number"}

// NodeSpecs returns the full catalogue sorted by type.
func NodeSpecs() []NodeSpec {
	out := make([]NodeSpec, 0, len(specs))
	for _, name := range NodeTypes() {
		sp := specs[name]
		ns := NodeSpec{Type: name, Labels: sp.labels, Idempotent: sp.idempotent, Trigger: sp.trigger, Params: []ParamSpec{}}
		for _, p := range sp.params {
			ns.Params = append(ns.Params, ParamSpec{Name: p.name, Kind: kindNames[p.k], Required: p.required, Min: p.min, Max: p.max,
				Enum: p.enum, MaxLen: p.maxLen, AllowTemplate: p.allowTpl})
		}
		out = append(out, ns)
	}
	return out
}
