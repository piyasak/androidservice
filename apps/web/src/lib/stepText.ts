// One line in plain words for what a workflow step reported; the raw output stays available as details.
export function stepText(type: string, o: Record<string, unknown> | null): string {
  if (!o || !Object.keys(o).length) return ''
  const str = (k: string) => (o[k] === undefined || o[k] === null ? '' : String(o[k]))
  switch (type) {
    case 'device_start':
    case 'device_stop':
      return o.state ? `Device ${str('state')}` : ''
    case 'open_app':
      return `Opened ${str('package')}`
    case 'tap':
      return `Tapped at ${str('x')}, ${str('y')}${o.matched_by ? ` (found by ${str('matched_by')})` : ''}`
    case 'type_text':
      return o.length !== undefined ? `Typed ${str('length')} characters` : 'Typed text'
    case 'type_secret':
      return `Typed secret ${str('secret')}`
    case 'wait_for':
    case 'assert':
    case 'condition':
      return o.text ? `Found "${str('text')}"` : 'Found the element'
    case 'screenshot':
      return `Screenshot${o.label ? ` "${str('label')}"` : ''} taken`
    case 'http_request':
      return `HTTP ${str('status')}`
    case 'human_approval':
      return o.decision ? `${str('decision')[0].toUpperCase()}${str('decision').slice(1)}` : ''
    case 'report':
      return str('message')
    case 'set_network':
    case 'set_battery':
    case 'set_location':
    case 'rotate':
      return Array.isArray(o.set) ? `Set ${o.set.join(', ')}` : ''
  }
  return Object.entries(o)
    .map(([k, v]) => `${k}: ${typeof v === 'object' ? JSON.stringify(v) : String(v)}`)
    .join(' · ')
}
