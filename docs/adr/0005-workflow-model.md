# ADR 0005 — Workflow graph, execution and AI proposals

Status: Accepted (S0).

## Decision
- Workflows are versioned JSON graphs (`workflow_versions.graph`); a published version is immutable and runs pin a
  version id. Graph = nodes `{id,type,params,retry}` + edges `{from,to,label}`.
- Validator (`packages/contracts/workflow`) enforces: known node types, typed/required params, exactly one trigger,
  reachability, allowed edge labels per node, cycles only through `loop.body` back-edges, loop `max_iterations ≤ 100`,
  delay ≤ 10 min, retry budget ≤ 5, non-idempotent nodes need explicit `retry.retry_safe` to retry.
- Execution happens on the worker that owns the leased device. Each step is reported to the control plane
  (`step_runs`) with the lease fencing token; the response carries `cancel=true` when the run was cancelled.
- Selectors: accessibility (resource-id/text/content-desc) first, image matching second (capability-gated), raw
  coordinates last.
- Secrets: `type_secret` references a `secret_refs` row; the worker resolves it just-in-time with its run lease;
  recordings replace password-field input with a secret placeholder.
- AI (optional, off by default): the vision service returns structured proposals; the control plane validates the
  schema, applies policy (sensitive verbs/fields ⇒ human approval) and only then may an operator execute them.
