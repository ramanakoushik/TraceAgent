/**
 * Backend address as the browser sees it. Read by name at run time, because
 * Next.js would otherwise freeze NEXT_PUBLIC_ values into the image at build
 * time. An empty value means the dashboard and backend share one origin.
 */
export function apiUrl(): string {
  const name = 'NEXT_PUBLIC_API_URL';
  return (process.env[name] ?? 'http://localhost:8080').replace(/\/+$/, '');
}
