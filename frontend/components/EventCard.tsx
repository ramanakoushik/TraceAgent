import { memo } from 'react';
import { Bot, Cpu, FilePen, FileText, MessageSquare, SquareTerminal, TriangleAlert, Wrench, type LucideIcon } from 'lucide-react';
import type { AgentEvent, Severity } from '@/lib/types';
import { label, riskLabel } from '@/lib/events';
import { bytes, count, eventTime, millis } from '@/lib/format';
import { DiffView } from './DiffView';

const icons: Record<string, { Icon: LucideIcon; cls: string }> = {
  prompt: { Icon: MessageSquare, cls: 'bg-sky-100 text-sky-700' },
  response: { Icon: Bot, cls: 'bg-violet-100 text-violet-700' },
  request: { Icon: Cpu, cls: 'bg-gray-100 text-gray-600' },
  tool: { Icon: Wrench, cls: 'bg-amber-100 text-amber-800' },
  terminal: { Icon: SquareTerminal, cls: 'bg-gray-800 text-gray-100' },
  file: { Icon: FileText, cls: 'bg-teal-100 text-teal-800' },
  code: { Icon: FilePen, cls: 'bg-green-100 text-green-700' },
};

const tone: Record<Severity, { card: string; note: string }> = {
  critical: { card: 'border-red-600 bg-red-50', note: 'bg-red-200/70 text-red-900' },
  high: { card: 'border-orange-500 bg-orange-50', note: 'bg-orange-200/70 text-orange-950' },
  medium: { card: 'border-amber-500 bg-amber-50', note: 'bg-amber-200/70 text-amber-950' },
  low: { card: 'border-blue-400 bg-blue-50', note: 'bg-blue-100 text-blue-950' },
};

/** Memoized: a long session has thousands of these, and a step changes only two. */
export const EventCard = memo(function EventCard({ event: e, developer, current, onSelect }: { event: AgentEvent; developer: string; current: boolean; onSelect?: (id: string) => void }) {
  const { Icon, cls } = icons[e.action === 'ai.request' ? 'request' : e.type];
  const t = e.risk_flag ? tone[e.alert?.severity ?? 'high'] : null;
  const p = e.payload;
  return (
    <li id={`event-${e.event_id}`} className="relative flex gap-4 pb-5" aria-current={current ? 'step' : undefined}>
      <div className="flex flex-col items-center">
        <span className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-lg ${cls}`}><Icon size={18} aria-hidden /></span>
        <span className="mt-2 w-0.5 flex-1 bg-gray-200" aria-hidden />
      </div>
      <article onClick={() => onSelect?.(e.event_id)} className={`min-w-0 flex-1 rounded-xl border p-4 ${t ? t.card : 'border-gray-200 bg-white'} ${current ? 'ring-2 ring-blue-600 ring-offset-2' : ''}`}>
        <header className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <h3 className="font-semibold">{label(e)}</h3>
          <time dateTime={e.occurred_at} className="text-xs text-gray-600">{eventTime(e.occurred_at)}{p.duration_ms !== undefined && ` • ${millis(p.duration_ms)}`}</time>
          {t && <span className={`ml-auto inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-xs font-medium ${t.note}`}><TriangleAlert size={13} aria-hidden />{riskLabel(e)}</span>}
        </header>
        <Body e={e} developer={developer} />
        {t && e.alert && <p className={`mt-3 flex items-start gap-2 rounded-md px-3 py-2 text-sm ${t.note}`}><TriangleAlert size={16} className="mt-0.5 shrink-0" aria-hidden /><span className="min-w-0 break-words">Warning: {e.alert.description}.</span></p>}
      </article>
    </li>
  );
});

const text = 'mt-2 whitespace-pre-wrap break-words text-sm leading-6';
const mono = 'mt-2 overflow-x-auto whitespace-pre-wrap break-words rounded-lg bg-gray-900 px-3 py-2 font-mono text-[13px] leading-6 text-gray-100';

function Path({ p }: { p: AgentEvent['payload'] }) {
  return <p className="mt-2 text-sm"><code className="break-all rounded bg-gray-100 px-1.5 py-0.5 font-mono text-[13px]">{p.file_path || 'Unknown file'}</code>{p.language && <span className="ml-2 text-gray-600">({p.language})</span>}{p.size !== undefined && <span className="ml-2 text-gray-600">{bytes(p.size)}</span>}</p>;
}

function Failure({ p }: { p: AgentEvent['payload'] }) {
  return p.status === 'error' ? <p className="mt-2 whitespace-pre-wrap break-words text-sm text-red-800">Failed{p.error ? `: ${p.error}` : ''}</p> : null;
}

function Body({ e, developer }: { e: AgentEvent; developer: string }) {
  const p = e.payload;
  if (e.action === 'ai.request') {
    return <p className="mt-1 text-sm text-gray-600">{[p.model, p.input_tokens !== undefined && `${count(p.input_tokens)} tokens in`, p.output_tokens !== undefined && `${count(p.output_tokens)} tokens out`].filter(Boolean).join(' • ')}</p>;
  }
  switch (e.type) {
    case 'prompt':
      return <><p className="mt-0.5 text-xs text-gray-600">{developer}</p><p className={text}>{p.text || 'The prompt text was not recorded.'}</p>{p.attachments && <p className="mt-2 text-sm text-gray-600">Attached: {p.attachments.join(', ')}</p>}</>;
    case 'response':
      return <>{p.model && <p className="mt-0.5 text-xs text-gray-600">{p.model}</p>}<p className={text}>{p.summary || 'The response text was not recorded.'}</p></>;
    case 'terminal':
      return <>{p.description && <p className="mt-1 text-sm">{p.description}</p>}<pre className={mono}><span className="select-none text-gray-400">$ </span>{p.command}</pre>
        <p className="mt-2 text-xs text-gray-600">{[p.cwd, p.exit_code !== undefined && `exit code ${p.exit_code}`].filter(Boolean).join(' • ')}</p><Failure p={p} /></>;
    case 'file':
    case 'code':
      return <><Path p={p} />{p.hunks && <DiffView hunks={p.hunks} truncated={p.diff_truncated} />}<Failure p={p} /></>;
    default:
      return <><p className="mt-1 text-sm">{p.tool_name}</p>{p.input !== undefined && <pre className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-gray-100 px-3 py-2 font-mono text-[13px]">{JSON.stringify(p.input, null, 2)}</pre>}<Failure p={p} /></>;
  }
}
