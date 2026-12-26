export type Risk = 'safe' | 'warning' | 'critical';
export type Severity = 'critical' | 'high' | 'medium' | 'low';
export type AlertStatus = 'new' | 'investigating' | 'acknowledged' | 'resolved';
export type EventType = 'prompt' | 'response' | 'tool' | 'terminal' | 'file' | 'code';

export interface Employee {
  emp_id: string; org_id: string; org_name: string; name: string; role: 'employer' | 'employee';
  status: 'active' | 'disabled'; consent: boolean; token_expires_at: string; created_at: string;
}
export interface Me extends Employee { server_url: string }
export interface Issued { token: string; employee: Employee }

export interface Session {
  session_id: string; number: number; emp_id: string; developer: string; title: string; project: string; tool: string;
  model: string; started_at: string; ended_at: string | null; duration_s: number; event_count: number; risk: Risk; starred: boolean;
}
export interface SessionSummary { recorded: number; starred: number; ongoing: number; events: number; tools: string[] }

export interface Hunk { old_start: number; new_start: number; lines: string[] }
export interface Payload {
  text?: string; summary?: string; model?: string; attachments?: string[];
  tool_name?: string; status?: 'started' | 'success' | 'error'; error?: string; input?: unknown; description?: string;
  command?: string; cwd?: string; exit_code?: number; file_path?: string; operation?: string; language?: string; size?: number;
  hunks?: Hunk[]; diff_truncated?: boolean; duration_ms?: number; input_tokens?: number; output_tokens?: number;
  secret_found?: boolean; [k: string]: unknown;
}
export interface EventAlert { alert_id: string; rule: string; severity: Severity; title: string; description: string; status: AlertStatus }
export interface AgentEvent {
  event_id: string; session_id: string; seq: number; type: EventType; action: string; payload: Payload;
  risk_flag: boolean; occurred_at: string; created_at: string; alert?: EventAlert;
}
export interface Alert extends EventAlert {
  event_id: string; session_id: string; session_title: string; emp_id: string; developer: string; source: string; created_at: string; updated_at: string;
}
export interface Rule {
  id: string; name: string; event: string; description: string; enabled: boolean; severity: Severity;
  patterns?: string[]; pattern_kind?: 'regex' | 'filename'; threshold?: number; threshold_unit?: string; window_seconds?: number;
}
export interface Pattern { id: string; name: string; pattern: string }
export interface Count { label: string; count: number }
export interface Analytics {
  sessions: number; developers: number; events: number; duration_s: number; input_tokens: number; output_tokens: number;
  lines_added: number; lines_removed: number; daily: Count[]; tools: Count[]; event_types: Count[]; rules: Count[];
  by_developer: { emp_id: string; name: string; sessions: number; events: number; duration_s: number; lines_added: number; lines_removed: number; alerts: number }[];
}
export type LiveMessage =
  | { type: 'event'; data: AgentEvent } | { type: 'alert'; data: Alert } | { type: 'session'; data: Session } | { type: 'resync' };
