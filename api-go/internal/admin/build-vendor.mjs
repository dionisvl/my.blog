// Copies the minified Oat, jQuery, DataTables and Jodit files the admin pages load into assets/vendor.
// copyFile rejects when a path is missing, so the build fails instead of leaving a fabricated file.
import { copyFile, mkdir } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const modules = join(here, 'node_modules');
const target = join(here, 'assets', 'vendor');

const files = [
  ['@knadh/oat/oat.min.css', 'oat.min.css'],
  ['@knadh/oat/oat.min.js', 'oat.min.js'],
  ['@knadh/oat/LICENSE', 'oat.LICENSE'],
  ['jquery/dist/jquery.min.js', 'jquery.min.js'],
  ['datatables.net/js/dataTables.min.js', 'datatables.net.min.js'],
  ['datatables.net-dt/js/dataTables.dataTables.min.js', 'dataTables.dataTables.min.js'],
  ['datatables.net-dt/css/dataTables.dataTables.min.css', 'dataTables.dataTables.min.css'],
  // English-only build of the legacy body editor.
  ['jodit/es2021.en/jodit.min.js', 'jodit.min.js'],
  ['jodit/es2021.en/jodit.min.css', 'jodit.min.css'],
  ['jodit/LICENSE.txt', 'jodit.LICENSE'],
];

await mkdir(target, { recursive: true });
for (const [from, to] of files) {
  await copyFile(join(modules, from), join(target, to));
}
console.log(`copied ${files.length} files to ${target}`);