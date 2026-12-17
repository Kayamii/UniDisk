# UniDisk brand

| File | Use |
|---|---|
| `unidisk-mark-on-light.svg` / `-on-dark.svg` | Full-colour mark for light / dark backgrounds |
| `unidisk-mark-adaptive.svg` | Same mark, switches with OS light/dark (`prefers-color-scheme`) |
| `unidisk-mark-mono.svg` | One colour, inherits `currentColor` |
| `unidisk-icon.svg` | App icon tile (dark rounded square) |
| `unidisk-wordmark-on-light.svg` / `-on-dark.svg` / `-mono.svg` | Mark + "UniDisk" (text outlined, Inter Display SemiBold) |
| `unidisk-social.svg` | GitHub social preview, 1280×640 |
| `png/` | Raster exports of all of the above |

**Colours**

| | Light bg | Dark bg |
|---|---|---|
| Body | `#09090b` | `#fafafa` |
| Lower lid | `#0891b2` (cyan-600) | `#22d3ee` (cyan-400) |
| Upper lid | `#22d3ee` (cyan-400) | `#a5f3fc` (cyan-200) |
| Tile bg | — | `#09090b` |

Clear space: keep at least ¼ of the mark's width empty around it. Min size: 16px.

![Brand kit preview](kit-preview.png)

In the web app the mark is `web/src/components/Logo.tsx`: one colour (`currentColor`) by default, as on the app tiles; `brand` gives the full-colour version, which follows the app's own `.light` theme class.
