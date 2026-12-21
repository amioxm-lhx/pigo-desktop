# ADR 0259: English and Simplified Chinese are the only shell locales

- Status: Accepted (supersedes ADR 0182 / ADR 0183 / ADR 0185; amends ADR 0160)
- Date: 2026-12-21
- Decision owners: PI-Desktop desktop/i18n maintainers
- Related: ADR 0009, ADR 0160, ADR 0182, ADR 0183, ADR 0185, D314, D346, D349,
  D422, E2E-091, E2E-067B

## Context

The locale registry from ADR 0160 accumulated eight shipped shell catalogs:
`en`, `zh-CN`, `zh-TW`, `de`, `es`, `fr`, `ko`, and `tr`. Every catalog must
keep the full flattened key set and interpolation variables aligned with
English, every release must translate its highlights into all eight languages,
and the in-app release-notes dialog reads the same set. That maintenance
budget now outweighs the reach of the six non-target catalogs: they were
largely machine-assisted or partial in practice, and a stale translation is a
worse experience than the English fallback.

## Decision

1. Ship exactly two shell catalogs: English (`en`, the source of truth) and
   Simplified Chinese (`zh-CN`). Delete the `zh-TW`, `de`, `es`, `fr`, `ko`,
   and `tr` catalog directories, their changelog translation files, and every
   test/document reference to them.
2. Keep the registry-driven picker from ADR 0160. `supportedLocales` lists
   `en` and `zh-CN`; `resolveLocale` maps every Chinese OS tag (`zh-CN`,
   `zh-TW`, `zh-Hant`, `zh-HK`, `zh-MO`) onto `zh-CN` and every other
   unsupported language onto `en`.
3. `AppSettings.language` becomes `"auto" | "en" | "zh-CN"`. A persisted value
   written by a build that shipped more locales is treated as `auto` (follow
   the OS locale) instead of crashing the language row or being rewritten.
4. The product changelog ships `en` and `zh-CN` only, and the release
   preflight requires exactly those two catalogs.
5. Plugin `PluginLocalizedString` keeps its `en` + `zh-CN` contract with
   English fallback; no plugin manifest change is needed.

## Consequences

- Traditional Chinese, German, Spanish, French, Korean, and Turkish users now
  see English shell chrome. Traditional Chinese OS tags intentionally resolve
  to Simplified Chinese rather than English.
- Catalog parity, interpolation parity, and release-note tests cover two
  locales, so adding a language later remains one catalog file plus one
  registry row.
- Removed locale ids stay readable in older settings files without migration:
  the renderer resolves any unsupported value as Auto.

## Alternatives

- Keep all eight catalogs: the parity and release-translation work grows with
  every key, and the non-target catalogs keep drifting from English.
- Keep Traditional Chinese as a third catalog: it doubles the Chinese copy
  surface while most Traditional Chinese readers accept Simplified Chinese.
- Delete the registry and hard-code two cards: loses the searchable picker and
  makes a future locale addition a renderer change (rejected in ADR 0160).
