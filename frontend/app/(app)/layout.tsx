'use client';

import Link from 'next/link';
import { usePathname, useRouter } from 'next/navigation';
import { useEffect, useState, type ReactNode } from 'react';
import { Activity, BarChart3, Bell, LogOut, ScrollText, Settings, UserRound, Users } from 'lucide-react';
import { LiveProvider, MeProvider, useApi, useLiveState, useLoad } from '@/lib/api';
import type { Me } from '@/lib/types';
import { ErrorNote, Skeleton } from '@/components/ui';

const nav = [
  { href: '/sessions', label: 'Sessions', Icon: ScrollText }, { href: '/alerts', label: 'Alerts', Icon: Bell },
  { href: '/analytics', label: 'Analytics', Icon: BarChart3, employer: true }, { href: '/team', label: 'Team', Icon: Users, employer: true },
  { href: '/settings', label: 'Rules', Icon: Settings, employer: true }, { href: '/account', label: 'Account', Icon: UserRound },
];

function LiveDot() {
  const s = useLiveState();
  return <span role="status" className="flex items-center gap-2 text-xs text-gray-600"><span className={`h-2 w-2 rounded-full ${s === 'live' ? 'bg-green-600' : 'bg-gray-400'}`} aria-hidden />{s === 'live' ? 'Live' : s === 'connecting' ? 'Connecting…' : 'Reconnecting…'}</span>;
}

export default function AppLayout({ children }: { children: ReactNode }) {
  const router = useRouter(), path = usePathname(), api = useApi();
  const { data, setData, error, reload } = useLoad<Me>('/api/me');
  const [out, setOut] = useState(false);
  useEffect(() => {
    const f = () => { setOut(true); router.replace('/login'); };
    window.addEventListener('traceagent:signed-out', f);
    return () => window.removeEventListener('traceagent:signed-out', f);
  }, [router]);
  if (!data || out) return <main className="mx-auto max-w-6xl p-8">{error && !out ? <ErrorNote retry={reload}>{error}</ErrorNote> : <Skeleton />}</main>;
  const signOut = async () => { try { await api('/api/auth/logout', { method: 'POST' }); } finally { router.replace('/login'); } };
  return (
    <MeProvider value={{ me: data, setMe: setData }}>
      <LiveProvider>
        <div className="lg:flex">
          <aside className="border-b border-gray-200 bg-gray-50 lg:sticky lg:top-0 lg:flex lg:h-screen lg:w-56 lg:shrink-0 lg:flex-col lg:border-b-0 lg:border-r">
            <div className="flex items-center justify-between px-4 py-4"><span className="flex items-center gap-2 font-bold"><Activity size={20} aria-hidden />TraceAgent</span><LiveDot /></div>
            <nav aria-label="Main" className="flex gap-1 overflow-x-auto px-2 pb-2 lg:flex-1 lg:flex-col">
              {nav.filter((n) => !n.employer || data.role === 'employer').map(({ href, label, Icon }) => {
                const on = path.startsWith(href);
                return <Link key={href} href={href} aria-current={on ? 'page' : undefined} className={`flex items-center gap-2 rounded-lg px-3 py-2 text-sm font-medium ${on ? 'bg-gray-200 text-gray-900' : 'text-gray-700 hover:bg-gray-100'}`}><Icon size={17} aria-hidden />{label}</Link>;
              })}
              <button onClick={signOut} className="flex items-center gap-2 whitespace-nowrap rounded-lg px-3 py-2 text-sm font-medium text-gray-700 hover:bg-gray-100 lg:mt-auto"><LogOut size={17} aria-hidden />Sign out</button>
            </nav>
            <div className="hidden border-t border-gray-200 px-4 py-3 text-sm lg:block"><p className="truncate font-medium">{data.name}</p><p className="truncate text-xs text-gray-600">{data.org_name}</p></div>
          </aside>
          <main className="min-w-0 flex-1 px-4 py-8 lg:px-10"><div className="mx-auto max-w-6xl">{children}</div></main>
        </div>
      </LiveProvider>
    </MeProvider>
  );
}
