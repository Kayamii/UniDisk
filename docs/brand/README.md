# UniDisk brand assets

![Brand kit preview](kit-preview.png)

| File | Use |
| --- | --- |
| `unidisk-mark-on-light.svg` | Mark on light backgrounds |
| `unidisk-mark-on-dark.svg` | Mark on dark backgrounds |
| `unidisk-mark-adaptive.svg` | Mark that follows the viewer's OS colour scheme |
| `unidisk-mark-mono.svg` | Single-colour mark |
| `unidisk-wordmark-on-light.svg` / `-on-dark.svg` | Mark + "UniDisk" (README header) |
| `../logo.svg` | App icon (dark tile); also `web/public/favicon.svg` |

Colours: body `#09090b` / `#fafafa`, platters `#0891b2` · `#22d3ee` (light)
and `#22d3ee` · `#a5f3fc` (dark). In the web app the mark is drawn by
`web/src/components/Logo.tsx`, which follows the app's own light/dark toggle.
