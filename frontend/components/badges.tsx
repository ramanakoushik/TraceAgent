import { OctagonAlert, ShieldAlert, ShieldCheck } from 'lucide-react';
import type { AlertStatus, Risk, Severity } from '@/lib/types';
import { capital } from '@/lib/format';

const risk = {
  safe: { cls: 'border-green-600 bg-green-100 text-green-800', Icon: ShieldCheck },
  warning: { cls: 'border-amber-600 bg-amber-100 text-amber-900', Icon: ShieldAlert },
  critical: { cls: 'border-red-600 bg-red-100 text-red-800', Icon: OctagonAlert },
};
export function RiskBadge({ risk: r }: { risk: Risk }) {
  const { cls, Icon } = risk[r];
  return <span className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-sm font-medium ${cls}`}><Icon size={14} aria-hidden />{capital(r)}</span>;
}

export const severityColor: Record<Severity, string> = {
  critical: 'bg-red-100 text-red-800', high: 'bg-orange-100 text-orange-800', medium: 'bg-blue-100 text-blue-800', low: 'bg-green-100 text-green-800',
};
export const severityDot: Record<Severity, string> = { critical: 'bg-red-600', high: 'bg-orange-500', medium: 'bg-blue-600', low: 'bg-green-600' };
export function SeverityBadge({ severity }: { severity: Severity }) {
  return <span className={`rounded-md px-2 py-1 text-xs font-medium ${severityColor[severity]}`}>{capital(severity)}</span>;
}
export const statusColor: Record<AlertStatus, string> = {
  new: 'bg-red-100 text-red-800', investigating: 'bg-orange-100 text-orange-800', acknowledged: 'bg-blue-100 text-blue-800', resolved: 'bg-green-100 text-green-800',
};
export const toolColor = (t: string) => (/claude/i.test(t) ? 'bg-orange-500' : /cursor/i.test(t) ? 'bg-blue-600' : /gemini/i.test(t) ? 'bg-violet-600' : /opencode/i.test(t) ? 'bg-teal-600' : 'bg-gray-500');
