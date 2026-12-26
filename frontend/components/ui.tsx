'use client';

import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Check, Copy } from 'lucide-react';

export function PageTitle({ title, children, actions }: { title: string; children?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
      <div><h1 className="text-3xl font-bold tracking-tight">{title}</h1>{children && <p className="mt-1 text-sm text-gray-600">{children}</p>}</div>
      {actions && <div className="flex flex-wrap gap-2">{actions}</div>}
    </div>
  );
}

export function ErrorNote({ children, retry }: { children: ReactNode; retry?: () => void }) {
  return (
    <div role="alert" className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-red-300 bg-red-50 px-4 py-3 text-sm text-red-900">
      <span>{children}</span>{retry && <button className="btn" onClick={retry}>Try again</button>}
    </div>
  );
}

export function Skeleton({ rows = 4 }: { rows?: number }) {
  return <div role="status" aria-label="Loading" className="space-y-3">{Array.from({ length: rows }, (_, i) => <div key={i} className="h-14 animate-pulse rounded-xl bg-gray-100" />)}</div>;
}

export function CopyBox({ value, label }: { value: string; label: string }) {
  const [state, setState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const copy = async () => {
    try { await navigator.clipboard.writeText(value); setState('copied'); } catch { setState('failed'); }
    setTimeout(() => setState('idle'), 2000);
  };
  return (
    <div className="flex items-stretch gap-2">
      <code className="min-w-0 flex-1 select-all overflow-x-auto whitespace-pre rounded-lg border border-gray-200 bg-gray-50 px-3 py-2 font-mono text-sm">{value}</code>
      <button className="btn w-28" onClick={copy} aria-label={`Copy ${label}`}>
        {state === 'copied' ? <><Check size={16} />Copied</> : state === 'failed' ? 'Select it' : <><Copy size={16} />Copy</>}
      </button>
    </div>
  );
}

/** Confirmation dialog using the browser's own modal, which handles focus and Escape. */
export function Confirm({ title, children, action, onConfirm, onClose }: { title: string; children: ReactNode; action: string; onConfirm: () => void; onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => { ref.current?.showModal(); }, []);
  return (
    <dialog ref={ref} onClose={onClose} aria-labelledby="confirm-title" className="w-[min(28rem,calc(100vw-2rem))] rounded-xl p-6 shadow-xl backdrop:bg-black/40">
      <h2 id="confirm-title" className="text-lg font-semibold">{title}</h2>
      <div className="mt-2 text-sm text-gray-600">{children}</div>
      <div className="mt-6 flex justify-end gap-2">
        <button className="btn" onClick={() => ref.current?.close()}>Cancel</button>
        <button className="btn-primary" onClick={() => { onConfirm(); ref.current?.close(); }}>{action}</button>
      </div>
    </dialog>
  );
}

export function Pager({ offset, limit, total, onChange }: { offset: number; limit: number; total: number; onChange: (o: number) => void }) {
  if (total <= limit) return null;
  return (
    <div className="mt-4 flex items-center justify-between text-sm text-gray-600">
      <span>{offset + 1}–{Math.min(offset + limit, total)} of {total}</span>
      <div className="flex gap-2">
        <button className="btn" disabled={offset === 0} onClick={() => onChange(Math.max(0, offset - limit))}>Previous</button>
        <button className="btn" disabled={offset + limit >= total} onClick={() => onChange(offset + limit)}>Next</button>
      </div>
    </div>
  );
}
