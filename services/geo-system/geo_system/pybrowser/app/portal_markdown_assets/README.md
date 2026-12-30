# Portal Markdown renderer assets

These unmodified browser distributions come from the versions pinned in
`geo_system/portal-web/package-lock.json`:

- `marked.umd.js`: marked 18.0.4 (`node_modules/marked/lib/marked.umd.js`), MIT.
- `purify.min.js`: DOMPurify 3.4.11 (`node_modules/dompurify/dist/purify.min.js`), distributed here under its Apache-2.0 option.

The accompanying license files are retained for redistribution. Update these
assets together with the portal lockfile and parity tests; never load scripts
from a network URL during publishing.
