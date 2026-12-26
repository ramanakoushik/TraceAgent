import { NextResponse, type NextRequest } from 'next/server';
import { apiUrl } from '@/lib/config';

/** Sets a strict Content-Security-Policy with a fresh nonce for each page. */
export function proxy(req: NextRequest) {
  const nonce = btoa(crypto.randomUUID());
  const api = apiUrl();
  const connect = ["'self'", ...(api ? [api, api.replace(/^http/, 'ws')] : [])];
  const dev = process.env.NODE_ENV === 'development';
  const csp = [
    "default-src 'self'",
    `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'${dev ? " 'unsafe-eval'" : ''}`,
    "style-src 'self' 'unsafe-inline'",
    "img-src 'self' data:",
    "font-src 'self'",
    `connect-src ${connect.join(' ')}`,
    "frame-ancestors 'none'",
    "base-uri 'none'",
    "form-action 'self'",
    "object-src 'none'",
  ].join('; ');
  const headers = new Headers(req.headers);
  headers.set('x-nonce', nonce);
  headers.set('Content-Security-Policy', csp);
  const res = NextResponse.next({ request: { headers } });
  res.headers.set('Content-Security-Policy', csp);
  res.headers.set('X-Content-Type-Options', 'nosniff');
  res.headers.set('Referrer-Policy', 'no-referrer');
  return res;
}

export const config = { matcher: '/((?!_next/static|favicon.ico|icon.svg).*)' };
