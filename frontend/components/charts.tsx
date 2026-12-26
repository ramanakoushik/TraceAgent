import type { Count } from '@/lib/types';
import { count, plural } from '@/lib/format';
import { format, parseISO } from 'date-fns';

/** Sessions per day. Each column shows its value on hover and on focus. */
export function DailyColumns({ data }: { data: Count[] }) {
  const max = Math.max(1, ...data.map((d) => d.count));
  const every = Math.ceil(data.length / 7);
  const name = (d: Count) => format(parseISO(d.label), 'MMM d');
  return (
    <figure>
      <div className="relative ml-8 h-44 border-b border-gray-300">
        <span className="absolute -left-8 -top-2 w-6 text-right text-xs tabular-nums text-gray-600">{max}</span>
        <span className="absolute -bottom-2 -left-8 w-6 text-right text-xs tabular-nums text-gray-600">0</span>
        <div className="absolute inset-x-0 top-0 border-t border-gray-100" aria-hidden />
        <div className="absolute inset-0 flex gap-0.5">
          {data.map((d, i) => (
            <div key={d.label} tabIndex={0} role="img" aria-label={`${name(d)}: ${plural(d.count, 'session')}`} className="group relative flex h-full flex-1 items-end justify-center hover:bg-gray-50">
              <div className="w-full max-w-6 rounded-t bg-chart group-hover:brightness-90" style={{ height: `${(d.count / max) * 100}%` }} />
              <div className={`pointer-events-none absolute top-2 z-10 hidden whitespace-nowrap rounded-md bg-gray-900 px-2 py-1 text-xs text-white group-hover:block group-focus:block ${i < 3 ? 'left-0' : i > data.length - 4 ? 'right-0' : ''}`}><strong>{plural(d.count, 'session')}</strong> · {name(d)}</div>
            </div>
          ))}
        </div>
      </div>
      <div className="ml-8 mt-1 flex gap-0.5 text-xs text-gray-600" aria-hidden>{data.map((d, i) => <span key={d.label} className="w-0 flex-1 overflow-visible whitespace-nowrap">{i % every === 0 ? name(d) : ''}</span>)}</div>
    </figure>
  );
}

/** Ranked bars, each labelled with its name and value. */
export function Bars({ data, names }: { data: Count[]; names?: Record<string, string> }) {
  const max = Math.max(1, ...data.map((d) => d.count));
  if (!data.length) return <p className="text-sm text-gray-600">Nothing recorded in this period.</p>;
  return (
    <ul className="space-y-3">
      {data.map((d) => (
        <li key={d.label} className="text-sm">
          <div className="flex justify-between gap-4"><span>{names?.[d.label] ?? d.label}</span><span className="tabular-nums">{count(d.count)}</span></div>
          <div className="mt-1 h-2" aria-hidden><div className="h-2 rounded-r bg-chart" style={{ width: `${(d.count / max) * 100}%` }} /></div>
        </li>
      ))}
    </ul>
  );
}
