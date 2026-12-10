# ADR 0004 — Streaming and remote control

Status: Accepted (S0), WebRTC deferred.

## Decision
- Workers hold one outbound, authenticated WebSocket "link" to the control plane (no inbound ports on workers,
  no public ADB). The browser connects to the control plane's gateway with a scoped stream ticket.
- Gateway and link exchange messages through the event bus (NATS core subjects, or in-memory when embedded), so the
  browser and the worker may be attached to different control-plane replicas.
- S2 transport: **screenshot fallback** — JPEG frames at ≤ 5 fps pushed over the WebSocket, with server timestamps
  so the UI can display frame age. Input (tap, swipe, text, key) is sent back over the same socket and only
  forwarded if the ticket carries the `control` scope; viewers get `view` only.
- WebRTC (PRD target) is **not implemented**; the capability flag `stream.webrtc=false` is surfaced in the UI.
  scrcpy/H.264 relay for real adapters is the planned path.
- Raw screen content is never written to logs. Frames are not persisted unless a workflow step takes a screenshot.
