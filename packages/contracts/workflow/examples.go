package workflow

// SyntheticDemo is the seeded demo workflow against the mock synthetic test app. It signs in with a
// secret reference (after force-stopping the app so every run starts at the sign-in screen), adds items in a bounded loop, asserts the counter and takes a screenshot.
const SyntheticDemo = `{
  "schema_version": 1,
  "inputs": [{"name": "username", "type": "string", "required": true, "default": "demo-user"},
             {"name": "items", "type": "string", "required": false, "default": "3"}],
  "nodes": [
    {"id": "start", "type": "trigger_manual", "position": {"x": 0, "y": 0}},
    {"id": "boot", "type": "device_start", "position": {"x": 0, "y": 90}},
    {"id": "fresh", "type": "stop_app", "params": {"package": "com.droidfleet.synthetic"}, "position": {"x": 260, "y": 135}},
    {"id": "open", "type": "open_app", "params": {"package": "com.droidfleet.synthetic"}, "position": {"x": 0, "y": 180}},
    {"id": "tap_user", "type": "tap", "params": {"selector": {"by": "id", "value": "com.droidfleet.synthetic:id/username"}}, "position": {"x": 0, "y": 270}},
    {"id": "type_user", "type": "type_text", "params": {"text": "{{inputs.username}}"}, "position": {"x": 0, "y": 360}},
    {"id": "tap_pass", "type": "tap", "params": {"selector": {"by": "id", "value": "com.droidfleet.synthetic:id/password"}}, "position": {"x": 0, "y": 450}},
    {"id": "type_pass", "type": "type_secret", "params": {"secret": "synthetic-app-password"}, "position": {"x": 0, "y": 540}},
    {"id": "login", "type": "tap", "params": {"selector": {"by": "text", "value": "Sign in"}}, "position": {"x": 0, "y": 630}},
    {"id": "wait_home", "type": "wait_for", "params": {"selector": {"by": "id", "value": "com.droidfleet.synthetic:id/welcome"}, "timeout_ms": 5000}, "retry": {"max_attempts": 2, "backoff_ms": 200}, "position": {"x": 0, "y": 720}},
    {"id": "reset", "type": "tap", "params": {"selector": {"by": "id", "value": "com.droidfleet.synthetic:id/reset"}}, "position": {"x": 0, "y": 810}},
    {"id": "repeat", "type": "loop", "params": {"max_iterations": 3}, "position": {"x": 0, "y": 900}},
    {"id": "add", "type": "tap", "params": {"selector": {"by": "id", "value": "com.droidfleet.synthetic:id/add"}}, "position": {"x": 260, "y": 900}},
    {"id": "check", "type": "assert", "params": {"selector": {"by": "id", "value": "com.droidfleet.synthetic:id/counter"}, "text_equals": "Items: 3"}, "position": {"x": 0, "y": 990}},
    {"id": "shot", "type": "screenshot", "params": {"label": "after-items"}, "position": {"x": 0, "y": 1080}},
    {"id": "done", "type": "report", "params": {"message": "Synthetic flow completed for {{inputs.username}}"}, "position": {"x": 0, "y": 1170}}
  ],
  "edges": [
    {"from": "start", "to": "boot"}, {"from": "boot", "to": "fresh"}, {"from": "fresh", "to": "open"}, {"from": "open", "to": "tap_user"},
    {"from": "tap_user", "to": "type_user"}, {"from": "type_user", "to": "tap_pass"}, {"from": "tap_pass", "to": "type_pass"},
    {"from": "type_pass", "to": "login"}, {"from": "login", "to": "wait_home"}, {"from": "wait_home", "to": "reset"},
    {"from": "reset", "to": "repeat"}, {"from": "repeat", "to": "add", "label": "body"}, {"from": "add", "to": "repeat"},
    {"from": "repeat", "to": "check", "label": "done"}, {"from": "check", "to": "shot"}, {"from": "shot", "to": "done"}
  ]
}`
