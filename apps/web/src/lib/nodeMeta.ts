// Presentation metadata for node types (labels, groups, colours). Behaviour lives on the server.
export const nodeGroups: { name: string; types: string[] }[] = [
  { name: 'Triggers', types: ['trigger_manual', 'trigger_schedule'] },
  { name: 'Device', types: ['device_start', 'device_stop', 'open_app', 'stop_app'] },
  { name: 'Interact', types: ['tap', 'swipe', 'type_text', 'type_secret', 'key'] },
  { name: 'Conditions', types: ['set_network', 'set_battery', 'set_location', 'rotate'] },
  { name: 'Observe', types: ['wait_for', 'assert', 'screenshot'] },
  { name: 'Control flow', types: ['condition', 'loop', 'delay', 'human_approval'] },
  { name: 'Output', types: ['http_request', 'report'] },
]

const titles: Record<string, string> = {
  trigger_manual: 'Manual trigger',
  trigger_schedule: 'Schedule trigger',
  device_start: 'Start device',
  device_stop: 'Stop device',
  open_app: 'Open app',
  stop_app: 'Stop app',
  tap: 'Tap',
  swipe: 'Swipe',
  type_text: 'Type text',
  type_secret: 'Type secret',
  key: 'Press key',
  wait_for: 'Wait for element',
  assert: 'Assert',
  screenshot: 'Screenshot',
  condition: 'If / else',
  loop: 'Loop',
  delay: 'Delay',
  human_approval: 'Human approval',
  http_request: 'HTTP request',
  report: 'Report',
  set_network: 'Set network',
  set_battery: 'Set battery',
  set_location: 'Set location',
  rotate: 'Rotate screen',
}

export function nodeTitle(type: string): string {
  return titles[type] ?? type
}

export function nodeAccent(type: string): string {
  if (type.startsWith('trigger_')) return 'border-l-emerald-500'
  if (['condition', 'loop', 'delay', 'human_approval'].includes(type)) return 'border-l-amber-500'
  if (['wait_for', 'assert', 'screenshot'].includes(type)) return 'border-l-sky-500'
  if (['http_request', 'report'].includes(type)) return 'border-l-violet-500'
  if (type === 'type_secret') return 'border-l-rose-500'
  if (['set_network', 'set_battery', 'set_location', 'rotate'].includes(type)) return 'border-l-orange-500'
  return 'border-l-teal-600'
}

// summary renders a one-line description of a node's parameters.
export function nodeSummary(type: string, p: Record<string, unknown> | undefined): string {
  const params = p ?? {}
  const sel = params.selector as { by?: string; value?: string; x?: number; y?: number } | undefined
  const selText = sel ? (sel.by === 'coords' ? `@${sel.x},${sel.y}` : `${sel.by}="${sel.value ?? ''}"`) : ''
  switch (type) {
    case 'open_app':
    case 'stop_app':
      return String(params.package ?? '')
    case 'tap':
    case 'wait_for':
      return selText
    case 'type_text':
      return `"${String(params.text ?? '')}"${selText ? ' → ' + selText : ''}`
    case 'type_secret':
      return `secret: ${String(params.secret ?? '')}`
    case 'key':
      return String(params.key ?? '')
    case 'assert':
      return `${selText}${params.text_equals ? ` == "${String(params.text_equals)}"` : ''}${params.text_contains ? ` ∋ "${String(params.text_contains)}"` : ''}`
    case 'condition':
      return `${selText}${params.text_contains ? ` ∋ "${String(params.text_contains)}"` : ' exists'}`
    case 'loop':
      return `≤ ${String(params.max_iterations ?? '?')} iterations`
    case 'delay':
      return `${String(params.ms ?? '?')} ms`
    case 'http_request':
      return `${String(params.method ?? '')} ${String(params.integration ?? '')}${String(params.path ?? '')}`
    case 'human_approval':
    case 'report':
      return String(params.message ?? '')
    case 'swipe':
      return `${params.x1},${params.y1} → ${params.x2},${params.y2}`
    case 'screenshot':
      return String(params.label ?? '')
    case 'set_network':
      return String(params.profile ?? '')
    case 'set_battery':
      return `${String(params.level ?? '?')}%${params.charging ? ', charging' : ''}`
    case 'set_location':
      return `${String(params.lat ?? '?')}, ${String(params.lon ?? '?')}`
    case 'rotate':
      return String(params.orientation ?? '')
    default:
      return ''
  }
}
