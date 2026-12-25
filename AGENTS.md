# Agent guide

- **Read first:** `docs/dev/design-principles.md` before changing desktop UI views, controls or copy; `docs/dev/writing-principles.md` before user docs or changelogs.
- **Environment:** Windows owns source and Git; WSL2 only through `linux-task.ps1 -Mode build`.
- **Git:** Forgejo is canonical; never push to GitHub (`.githooks/pre-push`). Never add AI/agent `Co-Authored-By` trailers or agent authors (`.githooks/commit-msg`); keep human collaborator attribution only; `git config core.hooksPath .githooks`.
- **UI thread:** workers get immutable snapshots, never reactive state. `ui.NewAsync` for view-owned reads; `a.bg`/`a.post` for work that outlives window close to tray.
- **Cloud:** tests use local fixtures only; the one exception is VersityGW bucket `test` under `pail-e2e/` via `PAIL_EXT_*` (clean up after).
- **Judgment:** delete before adding; performance changes need `-benchmem -count=5` before/after plus ablation on deterministic counters; keep API, headless, protocol and real-device verification separate; update EN/ZH twins together; after a release tag, push `master` once to switch `pail.download`.
- **Checks:** `cmd/pail-desktop/arch_test.go`, `design_lint_test.go`, `tools/` tests, `.github/workflows/ci.yml` (`test`, `quality`, `budgets`, `deadcode`) enforce the rest; run them before calling work done.
