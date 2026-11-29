# Vendored Mapleset brand files

The map UI's look comes from the Mapleset brand package
(`shermanhuman/mapleset-brand`, tag **v0.2.0**, commit `28804a8ab936`),
generated there by brandkit. These files are copied byte for byte from that
tag's `export/` folder; don't edit them here, copy a newer tag instead.

| File here | From the brand package |
|---|---|
| `tokens.css` | `export/ui/tokens.css`: the colour roles; night (plum) on `:root`, day under `[data-theme="light"]` |
| `brand.css` | `export/ui/brand.css`: type, spacing, radius |
| `favicon.svg` | `export/favicon/favicon.svg` |
| `mapleset-leaf-butter.svg`, `mapleset-leaf-plum.svg` | `export/lockup/mapleset-leaf-{butter,plum}.svg`: the header's mark, butter on night and plum on day, at 1x |
| `fonts/manrope.css`, `fonts/Manrope-Variable.woff2`, `fonts/OFL.txt` | Manrope, SIL Open Font License 1.1 |
| `fonts/jetbrains-mono-nl.css`, `fonts/JetBrainsMonoNL-*.woff2`, `fonts/OFL-JetBrainsMono.txt` | JetBrains Mono NL, SIL Open Font License 1.1 |

Nothing else from the brand package is copied. The UI doesn't use DaisyUI, so
`tokens.css` is its colour file, as the brand's rules say for such pages.

`lint.json` is cartographer's own config for `brandkit lint` (CI runs it over
`web/*.css` and `web/index.html`): the brand's fonts, no shadows, Lucide icons.
`web/scripts/brand_contract.test.js` checks the JavaScript for raw colours.
Neither guards spacing or radius: brandkit lint accepts raw `padding: 7px` or
`border-radius: 5px`, so keep to `var(--space-*)` and `var(--radius-*)` by
review.

To update: fetch each file above from the new tag, for example
`gh api 'repos/shermanhuman/mapleset-brand/contents/export/ui/tokens.css?ref=<tag>' --jq .content | base64 -d > tokens.css`,
then update the tag and commit here.
