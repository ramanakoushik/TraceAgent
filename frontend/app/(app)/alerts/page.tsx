'use client';

import { useMemo, useState } from 'react';
import { CircleAlert, CircleCheck, Info, TriangleAlert } from 'lucide-react';
import { message, useApi, useLive, useLoad, useMe, useThrottled } from '@/lib/api';
import type { Alert, AlertStatus, Severity } from '@/lib/types';
import { change, count } from '@/lib/format';
import { AlertTimeline } from '@/components/AlertTimeline';
import { ErrorNote, PageTitle, Pager, Skeleton } from '@/components/ui';

const LIMIT = 50;
const cards: { key: Severity; label: string; Icon: typeof Info; cls: string }[] = [
  { key: 'critical', label: 'Critical Alerts', Icon: TriangleAlert, cls: 'text-red-700' }, { key: 'high', label: 'High Alerts', Icon: CircleAlert, cls: 'text-orange-700' },
  { key: 'medium', label: 'Medium Alerts', Icon: Info, cls: 'text-blue-700' }, { key: 'low', label: 'Low Alerts', Icon: CircleCheck, cls: 'text-green-700' },
];

function Delta({ now, before, days }: { now: number; before: number; days: number }) {
  const c = change(now, before);
  if (c === null) return <p className="mt-1 text-xs text-gray-600">None in the previous {days} days</p>;
  return <p className="mt-1 text-xs text-gray-600"><span className={`font-semibold ${c > 0 ? 'text-red-700' : c < 0 ? 'text-green-700' : ''}`}>{c > 0 ? '↑' : c < 0 ? '↓' : ''} {Math.abs(c)}%</span> vs previous {days} days</p>;
}

export default function Alerts() {
  const api = useApi(), { me } = useMe();
  const [days, setDays] = useState(7), [severity, setSeverity] = useState(''), [status, setStatus] = useState(''), [offset, setOffset] = useState(0), [saveError, setSaveError] = useState('');
  const range = useMemo(() => `from=${encodeURIComponent(new Date(Date.now() - days * 864e5).toISOString())}`, [days]);
  const list = useLoad<{ alerts: Alert[]; total: number }>(`/api/alerts?${range}&limit=${LIMIT}&offset=${offset}${severity && `&severity=${severity}`}${status && `&status=${status}`}`);
  const sum = useLoad<{ current: Record<Severity, number>; previous: Record<Severity, number> }>(`/api/alerts/summary?${range}`);
  const refresh = useThrottled(() => { list.reload(); sum.reload(); });
  useLive((m) => { if (m.type === 'alert' || m.type === 'resync') refresh(); });
  const update = async (a: Alert, s: AlertStatus) => {
    const set = (v: AlertStatus) => list.setData((d) => d && { ...d, alerts: d.alerts.map((x) => (x.alert_id === a.alert_id ? { ...x, status: v } : x)) });
    set(s); setSaveError('');
    try { await api(`/api/alerts/${a.alert_id}`, { method: 'PATCH', body: { status: s } }); } catch (e) { set(a.status); setSaveError(message(e)); }
  };
  const pick = (f: (v: string) => void) => (e: React.ChangeEvent<HTMLSelectElement>) => { f(e.target.value); setOffset(0); };
  return (
    <>
      <PageTitle title="Alert Timeline" actions={<>
        <select aria-label="Period" className="input w-auto" value={days} onChange={pick((v) => setDays(Number(v)))}><option value={1}>Last 24 hours</option><option value={7}>Last 7 days</option><option value={30}>Last 30 days</option><option value={90}>Last 90 days</option></select>
        <select aria-label="Severity" className="input w-auto" value={severity} onChange={pick(setSeverity)}><option value="">All Severity</option>{cards.map((c) => <option key={c.key} value={c.key}>{c.label.replace(' Alerts', '')}</option>)}</select>
        <select aria-label="Status" className="input w-auto" value={status} onChange={pick(setStatus)}><option value="">All Statuses</option><option value="new">New</option><option value="investigating">Investigating</option><option value="acknowledged">Acknowledged</option><option value="resolved">Resolved</option></select>
      </>}>Risky actions from {me.role === 'employer' ? 'every session in your organization' : 'your sessions'}. Select an alert to replay what led to it.</PageTitle>
      <div className="mb-6 grid grid-cols-2 gap-4 xl:grid-cols-4">
        {cards.map(({ key, label, Icon, cls }) => (
          <div key={key} className="card flex items-start gap-4 p-5"><Icon size={34} className={`hidden shrink-0 sm:block ${cls}`} aria-hidden />
            <div><p className="text-sm">{label}</p><p className={`text-2xl font-bold tabular-nums ${cls}`}>{sum.data ? count(sum.data.current[key]) : '–'}</p>{sum.data && <Delta now={sum.data.current[key]} before={sum.data.previous[key]} days={days} />}</div></div>
        ))}
      </div>
      {(list.error || saveError) && <ErrorNote retry={list.error ? list.reload : undefined}>{list.error ?? saveError}</ErrorNote>}
      {!list.data ? !list.error && <Skeleton /> : list.data.alerts.length ? <><AlertTimeline alerts={list.data.alerts} onStatus={me.role === 'employer' ? update : undefined} /><Pager offset={offset} limit={LIMIT} total={list.data.total} onChange={setOffset} /></>
        : <div className="card px-6 py-14 text-center"><p className="font-semibold">No alerts {severity || status ? 'match these filters' : 'in this period'}</p><p className="mt-1 text-sm text-gray-600">New alerts appear here within about a second of a risky action.</p></div>}
    </>
  );
}
