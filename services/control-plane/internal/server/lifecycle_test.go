package server

import (
	"testing"
)

func TestDeviceLifecycle(t *testing.T) {
	e := newEnv(t)
	_, _ = e.startWorker("admin@demo.local", "w1", nil)
	eventually(t, 5*1e9, "worker online", func() bool {
		_, out := e.call("admin@demo.local", "GET", "/api/v1/workers", nil)
		for _, it := range out["items"].([]any) {
			if it.(map[string]any)["status"] == "online" {
				return true
			}
		}
		return false
	})
	id := e.createDevice("admin@demo.local", "dev-1", true, nil)
	e.waitState("operator@demo.local", id, "running")
	e.req(202, "operator@demo.local", "POST", "/api/v1/devices/"+id+"/actions", map[string]any{"action": "stop"})
	e.waitState("operator@demo.local", id, "stopped")
}
