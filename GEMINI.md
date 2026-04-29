# Agent Instructions
I may ask you to do work, or merely discuss ideas and suggestions with you (in which you should not do any coding/work).

# Development workflow
You should be taking out git branches for each requested subtask/feature, and issue commits as significant milestones are reached. Draft concise commit messages (e.g. `feat/X`, `fix/X`, etc.) Your first commit in each branch should include in its message a professional restatement of your prompt (take out my swearing) and your plan to execute it, and acceptance criteria.

Prior to taking out the new branch, you should make sure that the project builds and tests pass, and that you understand the codebase. If you don't understand the codebase, ask me questions. Don't do anything if there's a problem at this stage and let me know.

# Folder structure
- `docs/*`: human-written user-facing documentation. don't modify these, but let me know if they get stale, and you can rely upon them to complete your tasks.
 

# Code Quality Guidelines
- Make sure logs and artifacts are never committed.
- Do not leave reasoning traces in the code, especially in the form of long comments
- Use cargo fmt and clippy