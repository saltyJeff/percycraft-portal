# Agent Instructions

I may ask you to do work, or merely discuss ideas and suggestions (in which case, do not make code or file changes).

## Development workflow

- Understand the codebase and task before making changes. If important requirements are unclear, ask before proceeding.
- Do not create branches unless I explicitly ask.
- Commit each requested subtask or phase as a distinct milestone. Use a concise, professional commit message that describes the change. Do not include unrelated changes in a commit.
- Before committing, review the diff and run relevant tests. Report any tests that could not be run and why.
- Never commit logs, generated artifacts, secrets, or unrelated user changes.
- Write test fixtures, fixture generators, and test harness scripts in Python, not PowerShell. They must run on Linux without PowerShell; use portable paths, Python's `subprocess`, and the standard-library `unittest` framework rather than third-party Python test libraries.

## Folder structure

- `docs/*` contains human-written user-facing documentation. Do not modify these files; flag stale documentation instead. They may be used as project context.

## Code quality

- Avoid reasoning traces and unnecessarily long comments in code.
- Use the formatting and linting tools appropriate to the languages changed. For Go, run `gofmt` and relevant Go tests; for Rust, run `cargo fmt` and `cargo clippy` where applicable.
