# Documentation & Copywriting Principles

`tools/site/copy_test.go` enforces banned words, internal identifiers and EN/ZH heading parity. What follows is judgment.

1. **Audience test:** `README*.md`, `docs/cli*.md`, `CHANGELOG*.md`, `docs/guide/*.md`, and `site/locales/` are for people installing, using, or upgrading Pail. Keep a sentence only if those readers will act on it or notice it.
2. **Exclude developer internals from user-facing files:** Never write doc/website/CI/build/test/refactor changes, commit SHAs, run IDs, verification procedures/dates, measured pixel or timing thresholds, or implementation names.
3. **Changelog entries:** One entry per user-visible desktop or CLI change, staged under `## [Unreleased]`. For fixes, state what went wrong and what happens now.
4. **Concrete, idiomatic voice:** Prefer concrete nouns, numbers, and commands over adjectives; state product limits and user-visible performance facts directly ("AssumeRole is not tested against live AWS", "at most 3 files of 5 MiB each"). A limit describes the product, not how it was verified, so item 2 does not ban it. Write natural idiomatic Chinese, not word-for-word translation, using the glossary in `docs/dev/design-principles.md`.
