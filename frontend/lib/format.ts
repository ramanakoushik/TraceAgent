import { format } from 'date-fns';

export const sessionTime = (iso: string) => format(new Date(iso), 'MMM d, HH:mm');
export const alertTime = (iso: string) => format(new Date(iso), 'MMM d, yyyy, HH:mm:ss');
export const eventTime = (iso: string) => format(new Date(iso), 'hh:mm:ss a');
export const day = (iso: string) => format(new Date(iso), 'MMM d, yyyy');

export function duration(s: number): string {
  s = Math.max(0, Math.round(s));
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), p = (n: number) => String(n).padStart(2, '0');
  return h ? `${h}h ${p(m)}m` : m ? `${m}m ${p(s % 60)}s` : `${s}s`;
}
export const millis = (ms: number) => (ms < 1000 ? `${Math.round(ms)}ms` : duration(ms / 1000));
export const bytes = (n: number) => (n < 1024 ? `${n} bytes` : n < 1048576 ? `${(n / 1024).toFixed(1)} KB` : `${(n / 1048576).toFixed(1)} MB`);
export const count = (n: number) => n.toLocaleString('en-US');
export const compact = (n: number) => new Intl.NumberFormat('en-US', { notation: 'compact', maximumFractionDigits: 1 }).format(n);
export const plural = (n: number, w: string) => `${count(n)} ${w}${n === 1 ? '' : 's'}`;
export const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

/** Percentage change, or null when there is nothing to compare with. */
export function change(now: number, before: number): number | null {
  return before === 0 ? null : Math.round(((now - before) / before) * 100);
}
export const timeZone = () => {
  try { return Intl.DateTimeFormat('en-US', { timeZoneName: 'short' }).formatToParts().find((p) => p.type === 'timeZoneName')?.value ?? 'local'; } catch { return 'local'; }
};
