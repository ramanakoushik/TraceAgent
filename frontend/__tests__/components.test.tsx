import { fireEvent, render, screen, within } from '@testing-library/react';
import { RiskBadge } from '@/components/badges';
import { EventCard } from '@/components/EventCard';
import { DiffView } from '@/components/DiffView';
import { SessionTable } from '@/components/SessionTable';
import { AlertTimeline } from '@/components/AlertTimeline';
import { label, mergeEvent } from '@/lib/events';
import { change, duration } from '@/lib/format';
import type { AgentEvent, Alert, Session } from '@/lib/types';

const ev = (p: Partial<AgentEvent>): AgentEvent => ({ event_id: 'e1', session_id: 's1', seq: 1, type: 'prompt', action: 'prompt.submit', payload: { text: 'Hello' }, risk_flag: false, occurred_at: '2026-07-31T09:12:00Z', created_at: '2026-07-31T09:12:00Z', ...p });
const session: Session = { session_id: 's1', number: 601, emp_id: 'x', developer: 'Avi Chen', title: 'Add pagination to the users API', project: 'users-api', tool: 'Claude Code', model: '', started_at: '2026-07-31T09:12:00Z', ended_at: '2026-07-31T09:20:42Z', duration_s: 522, event_count: 6, risk: 'safe', starred: false };
const alert: Alert = { alert_id: 'a1', rule: 'secret_in_prompt', severity: 'critical', title: 'Potential API Key Exposure Detected', description: 'Sensitive token pattern detected in prompt', status: 'new', event_id: 'e1', session_id: 's1', session_title: 't', emp_id: 'x', developer: 'Mila Reed', source: 'Claude Code', created_at: '2026-05-12T05:18:01Z', updated_at: '2026-05-12T05:18:01Z' };

test.each([['safe', 'Safe'], ['warning', 'Warning'], ['critical', 'Critical']] as const)('risk badge names %s in words', (risk, text) => {
  render(<RiskBadge risk={risk} />);
  expect(screen.getByText(text)).toBeInTheDocument();
});

test('session row shows every column and links to the replay', () => {
  const star = jest.fn();
  render(<SessionTable sessions={[session]} onStar={star} />);
  expect(screen.getByRole('link', { name: session.title })).toHaveAttribute('href', '/sessions/s1');
  for (const t of ['Avi Chen', 'Claude Code', '8m 42s', '6', 'Safe']) expect(screen.getByText(t)).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: /^Star/ }));
  expect(star).toHaveBeenCalledWith(session);
});

test('risky event is highlighted and explained', () => {
  render(<ol><EventCard event={ev({ risk_flag: true, alert })} developer="Marcus Reed" current /></ol>);
  expect(screen.getByText('Secret Exposed')).toBeInTheDocument();
  expect(screen.getByText(/Warning: Sensitive token pattern/)).toBeInTheDocument();
  expect(screen.getByRole('listitem')).toHaveAttribute('aria-current', 'step');
});

test('recorded text is never treated as HTML', () => {
  const { container } = render(<ol><EventCard event={ev({ payload: { text: '<img src=x onerror=alert(1)>' } })} developer="x" current={false} /></ol>);
  expect(container.querySelector('img')).toBeNull();
});

test('diff numbers removed and added lines separately', () => {
  render(<DiffView hunks={[{ old_start: 1, new_start: 1, lines: ['-a', '-b', '+c', ' d'] }]} />);
  expect(screen.getAllByRole('row').map((r) => within(r).getAllByRole('cell').map((c) => c.textContent).join('|'))).toEqual(['1|-|a', '2|-|b', '1|+|c', '2||d']);
});

test('only employers can change an alert', () => {
  const change = jest.fn();
  const { rerender } = render(<AlertTimeline alerts={[alert]} onStatus={change} />);
  fireEvent.change(screen.getByRole('combobox'), { target: { value: 'resolved' } });
  expect(change).toHaveBeenCalledWith(alert, 'resolved');
  rerender(<AlertTimeline alerts={[alert]} />);
  expect(screen.queryByRole('combobox')).toBeNull();
  expect(screen.getByText('New')).toBeInTheDocument();
});

test('live events are inserted in order and updated in place', () => {
  const a = ev({ event_id: 'a', occurred_at: '2026-01-01T00:00:01Z' }), c = ev({ event_id: 'c', occurred_at: '2026-01-01T00:00:03Z' });
  const b = ev({ event_id: 'b', occurred_at: '2026-01-01T00:00:02Z' });
  const l = mergeEvent([a, c], b);
  expect(l.map((e) => e.event_id)).toEqual(['a', 'b', 'c']);
  const l2 = mergeEvent(l, { ...b, payload: { text: 'done' } });
  expect(l2).toHaveLength(3);
  expect(l2[1].payload.text).toBe('done');
});

test('formatting', () => {
  expect([duration(9), duration(802), duration(11400)]).toEqual(['9s', '13m 22s', '3h 10m']);
  expect([change(12, 10), change(0, 4), change(3, 0)]).toEqual([20, -100, null]);
  expect(label(ev({ type: 'file', payload: { operation: 'write' } }))).toBe('File Write');
});
