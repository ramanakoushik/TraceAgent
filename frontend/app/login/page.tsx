'use client';

import { useState } from 'react';
import { useRouter } from 'next/navigation';
import { message, useApi } from '@/lib/api';
import { alt, Field, Shell } from '@/components/Onboarding';
import { ErrorNote } from '@/components/ui';

export default function Login() {
  const api = useApi(), router = useRouter();
  const [token, setToken] = useState(''), [error, setError] = useState(''), [busy, setBusy] = useState(false);
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true); setError('');
    try { await api('/api/auth/login', { method: 'POST', body: { token } }); router.push('/sessions'); } catch (x) { setError(message(x)); setBusy(false); }
  };
  return (
    <Shell title="Sign in" footer={<div className="space-y-1">{alt('New team?', '/signup', 'Create an organization')}{alt('Have an organization ID?', '/join', 'Join your team')}</div>}>
      <form onSubmit={submit}>
        {error && <ErrorNote>{error}</ErrorNote>}
        <Field label="Personal token" type="password" autoComplete="current-password" required value={token} onChange={(e) => setToken(e.target.value)} hint="Starts with ta_. If you lost it, ask your employer for a new one." />
        <button className="btn-primary w-full" disabled={busy}>Sign in</button>
      </form>
    </Shell>
  );
}
