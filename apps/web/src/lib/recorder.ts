// Recorder buffer: keeps recorded steps in order and merges consecutive text entries.
export interface RecordedStep {
  type: string
  params: Record<string, unknown>
  redacted: boolean
}

export function appendStep(steps: RecordedStep[], step: RecordedStep): RecordedStep[] {
  const last = steps[steps.length - 1]
  if (last && step.type === 'type_text' && last.type === 'type_text') {
    const merged = { ...last, params: { ...last.params, text: String(last.params.text ?? '') + String(step.params.text ?? '') } }
    return [...steps.slice(0, -1), merged]
  }
  if (last && step.type === 'type_secret' && last.type === 'type_secret') return steps
  return [...steps, step]
}

export function describeStep(s: RecordedStep): string {
  switch (s.type) {
    case 'tap': {
      const sel = s.params.selector as { by?: string; value?: string; x?: number; y?: number } | undefined
      if (!sel) return 'tap'
      return sel.by === 'coords' ? `tap at ${sel.x},${sel.y}` : `tap ${sel.by}="${sel.value}"`
    }
    case 'type_text':
      return `type "${String(s.params.text ?? '')}"`
    case 'type_secret':
      return 'type secret (redacted — assign a secret after saving)'
    case 'key':
      return `key ${String(s.params.key)}`
    case 'swipe':
      return `swipe ${s.params.x1},${s.params.y1} → ${s.params.x2},${s.params.y2}`
    default:
      return s.type
  }
}
