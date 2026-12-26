'use client';

import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import type { LiveMessage, Me } from './types';

export class ApiError extends Error {
  constructor(public status: number, message: string) { super(message); }
}

export type Call = <T>(path: string, init?: { method?: string; body?: unknown; signal?: AbortSignal }) => Promise<T>;

const Url = createContext('');
export function ApiProvider({ url, children }: { url: string; children: ReactNode }) {
  return <Url.Provider value={url}>{children}</Url.Provider>;
}

/** Returns a function that calls the backend, signed in by cookie. */
export function useApi(): Call {
  const base = useContext(Url);
  return useCallback(async <T,>(path: string, init: { method?: string; body?: unknown; signal?: AbortSignal } = {}) => {
    let res: Response;
    try {
      res = await fetch(base + path, {
        method: init.method ?? 'GET', credentials: 'include', signal: init.signal,
        headers: init.body === undefined ? undefined : { 'Content-Type': 'application/json' },
        body: init.body === undefined ? undefined : JSON.stringify(init.body),
      });
    } catch (e) {
      if (init.signal?.aborted) throw e;
      throw new ApiError(0, 'Can’t reach the TraceAgent server. Check your connection and try again.');
    }
    if (res.status === 204) return undefined as T;
    const data = await res.json().catch(() => null);
    if (!res.ok) {
      if (res.status === 401 && path !== '/api/auth/login') window.dispatchEvent(new Event('traceagent:signed-out'));
      throw new ApiError(res.status, data?.error ?? `The server answered with an error (${res.status}).`);
    }
    return data as T;
  }, [base]);
}

export const message = (e: unknown) => (e instanceof Error ? e.message : 'Something went wrong.');

/** Loads data and reloads it when the path changes. Old data stays visible meanwhile. */
export function useLoad<T>(path: string | null) {
  const api = useApi();
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [round, setRound] = useState(0);
  useEffect(() => {
    if (path === null) return;
    const ctl = new AbortController();
    setLoading(true);
    api<T>(path, { signal: ctl.signal })
      .then((d) => { setData(d); setError(null); setLoading(false); })
      .catch((e) => { if (!ctl.signal.aborted) { setError(message(e)); setLoading(false); } });
    return () => ctl.abort();
  }, [api, path, round]);
  const reload = useCallback(() => setRound((r) => r + 1), []);
  return { data, setData, error, loading, reload };
}

export type LiveState = 'connecting' | 'live' | 'offline';
type Listener = (m: LiveMessage) => void;
const Live = createContext<{ state: LiveState; listen: (l: Listener) => () => void }>({ state: 'connecting', listen: () => () => {} });

/** Keeps one WebSocket open and shares its messages with every page. */
export function LiveProvider({ children }: { children: ReactNode }) {
  const base = useContext(Url);
  const listeners = useRef(new Set<Listener>());
  const [state, setState] = useState<LiveState>('connecting');
  useEffect(() => {
    let ws: WebSocket | undefined, timer: ReturnType<typeof setTimeout>, tries = 0, stopped = false, before = false;
    const emit = (m: LiveMessage) => listeners.current.forEach((l) => l(m));
    const connect = () => {
      ws = new WebSocket((base || window.location.origin).replace(/^http/, 'ws') + '/ws');
      ws.onopen = () => {
        tries = 0;
        setState('live');
        if (before) emit({ type: 'resync' }); // catch up on whatever was missed
        before = true;
      };
      ws.onmessage = (e) => { try { emit(JSON.parse(e.data)); } catch { /* ignore an unreadable message */ } };
      ws.onclose = () => {
        if (stopped) return;
        setState('offline');
        timer = setTimeout(connect, Math.min(30000, 1000 * 2 ** tries++) * (0.5 + Math.random() / 2));
      };
    };
    connect();
    return () => { stopped = true; clearTimeout(timer); ws?.close(); };
  }, [base]);
  const listen = useCallback((l: Listener) => { listeners.current.add(l); return () => { listeners.current.delete(l); }; }, []);
  return <Live.Provider value={{ state, listen }}>{children}</Live.Provider>;
}
export const useLiveState = () => useContext(Live).state;
export function useLive(fn: Listener) {
  const { listen } = useContext(Live);
  const ref = useRef(fn);
  useEffect(() => { ref.current = fn; });
  useEffect(() => listen((m) => ref.current(m)), [listen]);
}

/** Runs fn once things have been quiet for a moment, but at least every 2 seconds. */
export function useThrottled(fn: () => void, wait = 400) {
  const ref = useRef(fn);
  useEffect(() => { ref.current = fn; });
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const first = useRef(0);
  useEffect(() => () => clearTimeout(timer.current), []);
  return useCallback(() => {
    const now = Date.now();
    if (!first.current) first.current = now;
    clearTimeout(timer.current);
    timer.current = setTimeout(() => { first.current = 0; ref.current(); }, Math.max(0, Math.min(wait, first.current + 2000 - now)));
  }, [wait]);
}

const MeCtx = createContext<{ me: Me; setMe: (m: Me) => void } | null>(null);
export const MeProvider = MeCtx.Provider;
export function useMe() {
  const v = useContext(MeCtx);
  if (!v) throw new Error('useMe needs a signed-in page');
  return v;
}
