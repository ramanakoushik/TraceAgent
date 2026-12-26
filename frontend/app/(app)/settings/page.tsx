'use client';

import { useEffect, useState } from 'react';
import { Plus, Trash2 } from 'lucide-react';
import { message, useApi, useLoad } from '@/lib/api';
import type { Pattern, Rule, Severity } from '@/lib/types';
import { capital } from '@/lib/format';
import { ErrorNote, PageTitle, Skeleton } from '@/components/ui';

function Saved({ on }: { on: boolean }) { return <span role="status" className="text-sm text-green-800">{on ? 'Saved' : ''}</span>; }

function Rules() {
  const api = useApi();
  const { data, error, reload } = useLoad<{ rules: Rule[]; defaults: Rule[] }>('/api/settings/rules');
  const [rules, setRules] = useState<Rule[]>([]), [failed, setFailed] = useState(''), [saved, setSaved] = useState(false), [busy, setBusy] = useState(false);
  useEffect(() => { if (data) setRules(data.rules); }, [data]);
  const edit = (id: string, p: Partial<Rule>) => { setSaved(false); setRules((l) => l.map((r) => (r.id === id ? { ...r, ...p } : r))); };
  const save = async () => {
    setBusy(true); setFailed('');
    try {
      const body = { rules: rules.map(({ id, enabled, severity, patterns, threshold, window_seconds }) => ({ id, enabled, severity, patterns: patterns ?? [], threshold: threshold ?? 0, window_seconds: window_seconds ?? 0 })) };
      setRules((await api<{ rules: Rule[] }>('/api/settings/rules', { method: 'PUT', body })).rules); setSaved(true);
    } catch (e) { setFailed(message(e)); } finally { setBusy(false); }
  };
  if (!data) return error ? <ErrorNote retry={reload}>{error}</ErrorNote> : <Skeleton />;
  return (
    <section aria-labelledby="rules-h">
      <h2 id="rules-h" className="text-xl font-semibold">Alert rules</h2><p className="mb-4 mt-1 text-sm text-gray-600">Changes apply to new events within a few seconds.</p>
      <div className="space-y-3">{rules.map((r) => (
        <div key={r.id} className={`card p-5 ${r.enabled ? '' : 'bg-gray-50'}`}>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <label className="flex min-w-0 flex-1 gap-3"><input type="checkbox" className="mt-1" checked={r.enabled} onChange={(e) => edit(r.id, { enabled: e.target.checked })} /><span><span className="font-medium">{r.name}</span> <code className="ml-1 text-xs text-gray-600">{r.event}</code><span className="mt-0.5 block text-sm text-gray-600">{r.description}</span></span></label>
            <select aria-label={`Severity of ${r.name}`} className="input w-auto" value={r.severity} onChange={(e) => edit(r.id, { severity: e.target.value as Severity })}>{['critical', 'high', 'medium', 'low'].map((s) => <option key={s} value={s}>{capital(s)}</option>)}</select>
          </div>
          {(r.threshold || r.window_seconds) !== undefined && <div className="ml-7 mt-3 flex flex-wrap gap-4 text-sm">
            {r.threshold !== undefined && <label className="flex items-center gap-2">Threshold<input type="number" min={1} max={100000} className="input w-24" value={r.threshold} onChange={(e) => edit(r.id, { threshold: Number(e.target.value) })} />{r.threshold_unit}</label>}
            {r.window_seconds !== undefined && <label className="flex items-center gap-2">within<input type="number" min={1} max={86400} className="input w-24" value={r.window_seconds} onChange={(e) => edit(r.id, { window_seconds: Number(e.target.value) })} />seconds</label>}
          </div>}
          {r.pattern_kind && <details className="ml-7 mt-3 text-sm"><summary className="cursor-pointer font-medium">{r.pattern_kind === 'regex' ? 'Command patterns' : 'File names'} ({(r.patterns ?? []).filter(Boolean).length})</summary><textarea aria-label={`Patterns of ${r.name}`} rows={8} spellCheck={false} className="input mt-2 font-mono" value={(r.patterns ?? []).join('\n')} onChange={(e) => edit(r.id, { patterns: e.target.value.split('\n') })} /><p className="mt-1 text-gray-600">One {r.pattern_kind === 'regex' ? 'regular expression' : 'file name'} per line.{r.pattern_kind === 'filename' && ' * matches anything.'}</p></details>}
        </div>
      ))}</div>
      {failed && <div className="mt-4"><ErrorNote>{failed}</ErrorNote></div>}
      <div className="mt-4 flex items-center gap-3"><button className="btn-primary" disabled={busy} onClick={save}>Save alert rules</button><button className="btn" onClick={() => { setRules(data.defaults); setSaved(false); }}>Restore defaults</button><Saved on={saved} /></div>
    </section>
  );
}

function Redaction() {
  const api = useApi();
  const { data, error, reload } = useLoad<{ builtin: Pattern[]; disabled: string[] | null; custom: Pattern[] | null }>('/api/settings/redaction');
  const [off, setOff] = useState<string[]>([]), [custom, setCustom] = useState<Pattern[]>([]), [failed, setFailed] = useState(''), [saved, setSaved] = useState(false), [busy, setBusy] = useState(false);
  useEffect(() => { if (data) { setOff(data.disabled ?? []); setCustom(data.custom ?? []); } }, [data]);
  const change = (l: Pattern[]) => { setCustom(l); setSaved(false); };
  const save = async () => {
    setBusy(true); setFailed('');
    try { await api('/api/settings/redaction', { method: 'PUT', body: { disabled: off, custom } }); setSaved(true); } catch (e) { setFailed(message(e)); } finally { setBusy(false); }
  };
  if (!data) return error ? <ErrorNote retry={reload}>{error}</ErrorNote> : <Skeleton />;
  return (
    <section aria-labelledby="red-h">
      <h2 id="red-h" className="text-xl font-semibold">Redaction</h2><p className="mb-4 mt-1 text-sm text-gray-600">Matching text is replaced with [REDACTED] before it is stored. Already stored events don’t change. Collectors pick up changes within five minutes.</p>
      <div className="card divide-y divide-gray-200">{data.builtin.map((p) => (
        <label key={p.id} className="flex items-start gap-3 px-5 py-3 text-sm"><input type="checkbox" className="mt-0.5" checked={!off.includes(p.id)} onChange={(e) => { setSaved(false); setOff((l) => (e.target.checked ? l.filter((x) => x !== p.id) : [...l, p.id])); }} /><span className="min-w-0"><span className="font-medium">{p.name}</span><code className="block break-all text-xs text-gray-600">{p.pattern}</code></span></label>
      ))}</div>
      {off.length > 0 && <p className="mt-3 rounded-lg bg-amber-100 px-4 py-2 text-sm text-amber-950">Secrets matched only by a pattern that is turned off will be stored in readable form.</p>}
      <h3 className="mb-2 mt-6 font-medium">Your patterns</h3>
      <div className="space-y-2">{custom.map((p, i) => (
        <div key={i} className="flex flex-wrap gap-2"><input aria-label="Pattern name" placeholder="Name" className="input w-48" value={p.name} onChange={(e) => change(custom.map((x, j) => (j === i ? { ...x, name: e.target.value } : x)))} /><input aria-label="Regular expression" placeholder="Regular expression, for example ik_[a-z0-9]{20}" spellCheck={false} className="input min-w-52 flex-1 font-mono" value={p.pattern} onChange={(e) => change(custom.map((x, j) => (j === i ? { ...x, pattern: e.target.value } : x)))} /><button className="btn" aria-label={`Remove ${p.name || 'pattern'}`} onClick={() => change(custom.filter((_, j) => j !== i))}><Trash2 size={16} /></button></div>
      ))}</div>
      <button className="btn mt-2" onClick={() => change([...custom, { id: '', name: '', pattern: '' }])}><Plus size={16} />Add a pattern</button>
      {failed && <div className="mt-4"><ErrorNote>{failed}</ErrorNote></div>}
      <div className="mt-4 flex items-center gap-3"><button className="btn-primary" disabled={busy} onClick={save}>Save redaction</button><Saved on={saved} /></div>
    </section>
  );
}

export default function Settings() { return <><PageTitle title="Rules">Decide what raises an alert and what is removed before storage.</PageTitle><div className="space-y-12"><Rules /><Redaction /></div></>; }
