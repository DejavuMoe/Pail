# Documentation & Copywriting Principles

1. **Audience test:** `README*.md`, `docs/cli*.md`, `CHANGELOG*.md`, `docs/guide/*.md`, and `site/locales/` are for people installing, using, or upgrading Pail. Keep a sentence only if those readers will act on it or notice it.
2. **Exclude developer internals from user-facing files:** Never write doc/website/CI/build/test/refactor changes, internal identifiers (package/function/test/CI names), commit SHAs, run IDs, verification procedures/dates, thresholds, or pixel/timing numbers.
3. **Changelog entries:** Record one entry per user-visible desktop or CLI change. For fixes, state what went wrong and what happens now. Stage entries under `## [Unreleased]` during development; update English and Chinese files in the same commit with identical heading structure and order.
4. **Tone and Chinese style:** Prefer concrete nouns, numbers, and commands over adjectives; state product limits directly ("AssumeRole is not tested against live AWS"). Write natural idiomatic Chinese rather than literal word-for-word translation, using the UI glossary terms.
