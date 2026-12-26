import type { Config } from 'tailwindcss';

export default {
  content: ['./app/**/*.tsx', './components/**/*.tsx'],
  theme: { extend: { fontFamily: { sans: ['Inter Variable', 'system-ui', 'sans-serif'] }, colors: { chart: '#257de0' } } },
} satisfies Config;
