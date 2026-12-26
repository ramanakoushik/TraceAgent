'use client';

import { useState } from 'react';
import { useLoad } from '@/lib/api';
import type { Analytics } from '@/lib/types';
import { compact, count, duration } from '@/lib/format';
import { Bars, DailyColumns } from '@/components/charts';
import { ErrorNote, PageTitle, Skeleton } from '@/components/ui';

const types = { prompt: 'Prompts', response: 'AI responses and requests', tool: 'Tool calls', terminal: 'Terminal commands', file: 'File reads and writes', code: 'Code changes' };

export default function AnalyticsPage() {
  const [days, setDays] = useState(30);
  const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const { data: a, error, reload } = useLoad<Analytics>(`/api/analytics?days=${days}&tz=${encodeURIComponent(tz)}`);
  return (
    <>
      <PageTitle title="Analytics" actions={<select aria-label="Period" className="input w-auto" value={days} onChange={(e) => setDays(Number(e.target.value))}><option value={7}>Last 7 days</option><option value={30}>Last 30 days</option><option value={90}>Last 90 days</option></select>}>How your organization uses AI coding tools.</PageTitle>
      {error && <ErrorNote retry={reload}>{error}</ErrorNote>}
      {!a ? !error && <Skeleton /> : (
        <div className="space-y-6">
          <dl className="grid grid-cols-2 gap-4 lg:grid-cols-5">
            {[['Sessions', count(a.sessions)], ['Active developers', count(a.developers)], ['Session time', duration(a.duration_s)], ['Tokens in / out', `${compact(a.input_tokens)} / ${compact(a.output_tokens)}`], ['Lines added / removed', `${compact(a.lines_added)} / ${compact(a.lines_removed)}`]].map(([k, v]) => (
              <div key={k} className="card p-4"><dt className="text-sm text-gray-600">{k}</dt><dd className="mt-1 text-xl font-bold">{v}</dd></div>
            ))}
          </dl>
          <section className="card p-5"><h2 className="mb-6 font-semibold">Sessions per day</h2><DailyColumns data={a.daily} /></section>
          <div className="grid gap-6 lg:grid-cols-3">
            <section className="card p-5"><h2 className="mb-4 font-semibold">Sessions by tool</h2><Bars data={a.tools} /></section>
            <section className="card p-5"><h2 className="mb-4 font-semibold">Events by type</h2><Bars data={a.event_types} names={types} /></section>
            <section className="card p-5"><h2 className="mb-4 font-semibold">Alerts by rule</h2><Bars data={a.rules} /></section>
          </div>
          <section className="card relative overflow-x-auto"><h2 className="p-5 pb-2 font-semibold">By developer</h2>
            {a.by_developer.length ? <table className="w-full min-w-[640px]"><thead className="border-b border-gray-200"><tr>{['Developer', 'Sessions', 'Events', 'Session time', 'Lines added', 'Lines removed', 'Alerts'].map((h, i) => <th key={h} className={`th ${i ? 'text-right' : ''}`}>{h}</th>)}</tr></thead>
              <tbody className="divide-y divide-gray-200">{a.by_developer.map((d) => <tr key={d.emp_id}><td className="td font-medium">{d.name}</td>{[count(d.sessions), count(d.events), duration(d.duration_s), count(d.lines_added), count(d.lines_removed), count(d.alerts)].map((v, i) => <td key={i} className="td text-right tabular-nums">{v}</td>)}</tr>)}</tbody></table>
              : <p className="p-5 pt-0 text-sm text-gray-600">Nothing recorded in this period.</p>}
          </section>
        </div>
      )}
    </>
  );
}
