'use client';

import { useState } from 'react';
import { message, useApi, useLoad, useMe } from '@/lib/api';
import type { Employee, Issued } from '@/lib/types';
import { day } from '@/lib/format';
import { Confirm, CopyBox, ErrorNote, PageTitle, Skeleton } from '@/components/ui';

export default function Team() {
  const api = useApi(), { me } = useMe();
  const { data, error, reload } = useLoad<{ employees: Employee[] }>('/api/employees');
  const [ask, setAsk] = useState<{ e: Employee; what: 'token' | 'disable' } | null>(null), [issued, setIssued] = useState<Issued | null>(null), [failed, setFailed] = useState('');
  const run = async (f: () => Promise<unknown>) => { setFailed(''); try { await f(); reload(); } catch (e) { setFailed(message(e)); } };
  const status = (e: Employee, s: string) => run(() => api(`/api/employees/${e.emp_id}`, { method: 'PATCH', body: { status: s } }));
  const token = (e: Employee) => run(async () => setIssued(await api<Issued>(`/api/employees/${e.emp_id}/token`, { method: 'POST' })));
  return (
    <>
      <PageTitle title="Team">Developers in {me.org_name}.</PageTitle>
      <section className="card mb-6 p-5"><h2 className="font-semibold">Invite developers</h2><p className="mb-3 mt-1 text-sm text-gray-600">Share this organization ID. Developers enter it on the “Join your team” page, accept the consent notice and get their own token.</p><CopyBox value={me.org_id} label="organization ID" /></section>
      {(error || failed) && <ErrorNote retry={error ? reload : undefined}>{error ?? failed}</ErrorNote>}
      {issued && <section className="card mb-6 border-blue-400 p-5"><h2 className="font-semibold">New token for {issued.employee.name}</h2><p className="mb-3 mt-1 text-sm text-gray-600">Send it to them privately. It is shown only once, and their old token no longer works.</p><CopyBox value={issued.token} label="token" /><button className="btn mt-3" onClick={() => setIssued(null)}>Done</button></section>}
      {!data ? !error && <Skeleton /> : (
        <div className="card relative overflow-x-auto"><table className="w-full min-w-[720px]"><thead className="border-b border-gray-200"><tr>{['Name', 'Role', 'Recording consent', 'Token expires', 'Status', ''].map((h) => <th key={h} className="th">{h || <span className="sr-only">Actions</span>}</th>)}</tr></thead>
          <tbody className="divide-y divide-gray-200">{data.employees.map((e) => (
            <tr key={e.emp_id}><td className="td font-medium">{e.name}{e.emp_id === me.emp_id && ' (you)'}</td><td className="td">{e.role === 'employer' ? 'Employer' : 'Employee'}</td><td className="td">{e.consent ? 'Given' : 'Not given'}</td><td className="td">{new Date(e.token_expires_at) < new Date() ? 'Expired' : day(e.token_expires_at)}</td><td className="td">{e.status === 'active' ? 'Active' : 'Disabled'}</td>
              <td className="td">{e.emp_id !== me.emp_id && <div className="flex justify-end gap-2"><button className="btn" onClick={() => setAsk({ e, what: 'token' })}>New token</button>{e.status === 'active' ? <button className="btn" onClick={() => setAsk({ e, what: 'disable' })}>Disable</button> : <button className="btn" onClick={() => status(e, 'active')}>Enable</button>}</div>}</td></tr>
          ))}</tbody></table></div>
      )}
      {ask && <Confirm title={ask.what === 'token' ? `Issue a new token for ${ask.e.name}?` : `Disable ${ask.e.name}?`} action={ask.what === 'token' ? 'Issue token' : 'Disable'} onClose={() => setAsk(null)} onConfirm={() => void (ask.what === 'token' ? token(ask.e) : status(ask.e, 'disabled'))}>
        {ask.what === 'token' ? 'Their current token stops working at once, both for signing in and for their collector.' : 'They can no longer sign in and their collector stops sending events. Recorded sessions are kept.'}</Confirm>}
    </>
  );
}
