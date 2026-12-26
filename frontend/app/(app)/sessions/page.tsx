'use client';

import Link from 'next/link';
import { useEffect, useMemo, useState } from 'react';
import { Clock, Database, RefreshCw, Search, Star } from 'lucide-react';
import { message, useApi, useLive, useLoad, useMe, useThrottled } from '@/lib/api';
import type { Session, SessionSummary } from '@/lib/types';
import { count } from '@/lib/format';
import { SessionTable } from '@/components/SessionTable';
import { ErrorNote, PageTitle, Pager, Skeleton } from '@/components/ui';

const LIMIT = 50;
const cards = [
  { key: 'recorded', label: 'Sessions recorded', Icon: Clock, cls: 'bg-blue-100 text-blue-700' },
  { key: 'starred', label: 'Starred sessions', Icon: Star, cls: 'bg-green-100 text-green-700' },
  { key: 'ongoing', label: 'Ongoing sessions', Icon: RefreshCw, cls: 'bg-violet-100 text-violet-700' },
  { key: 'events', label: 'Events captured', Icon: Database, cls: 'bg-orange-100 text-orange-700' },
] as const;

export default function Sessions() {
  const api = useApi(), { me } = useMe();
  const [text, setText] = useState(''), [q, setQ] = useState(''), [risk, setRisk] = useState(''), [tool, setTool] = useState(''), [show, setShow] = useState('');
  const [offset, setOffset] = useState(0), [starError, setStarError] = useState('');
  useEffect(() => { const t = setTimeout(() => { setQ(text.trim()); setOffset(0); }, 250); return () => clearTimeout(t); }, [text]);
  const path = useMemo(() => {
    const p = new URLSearchParams({ limit: String(LIMIT), offset: String(offset) });
    if (q) p.set('q', q);
    if (risk) p.set('risk', risk);
    if (tool) p.set('tool', tool);
    if (show) p.set(show, 'true');
    return `/api/sessions?${p}`;
  }, [q, risk, tool, show, offset]);
  const list = useLoad<{ sessions: Session[]; total: number }>(path);
  const sum = useLoad<SessionSummary>('/api/sessions/summary');
  const refresh = useThrottled(() => { list.reload(); sum.reload(); });
  useLive((m) => { if (m.type === 'session' || m.type === 'resync') refresh(); });

  const star = async (s: Session) => {
    const set = (v: boolean) => list.setData((d) => d && { ...d, sessions: d.sessions.map((x) => (x.session_id === s.session_id ? { ...x, starred: v } : x)) });
    set(!s.starred); setStarError('');
    try { await api(`/api/sessions/${s.session_id}/star`, { method: s.starred ? 'DELETE' : 'PUT' }); sum.reload(); if (show === 'starred') list.reload(); } catch (e) { set(s.starred); setStarError(message(e)); }
  };
  const filtered = Boolean(q || risk || tool || show);
  const pick = (set: (v: string) => void) => (e: React.ChangeEvent<HTMLSelectElement>) => { set(e.target.value); setOffset(0); };
  return (
    <>
      <PageTitle title="Sessions">Recorded coding sessions from connected AI agents. Select a row to replay the event stream.</PageTitle>
      <div className="mb-6 grid grid-cols-2 gap-4 xl:grid-cols-4">
        {cards.map(({ key, label, Icon, cls }) => (
          <div key={key} className="card flex items-center gap-4 p-5">
            <span className={`hidden h-12 w-12 shrink-0 items-center justify-center rounded-full sm:flex ${cls}`}><Icon size={22} aria-hidden /></span>
            <div><p className="text-2xl font-bold tabular-nums">{sum.data ? count(sum.data[key]) : '–'}</p><p className="text-sm text-gray-600">{label}</p></div>
          </div>
        ))}
      </div>
      <div className="mb-4 flex flex-wrap gap-2">
        <label className="relative min-w-60 flex-1"><span className="sr-only">Search sessions</span><Search size={16} className="absolute left-3 top-3 text-gray-500" aria-hidden /><input type="search" maxLength={200} className="input pl-9" placeholder="Search titles, developers, prompts, commands and files" value={text} onChange={(e) => setText(e.target.value)} /></label>
        <select aria-label="Risk" className="input w-auto" value={risk} onChange={pick(setRisk)}><option value="">All risk levels</option><option value="critical">Critical</option><option value="warning">Warning</option><option value="safe">Safe</option></select>
        <select aria-label="Tool" className="input w-auto" value={tool} onChange={pick(setTool)}><option value="">All tools</option>{sum.data?.tools.map((t) => <option key={t}>{t}</option>)}</select>
        <select aria-label="Show" className="input w-auto" value={show} onChange={pick(setShow)}><option value="">All sessions</option><option value="starred">Starred</option><option value="ongoing">Ongoing</option></select>
      </div>
      {(list.error || starError) && <ErrorNote retry={list.error ? list.reload : undefined}>{list.error ?? starError}</ErrorNote>}
      {!list.data ? !list.error && <Skeleton /> : list.data.sessions.length ? (
        <><SessionTable sessions={list.data.sessions} onStar={star} /><Pager offset={offset} limit={LIMIT} total={list.data.total} onChange={setOffset} /></>
      ) : (
        <div className="card px-6 py-14 text-center">
          <p className="font-semibold">{filtered ? 'No sessions match these filters' : 'No sessions recorded yet'}</p>
          <p className="mt-1 text-sm text-gray-600">{filtered ? 'Try a different search or clear the filters.' : 'Sessions appear here as soon as a connected AI tool is used.'}</p>
          {filtered ? <button className="btn mt-4" onClick={() => { setText(''); setQ(''); setRisk(''); setTool(''); setShow(''); setOffset(0); }}>Clear filters</button> : <Link className="btn mt-4" href={me.role === 'employer' ? '/team' : '/account'}>{me.role === 'employer' ? 'Invite your team' : 'Set up the collector'}</Link>}
        </div>
      )}
    </>
  );
}
