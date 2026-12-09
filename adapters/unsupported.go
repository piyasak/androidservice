package adapters

import "context"

// ProbeOnly is embedded by adapters whose lifecycle is not implemented in this release: every
// operation returns an explicit unsupported error instead of pretending to work.
type ProbeOnly struct {
	Name   string
	Reason string
}

func (p ProbeOnly) Engine() string { return p.Name }
func (p ProbeOnly) err(op string) error { return Unsupported(p.Name, op, p.Reason) }
func (p ProbeOnly) Create(context.Context, string, Spec) (Observed, error) { return Observed{}, p.err("create") }
func (p ProbeOnly) Start(context.Context, string) (Observed, error)        { return Observed{}, p.err("start") }
func (p ProbeOnly) Stop(context.Context, string) (Observed, error)         { return Observed{}, p.err("stop") }
func (p ProbeOnly) Delete(context.Context, string) error                   { return p.err("delete") }
func (p ProbeOnly) Inspect(context.Context, string) (Observed, error)      { return Observed{}, p.err("inspect") }
func (p ProbeOnly) List(context.Context) ([]Observed, error)               { return nil, nil }
func (p ProbeOnly) InstallApp(context.Context, string, AppRef) error       { return p.err("install") }
func (p ProbeOnly) LaunchApp(context.Context, string, string) error        { return p.err("launch") }
func (p ProbeOnly) StopApp(context.Context, string, string) error          { return p.err("stop_app") }
func (p ProbeOnly) Input(context.Context, string, InputEvent) error        { return p.err("input") }
func (p ProbeOnly) Screenshot(context.Context, string) (Frame, error)      { return Frame{}, p.err("screenshot") }
func (p ProbeOnly) UITree(context.Context, string) (UINode, error)         { return UINode{}, p.err("ui_tree") }
func (p ProbeOnly) Stream(context.Context, string, int, chan<- Frame) error { return p.err("stream") }
func (p ProbeOnly) Snapshot(context.Context, string, string) error         { return p.err("snapshot") }
func (p ProbeOnly) Restore(context.Context, string, string) (Observed, error) {
	return Observed{}, p.err("restore")
}
