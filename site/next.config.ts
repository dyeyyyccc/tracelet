import type { NextConfig } from 'next';

// GitHub Pages serves a project site under /<repo>/. The Pages workflow
// passes that prefix in BASE_PATH; local builds and `next dev` use none.
const basePath = process.env.BASE_PATH ?? '';

const config: NextConfig = {
  output: 'export',
  basePath,
  trailingSlash: true,
  images: { unoptimized: true },
  poweredByHeader: false,
};

export default config;
