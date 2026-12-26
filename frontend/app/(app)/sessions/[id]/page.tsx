'use client';

import Link from 'next/link';
import { useParams, useSearchParams } from 'next/navigation';
import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ArrowLeft, CalendarDays, ChevronLeft, ChevronRight, Clock, Flag, UserRound } from 'lucide-react';
import { message, useApi, useLive } from '@/lib/api';
import type { AgentEvent, Session } from '@/lib/types';
import { mergeEvent, replayOrder, searchText } from '@/lib/events';
import { count, duration, sessionTime } from '@/lib/format';
import { RiskBadge, toolColor } from '@/components/badges';
import { EventCard } from '@/components/EventCard';
import { ErrorNote, Skeleton } from '@/components/ui';

const PAGE = 1000;

function Replay() {
  const { id } = useParams<{ id: string }>();
  const wanted = useSearchParams().get('event');
  const api = useApi();
  const [session, setSession] = useState<Session | null>(null), [events, setEvents] = useState<AgentEvent[] | null>(null), [error, setError] = useState('');
  const [current, setCurrent] = useState<string | null>(wanted), [query, setQuery] = useState(''), [riskyOnly, setRiskyOnly] = useState(false);
  const search = useRef<HTMLInputElement>(null), scrolled = useRef(false);

  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const s = await api<Session>(`/api/sessions/${id}`, { signal });
      let all: AgentEvent[] = [];
      for (;;) {
        const { events: page } = await api<{ events: AgentEvent[] }>(`/api/sessions/${id}/events?limit=${PAGE}&offset=${all.length}`, { signal });
        all = all.concat(page);
        if (page.length < PAGE) break;
      }
      // Keep anything newer that arrived live while these were loading.
      setEvents((old) => [...new Map([...(old ?? []), ...all].map((e) => [e.event_id, e])).values()].sort(replayOrder));
      setSession(s); setError('');
    } catch (e) { if (!signal?.aborted) setError(message(e)); }
  }, [api, id]);
  useEffect(() => { const c = new AbortController(); void load(c.signal); return () => c.abort(); }, [load]);
  useLive((m) => {
    if (m.type === 'resync') void load();
    else if (m.type === 'event' && m.data.session_id === id) setEvents((l) => mergeEvent(l ?? [], m.data));
    else if (m.type === 'session' && m.data.session_id === id) setSession((s) => ({ ...m.data, starred: s?.starred ?? false }));
  });

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    return (events ?? []).filter((e) => (!riskyOnly || e.risk_flag) && (!q || searchText(e).includes(q)));
  }, [events, query, riskyOnly]);
  const index = Math.max(0, shown.findIndex((e) => e.event_id === current));

  const go = useCallback((i: number) => {
    const e = shown[i];
    if (!e) return;
    setCurrent(e.event_id);
    document.getElementById(`event-${e.event_id}`)?.scrollIntoView({ block: 'center', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
  }, [shown]);
  useEffect(() => { // arriving from an alert: show its event
    if (wanted && events && !scrolled.current) { scrolled.current = true; document.getElementById(`event-${wanted}`)?.scrollIntoView({ block: 'center' }); }
  }, [wanted, events]);
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey || (e.target as HTMLElement).closest('input, select, textarea')) return;
      if (e.key === '/') { e.preventDefault(); search.current?.focus(); }
      if (e.key === 'ArrowRight') go(index + 1);
      if (e.key === 'ArrowLeft') go(index - 1);
    };
    window.addEventListener('keydown', key);
    return () => window.removeEventListener('keydown', key);
  }, [go, index]);

  const back = <Link href="/sessions" className="mb-4 inline-flex items-center gap-1 text-sm text-gray-600 hover:text-gray-900"><ArrowLeft size={15} aria-hidden />Sessions</Link>;
  if (!session || !events) return <>{back}{error ? <ErrorNote retry={() => void load()}>{error === 'not found' ? 'This session doesn’t exist, or you don’t have access to it.' : error}</ErrorNote> : <Skeleton rows={6} />}</>;
  const cards = [
    { label: 'Developer', value: session.developer, Icon: UserRound }, { label: 'Started', value: sessionTime(session.started_at), Icon: CalendarDays },
    { label: 'Duration', value: duration(session.duration_s), Icon: Clock }, { label: 'Events', value: count(session.event_count), Icon: Flag },
  ];
  return (
    <>
      {back}
      {error && <ErrorNote retry={() => void load()}>{error}</ErrorNote>}
      <div className="flex flex-wrap items-center gap-3"><h1 className="min-w-0 break-words text-3xl font-bold tracking-tight">{session.title || 'Untitled session'}</h1><RiskBadge risk={session.risk} /></div>
      <p className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-gray-700">
        {session.project && <span>Project: {session.project}</span>}
        <span><span className={`mr-2 inline-block h-2.5 w-2.5 rounded-sm ${toolColor(session.tool)}`} aria-hidden />{session.tool}{session.model && ` (${session.model})`}</span>
        <span>#{session.number}</span>{!session.ended_at && <span className="font-medium text-violet-700">Ongoing</span>}
      </p>
      <dl className="my-5 grid grid-cols-2 gap-4 lg:grid-cols-4">
        {cards.map(({ label, value, Icon }) => <div key={label} className="card p-4"><dt className="flex items-center gap-2 text-sm text-gray-600"><Icon size={16} aria-hidden />{label}</dt><dd className="mt-1 truncate font-semibold">{value}</dd></div>)}
      </dl>
      <div className="card sticky top-2 z-20 mb-6 flex flex-wrap items-center gap-3 p-3 shadow-sm">
        <span className="text-sm font-medium">Step through</span>
        <button className="btn" aria-label="Previous event" disabled={index <= 0} onClick={() => go(index - 1)}><ChevronLeft size={16} /></button>
        <button className="btn" aria-label="Next event" disabled={index >= shown.length - 1} onClick={() => go(index + 1)}><ChevronRight size={16} /></button>
        <span className="text-sm tabular-nums" aria-live="polite">{shown.length ? `Event ${index + 1} of ${shown.length}` : 'No events'}</span>
        <label className="ml-auto flex items-center gap-2 text-sm"><input type="checkbox" checked={riskyOnly} onChange={(e) => setRiskyOnly(e.target.checked)} />Risky only</label>
        <label className="flex items-center gap-2 text-sm"><span className="hidden sm:inline">Use <kbd className="rounded bg-gray-100 px-1.5 py-0.5 font-mono">/</kbd> for search</span><input ref={search} type="search" aria-label="Search this session" className="input w-48" value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={(e) => { if (e.key === 'Escape') e.currentTarget.blur(); }} /></label>
      </div>
      {shown.length ? <ol>{shown.map((e, i) => <EventCard key={e.event_id} event={e} developer={session.developer} current={i === index} onSelect={setCurrent} />)}</ol>
        : <p className="card px-6 py-10 text-center text-sm text-gray-600">{events.length ? 'No events match your search.' : 'No events yet. They appear here as the session continues.'}</p>}
    </>
  );
}
export default function Page() { return <Suspense fallback={<Skeleton />}><Replay /></Suspense>; }
