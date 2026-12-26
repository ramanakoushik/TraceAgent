import { useEffect, useRef, useState } from 'react';
import { Code } from 'lucide-react';
import type { Hunk } from '@/lib/types';

const LINE = 24, MAX = 512; // px: leading-6 and max-h-[32rem]

/**
 * Shows an agent's change with removed lines in red and added lines in green.
 * Rows are built once the diff comes near the screen, so long sessions open
 * quickly; until then an empty box of the same height holds its place.
 */
export function DiffView({ hunks, truncated }: { hunks: Hunk[]; truncated?: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const [near, setNear] = useState(() => typeof IntersectionObserver === 'undefined');
  useEffect(() => {
    if (near || !box.current) return;
    const o = new IntersectionObserver((x) => { if (x.some((e) => e.isIntersecting)) setNear(true); }, { rootMargin: '1500px' });
    o.observe(box.current);
    return () => o.disconnect();
  }, [near]);
  const height = Math.min(MAX, LINE * hunks.reduce((n, h) => n + h.lines.length, 0));
  return (
    <div ref={box} className="mt-3 overflow-hidden rounded-lg border border-gray-200 bg-gray-50">
      <div className="flex items-center gap-2 border-b border-gray-200 px-3 py-2 text-xs text-gray-600"><Code size={14} aria-hidden />Diff</div>
      {near ? <div className="max-h-[32rem] overflow-auto">
        <table className="w-full border-collapse font-mono text-[13px] leading-6">
          <tbody>
            {hunks.map((h, i) => {
              let o = h.old_start || 1, n = h.new_start || 1;
              return h.lines.map((line, j) => {
                const sign = line[0], del = sign === '-', add = sign === '+';
                const no = del ? o++ : add ? n++ : (o++, n++);
                return (
                  <tr key={`${i}-${j}`} className={del ? 'bg-red-100 text-red-900' : add ? 'bg-green-100 text-green-900' : ''} style={i > 0 && j === 0 ? { borderTop: '1px solid #d1d5db' } : undefined}>
                    <td className="w-12 select-none bg-gray-50 px-3 text-right text-gray-500">{no}</td>
                    <td className="w-6 select-none text-center" aria-label={del ? 'removed' : add ? 'added' : undefined}>{del ? '-' : add ? '+' : ''}</td>
                    <td className="whitespace-pre pr-4">{line.slice(1) || ' '}</td>
                  </tr>
                );
              });
            })}
          </tbody>
        </table>
      </div> : <div style={{ height }} />}
      {truncated && <p className="border-t border-gray-200 px-3 py-2 text-xs text-gray-600">This change is long, so only its first lines were recorded.</p>}
    </div>
  );
}
