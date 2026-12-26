'use client';

export default function PageError({ reset }: { reset: () => void }) {
  return <main className="mx-auto max-w-md px-6 py-24 text-center"><h1 className="text-2xl font-bold">This page stopped working</h1><p className="mt-2 text-gray-600">Your recorded data is not affected.</p><button className="btn mt-6" onClick={reset}>Reload the page</button></main>;
}
