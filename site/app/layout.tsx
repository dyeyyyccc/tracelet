import type { Metadata, Viewport } from 'next';
import localFont from 'next/font/local';
import type { ReactNode } from 'react';
import './globals.css';

// Self-hosted, as in the web UI: no requests to a font CDN. Licenses are in
// public/fonts and ship with the site.
const instrument = localFont({
  variable: '--font-instrument',
  display: 'swap',
  src: [
    { path: './fonts/instrument-sans-latin-400-normal.woff2', weight: '400', style: 'normal' },
    { path: './fonts/instrument-sans-latin-400-italic.woff2', weight: '400', style: 'italic' },
    { path: './fonts/instrument-sans-latin-500-normal.woff2', weight: '500', style: 'normal' },
    { path: './fonts/instrument-sans-latin-600-normal.woff2', weight: '600', style: 'normal' },
  ],
});

const plex = localFont({
  variable: '--font-plex',
  display: 'swap',
  src: [
    { path: './fonts/ibm-plex-mono-latin-400-normal.woff2', weight: '400', style: 'normal' },
    { path: './fonts/ibm-plex-mono-latin-500-normal.woff2', weight: '500', style: 'normal' },
    { path: './fonts/ibm-plex-mono-latin-600-normal.woff2', weight: '600', style: 'normal' },
  ],
});

const title = 'tracelet: see what your coding agent actually did';
const description =
  "tracelet wraps a coding agent session, records every file it touched step by step, and flags the moments it went in circles or broke your repo's rules. Open source (MIT), one Go binary, nothing leaves your machine.";

export const metadata: Metadata = {
  title,
  description,
  openGraph: {
    title,
    description: 'A step-by-step timeline of every file your coding agent touched, with loop detection and repo rules. Open source and local only.',
    type: 'website',
  },
};

export const viewport: Viewport = {
  themeColor: [
    { media: '(prefers-color-scheme: light)', color: '#DAD9D1' },
    { media: '(prefers-color-scheme: dark)', color: '#151613' },
  ],
};

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="en" className={`${instrument.variable} ${plex.variable}`}>
      <body>{children}</body>
    </html>
  );
}
