'use client';

import Link from 'next/link';
import { ChevronRight, Star } from 'lucide-react';
import type { Session } from '@/lib/types';
import { duration, sessionTime } from '@/lib/format';
import { RiskBadge, toolColor } from './badges';

export function SessionTable({ sessions, onStar }: { sessions: Session[]; onStar: (s: Session) => void }) {
  return (
    <div className="card relative overflow-x-auto">
      <table className="w-full min-w-[860px]">
        <thead className="border-b border-gray-200"><tr>
          <th className="th w-10"><span className="sr-only">Starred</span></th>
          {['Session', 'Developer', 'Tool', 'Started', 'Duration', 'Events', 'Risk'].map((h) => <th key={h} className={`th ${h === 'Events' ? 'text-right' : ''}`}>{h}</th>)}
          <th className="th w-10"><span className="sr-only">Open</span></th>
        </tr></thead>
        <tbody className="divide-y divide-gray-200">
          {sessions.map((s) => {
            const title = s.title || 'Untitled session';
            return (
              <tr key={s.session_id} className="relative hover:bg-gray-50">
                <td className="td pr-0">
                  <button className="relative z-10 rounded p-1 text-gray-500 hover:text-amber-600" aria-pressed={s.starred} aria-label={`${s.starred ? 'Unstar' : 'Star'} ${title}`} onClick={() => onStar(s)}>
                    <Star size={18} className={s.starred ? 'fill-amber-400 text-amber-500' : ''} />
                  </button>
                </td>
                <td className="td max-w-xs">
                  <Link href={`/sessions/${s.session_id}`} className="block truncate font-semibold after:absolute after:inset-0">{title}</Link>
                  <span className="mt-0.5 block truncate text-xs text-gray-600">#{s.number}{s.project && ` · ${s.project}`}</span>
                </td>
                <td className="td">{s.developer}</td>
                <td className="td whitespace-nowrap"><span className={`mr-2 inline-block h-2.5 w-2.5 rounded-sm ${toolColor(s.tool)}`} aria-hidden />{s.tool}</td>
                <td className="td whitespace-nowrap">{sessionTime(s.started_at)}</td>
                <td className="td whitespace-nowrap">{duration(s.duration_s)}{!s.ended_at && <span className="ml-2 text-xs font-medium text-violet-700">Ongoing</span>}</td>
                <td className="td text-right tabular-nums">{s.event_count}</td>
                <td className="td"><RiskBadge risk={s.risk} /></td>
                <td className="td"><ChevronRight size={18} aria-hidden /></td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
