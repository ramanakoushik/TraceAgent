'use client';

import { useState } from 'react';
import { message, useApi } from '@/lib/api';
import type { Issued } from '@/lib/types';
import { alt, ConsentNotice, Field, Shell, TokenIssued } from '@/components/Onboarding';
import { ErrorNote } from '@/components/ui';

export default function Signup() {
  const api = useApi();
  const [org, setOrg] = useState(''), [name, setName] = useState(''), [consent, setConsent] = useState(false);
  const [error, setError] = useState(''), [busy, setBusy] = useState(false), [issued, setIssued] = useState<Issued | null>(null);
  if (issued) return <TokenIssued issued={issued} />;
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true); setError('');
    try { setIssued(await api<Issued>('/api/orgs', { method: 'POST', body: { org_name: org, name, consent } })); } catch (x) { setError(message(x)); setBusy(false); }
  };
  return (
    <Shell title="Create an organization" footer={alt('Already have a token?', '/login', 'Sign in')}>
      <form onSubmit={submit}>
        {error && <ErrorNote>{error}</ErrorNote>}
        <Field label="Organization name" required maxLength={100} value={org} onChange={(e) => setOrg(e.target.value)} />
        <Field label="Your name" required maxLength={100} autoComplete="name" value={name} onChange={(e) => setName(e.target.value)} hint="You will be the employer and see every session in the organization." />
        <ConsentNotice />
        <label className="mb-6 flex items-start gap-2 text-sm"><input type="checkbox" className="mt-0.5" checked={consent} onChange={(e) => setConsent(e.target.checked)} />Record my own AI coding sessions too (optional)</label>
        <button className="btn-primary w-full" disabled={busy}>Create organization</button>
      </form>
    </Shell>
  );
}
