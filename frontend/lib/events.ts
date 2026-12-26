import type { AgentEvent } from './types';

/** The order the server uses: when the agent acted, then arrival. */
export const replayOrder = (a: AgentEvent, b: AgentEvent) => Date.parse(a.occurred_at) - Date.parse(b.occurred_at) || a.seq - b.seq;

/** Adds or replaces a live event. */
export function mergeEvent(list: AgentEvent[], e: AgentEvent): AgentEvent[] {
  const next = list.filter((x) => x.event_id !== e.event_id);
  next.push(e);
  return next.sort(replayOrder);
}

export function label(e: AgentEvent): string {
  if (e.action === 'ai.request') return 'AI Request';
  if (e.type === 'file') return e.payload.operation === 'write' ? 'File Write' : 'File Read';
  return { prompt: 'Prompt', response: 'AI Response', tool: 'Tool Call', terminal: 'Terminal Command', code: 'Code Change' }[e.type];
}

const badges: Record<string, string> = {
  secret_in_prompt: 'Secret Exposed', secret_in_code: 'Secret Exposed', sensitive_file: 'Sensitive File', destructive_command: 'Destructive Command',
  new_dependency: 'Dependency Change', excessive_requests: 'Request Burst', model_switch: 'Model Switched', long_session: 'Long Session', multiple_deletions: 'Files Deleted',
};
export const riskLabel = (e: AgentEvent) => (e.alert ? badges[e.alert.rule] ?? e.alert.title : 'Risky');

/** All text of an event, for searching within a session. */
export const searchText = (e: AgentEvent) => `${label(e)} ${JSON.stringify(e.payload)} ${e.alert?.title ?? ''}`.toLowerCase();
