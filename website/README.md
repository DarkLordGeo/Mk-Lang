# Mk website

The documentation website for Mk, built with [VitePress](https://vitepress.dev). It needs Node.js 20 or newer.

```sh
npm install
npm run dev          # http://localhost:5173
npm run build        # static site in .vitepress/dist
npm run preview      # serve the build
```

## How it is put together

- `src/` holds the pages written for the site: the home page, the guide, and the landing pages of the examples, reference and development sections.
- The reference, standard library, tools and contributor pages are **generated** from `../doc`, `../CONTRIBUTING.md`, `../CHANGELOG.md` and `../kits/*/README.md` by `.vitepress/sync.ts` each time the site builds, and again in the dev server when a source changes. They are git-ignored: edit the source document, not the generated page.
- Mk code is highlighted with the TextMate grammar of `../editors/vscode`. Each `mk` block's `// verdict:` line is hidden, and a rejected example is labelled with its error codes (`.vitepress/markdown.ts`).
- Facts that change with each release are placeholders on the hand-written pages, filled in at build time by `siteFacts()` in `.vitepress/sync.ts`, so a release needs no page edits for them: `%MK_VERSION%` (`0.9.2`, from the first version heading of `CHANGELOG.md`), `%MK_SERIES%` (`0.9`), and the number of packages in `../Dogfoods` as `%MK_DOGFOODS%` (`21`), `%MK_DOGFOODS_WORD%` (`twenty-one`) and `%MK_DOGFOODS_WORD_CAP%` (`Twenty-one`). They work in prose, code blocks and front matter; an unknown `%MK_...%` name fails the build.

## Checks

```sh
npm run check                           # typecheck, production build, every internal link and anchor
MK=/path/to/mk npm run check:examples   # compile and run every example on the hand-written pages
```

`check:examples` judges each `mk` block with `mk corpus`, as the repository's tests do for `doc/`, then runs each program whose output the page shows and compares the output.

## Deploying

The build is static files. To serve the site from a subpath, set `MK_DOCS_BASE`, for example `MK_DOCS_BASE=/Mk-Lang/ npm run build` for GitHub Pages.
