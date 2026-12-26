'use client';

import Link from 'next/link';
import type { Alert, AlertStatus } from '@/lib/types';
import { alertTime, capital, timeZone } from '@/lib/format';
import { severityDot, SeverityBadge, statusColor } from './badges';

const statuses: AlertStatus[] = ['new', 'investigating', 'acknowledged', 'resolved'];

/** The alert list. Only employers can change a status, so others see it as text. */
export function AlertTimeline({ alerts, onStatus }: { alerts: Alert[]; onStatus?: (a: Alert, s: AlertStatus) => void }) {
  return (
    <div className="card relative overflow-x-auto">
      <table className="w-full min-w-[900px]">
        <thead className="border-b border-gray-200 bg-gray-50"><tr>
          <th className="th w-8"><span className="sr-only">Severity colour</span></th>
          <th className="th" suppressHydrationWarning>Time ({timeZone()})</th><th className="th">Severity</th><th className="th">Alert Title</th><th className="th">Developer</th><th className="th">Source</th><th className="th">Status</th>
        </tr></thead>
        <tbody className="divide-y divide-gray-200">
          {alerts.map((a) => (
            <tr key={a.alert_id} className="hover:bg-gray-50">
              <td className="td pr-0"><span className={`block h-2.5 w-2.5 rounded-full ${severityDot[a.severity]}`} aria-hidden /></td>
              <td className="td whitespace-nowrap">{alertTime(a.created_at)}</td>
              <td className="td"><SeverityBadge severity={a.severity} /></td>
              <td className="td max-w-sm"><Link href={`/sessions/${a.session_id}?event=${a.event_id}`} className="font-semibold hover:underline">{a.title}</Link><span className="block break-words text-gray-600">{a.description}</span></td>
              <td className="td">{a.developer}</td>
              <td className="td whitespace-nowrap">{a.source}</td>
              <td className="td">
                {onStatus ? (
                  <select aria-label={`Status of ${a.title}`} value={a.status} onChange={(e) => onStatus(a, e.target.value as AlertStatus)} className={`rounded-md border-0 py-1 pl-2 pr-1 text-xs font-medium ${statusColor[a.status]}`}>
                    {statuses.map((s) => <option key={s} value={s} className="bg-white text-gray-900">{capital(s)}</option>)}
                  </select>
                ) : <span className={`rounded-md px-2 py-1 text-xs font-medium ${statusColor[a.status]}`}>{capital(a.status)}</span>}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
