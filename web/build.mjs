// Builds the UI into ../internal/web/dist, which the Go binary embeds.
// The output is committed so `go install` works without Node.
import * as esbuild from 'esbuild';
import { cpSync, mkdirSync, rmSync } from 'node:fs';

const out = '../internal/web/dist';
const watch = process.argv.includes('--watch');

rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });
cpSync('src/index.html', `${out}/index.html`);
cpSync('src/theme.js', `${out}/theme.js`);
// The fonts are under the SIL Open Font License, which travels with them.
mkdirSync(`${out}/fonts`, { recursive: true });
cpSync('node_modules/@fontsource/instrument-sans/LICENSE', `${out}/fonts/LICENSE-instrument-sans.txt`);
cpSync('node_modules/@fontsource/ibm-plex-mono/LICENSE', `${out}/fonts/LICENSE-ibm-plex-mono.txt`);

const ctx = await esbuild.context({
  entryPoints: { app: 'src/main.ts' },
  bundle: true,
  minify: !watch,
  sourcemap: watch ? 'inline' : false,
  target: ['es2022'],
  format: 'esm',
  outdir: out,
  loader: { '.woff2': 'file' },
  assetNames: 'fonts/[name]',
  legalComments: 'none',
  logLevel: 'info',
});
if (watch) {
  await ctx.watch();
} else {
  await ctx.rebuild();
  await ctx.dispose();
}
