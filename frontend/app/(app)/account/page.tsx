'use client';

import { useState } from 'react';
import { message, useApi, useMe } from '@/lib/api';
import type { Issued, Me } from '@/lib/types';
import { day } from '@/lib/format';
import { ConsentNotice } from '@/components/Onboarding';
import { Confirm, CopyBox, ErrorNote, PageTitle } from '@/components/ui';

export default function Account() {
  const api = useApi(), { me, setMe } = useMe();
  const [ask, setAsk] = useState<'rotate' | 'withdraw' | null>(null), [token, setToken] = useState(''), [error, setError] = useState('');
  const run = async (f: () => Promise<void>) => { setError(''); try { await f(); } catch (e) { setError(message(e)); } };
  const rotate = () => run(async () => { const r = await api<Issued>('/api/me/token', { method: 'POST' }); setToken(r.token); setMe({ ...me, token_expires_at: r.employee.token_expires_at }); });
  const consent = (v: boolean) => run(async () => setMe(await api<Me>('/api/me', { method: 'PATCH', body: { consent: v } })));
  return (
    <>
      <PageTitle title="Account">{me.name}, {me.role} at {me.org_name}</PageTitle>
      {error && <ErrorNote>{error}</ErrorNote>}
      <div className="space-y-6">
        <section className="card p-6"><h2 className="text-lg font-semibold">Set up the collector</h2>
          <p className="mb-4 mt-1 text-sm text-gray-600">The collector runs on your machine and records Claude Code, Gemini CLI and OpenCode sessions.</p>
          <p className="mb-2 text-sm font-medium">1. Install it (macOS or Linux)</p><CopyBox label="install command" value={`curl -fsSL ${me.server_url}/install.sh | sh`} />
          <p className="mt-2 text-sm text-gray-600">On Windows, <a className="underline" href={`${me.server_url}/downloads/traceagent-collector-windows-amd64.exe`}>download the collector</a> and save it as traceagent-collector.exe.</p>
          <p className="mb-2 mt-5 text-sm font-medium">2. Connect it, and paste your token when asked</p><CopyBox label="setup command" value={`~/.local/bin/traceagent-collector setup --server ${me.server_url}`} />
          <p className="mb-2 mt-5 text-sm font-medium">3. Restart any open AI coding sessions</p>
          <p className="text-sm text-gray-600">To pause recording at any time, run <code className="rounded bg-gray-100 px-1.5 py-0.5">~/.local/bin/traceagent-collector pause</code>.</p>
        </section>
        <section className="card p-6"><h2 className="text-lg font-semibold">Personal token</h2>
          {token ? <><p className="mb-3 mt-1 text-sm text-gray-600">This is your new token. It is shown only once. Your collector needs it too: run <code className="rounded bg-gray-100 px-1.5 py-0.5">~/.local/bin/traceagent-collector token</code> and paste it.</p><CopyBox value={token} label="token" /><button className="btn mt-3" onClick={() => setToken('')}>I have saved it</button></>
            : <><p className="mb-3 mt-1 text-sm text-gray-600">Expires on {day(me.token_expires_at)}. Replace it before then to keep recording.</p><button className="btn" onClick={() => setAsk('rotate')}>Replace token</button></>}
        </section>
        <section className="card p-6"><h2 className="mb-3 text-lg font-semibold">Recording consent</h2><ConsentNotice />
          {me.consent ? <><p className="mb-3 text-sm">You agreed to your sessions being recorded.</p><button className="btn" onClick={() => setAsk('withdraw')}>Withdraw consent</button></> : <><p className="mb-3 text-sm">You have not agreed, so nothing is recorded.</p><button className="btn-primary" onClick={() => void consent(true)}>Agree to recording</button></>}
        </section>
      </div>
      {ask === 'rotate' && <Confirm title="Replace your token?" action="Replace token" onClose={() => setAsk(null)} onConfirm={() => void rotate()}>The current token stops working at once. Your collector keeps events on your machine until you give it the new one.</Confirm>}
      {ask === 'withdraw' && <Confirm title="Withdraw consent?" action="Withdraw consent" onClose={() => setAsk(null)} onConfirm={() => void consent(false)}>New events are refused from now on. Sessions already recorded are kept.</Confirm>}
    </>
  );
}
