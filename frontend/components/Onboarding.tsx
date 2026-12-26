'use client';

import Link from 'next/link';
import { useState, type ReactNode } from 'react';
import { useRouter } from 'next/navigation';
import { Activity } from 'lucide-react';
import type { Issued } from '@/lib/types';
import { day } from '@/lib/format';
import { CopyBox } from './ui';

export function Shell({ title, children, footer }: { title: string; children: ReactNode; footer?: ReactNode }) {
  return (
    <main className="flex min-h-screen items-center justify-center bg-gray-50 px-4 py-12">
      <div className="w-full max-w-lg">
        <p className="mb-6 flex items-center justify-center gap-2 text-lg font-bold"><Activity aria-hidden />TraceAgent</p>
        <div className="card p-8"><h1 className="mb-6 text-2xl font-bold">{title}</h1>{children}</div>
        {footer && <div className="mt-6 text-center text-sm text-gray-600">{footer}</div>}
      </div>
    </main>
  );
}

export function Field({ label, hint, ...p }: { label: string; hint?: string } & React.InputHTMLAttributes<HTMLInputElement>) {
  return <label className="mb-4 block text-sm font-medium">{label}<input className="input mt-1 font-normal" {...p} />{hint && <span className="mt-1 block font-normal text-gray-600">{hint}</span>}</label>;
}

export function ConsentNotice() {
  return (
    <div className="mb-4 rounded-lg border border-gray-200 bg-gray-50 p-4 text-sm leading-6 text-gray-700">
      <p className="font-medium text-gray-900">What TraceAgent records</p>
      <ul className="mt-1 list-disc pl-5">
        <li>Your prompts, the AI’s responses, tool calls, terminal commands, file names and code changes during AI coding sessions.</li>
        <li>API keys, passwords and tokens that match known patterns are removed before anything is stored.</li>
        <li>You and your employer can see your sessions. Other employees cannot.</li>
        <li>You can pause recording on your machine at any time, or withdraw consent on the Account page.</li>
      </ul>
    </div>
  );
}

/** Shown after sign-up and joining: the only time the token is visible. */
export function TokenIssued({ issued }: { issued: Issued }) {
  const router = useRouter();
  const [saved, setSaved] = useState(false);
  const e = issued.employee;
  return (
    <Shell title={`Welcome, ${e.name}`}>
      {e.role === 'employer' && <div className="mb-6"><p className="mb-2 text-sm font-medium">Organization ID: share this with your team so they can join</p><CopyBox value={e.org_id} label="organization ID" /></div>}
      <p className="mb-2 text-sm font-medium">Your personal token</p>
      <CopyBox value={issued.token} label="token" />
      <p className="mt-2 text-sm text-gray-600">You sign in with this token, and your collector uses it too. It is shown only once, so save it in your password manager. It expires on {day(e.token_expires_at)}.</p>
      <label className="my-6 flex items-start gap-2 text-sm"><input type="checkbox" className="mt-0.5" checked={saved} onChange={(x) => setSaved(x.target.checked)} />I have saved my token</label>
      <button className="btn-primary w-full" disabled={!saved} onClick={() => router.push(e.consent ? '/account' : '/sessions')}>{e.consent ? 'Set up the collector' : 'Open the dashboard'}</button>
    </Shell>
  );
}
export const alt = (text: string, href: string, link: string) => <p>{text} <Link href={href} className="font-medium text-gray-900 underline">{link}</Link></p>;
