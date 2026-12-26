/** @type {import('next').NextConfig} */
export default {
  output: 'standalone',
  poweredByHeader: false,
  images: { unoptimized: true }, // no images need the optimizer, so its endpoint stays off
  outputFileTracingRoot: import.meta.dirname,
};
