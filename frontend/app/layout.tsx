import type { Metadata } from 'next';
import type { ReactNode } from 'react';
import '@fontsource-variable/inter';
import './globals.css';
import { ApiProvider } from '@/lib/api';
import { apiUrl } from '@/lib/config';

export const metadata: Metadata = { title: { default: 'TraceAgent', template: '%s · TraceAgent' }, description: 'Observability for AI coding agents' };
export const dynamic = 'force-dynamic'; // the backend address is read when the page is served

export default function Root({ children }: { children: ReactNode }) {
  return <html lang="en"><body><ApiProvider url={apiUrl()}>{children}</ApiProvider></body></html>;
}
