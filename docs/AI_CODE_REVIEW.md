# AI code review (simple version)

Every pull request gets an automatic AI review before it can be merged.

## What happens on a pull request

1. GitHub runs `.github/workflows/ai-review.yml`.
2. The workflow checks out the **base branch** (the trusted code), not the PR
   branch. It never runs code from the pull request.
3. `scripts/ai_review.py` reads the PR title, description and changed files
   through the GitHub API.
4. It sends the diff, plus the rules from `AGENTS.md`, to an AI model.
5. The model returns a short summary and a list of concrete findings
   (severity, file, line, what is wrong, how to fix it).
6. The script posts them as a GitHub review:
   - inline comments on lines that exist in the diff;
   - everything else in the review body;
   - `REQUEST_CHANGES` and a failed check when there is a **critical** or
     **high** finding (configurable).
7. Findings also appear in the Actions run summary.

It focuses on real defects: money/ledger bugs, race conditions, idempotency
holes, auth and security issues, risky migrations, broken contracts, missing
tests, and PII in logs.

Draft PRs and PRs with `[skip ai-review]` in the title/body or the
`skip-ai-review` label are skipped.

## How to turn it on

### Option A: OpenAI or Anthropic key (best quality)

Add one repository secret:

- `OPENAI_API_KEY` — uses OpenAI chat completions (`gpt-4o-mini` default).
- or `ANTHROPIC_API_KEY` — uses the Anthropic Messages API
  (`claude-sonnet-4-5` default).

Using the GitHub CLI:

```bash
gh secret set OPENAI_API_KEY --repo zayyadi/payment
# or
gh secret set ANTHROPIC_API_KEY --repo zayyadi/payment
```

The workflow picks whichever key exists automatically.

### Option B: GitHub Models (no extra secret)

The workflow requests `models: read` and passes `GITHUB_TOKEN`, so GitHub
Models works without adding a separate API key when your repository/account
has access. If you use Option A, it takes priority in `auto` mode.

### Optional repository variables

Set these under **Settings → Secrets and variables → Actions → Variables**:

| Variable | Values | Default |
|---|---|---|
| `AI_REVIEW_PROVIDER` | `auto`, `openai`, `anthropic`, `github-models` | `auto` |
| `AI_REVIEW_MODEL` | model name, e.g. `gpt-4o-mini` or `claude-sonnet-4-5` | provider default |
| `AI_REVIEW_FAIL_ON` | `critical`, `high`, `medium`, `low`, `none` | `high` |

`AI_REVIEW_FAIL_ON` controls when the check fails and asks for changes. For
example, `high` means critical and high findings fail the check; `none` means
never fail the workflow (findings are still posted).

## Make it required before merging

The job is named `ai-review`, so the check appears as **ai-review**.

To block merges until it passes:

1. Open **Settings → Branches** (or **Rules → Rulesets**) for `main`.
2. Require status checks before merging.
3. Select **ai-review** (and the CI checks you want: `build, vet, test`,
   `integration tests (testcontainers)`, etc.).

Even with AI review required, a human must still approve changes to critical
paths (AGENTS.md §6). The AI review does not approve or merge anything.

## Security notes

- The workflow uses `pull_request_target` so it can comment on PRs (including
  fork PRs) even when the PR changes workflow files.
- It checks out **only the base revision** and runs the script from there.
  No PR code is checked out, built, or executed.
- Only the diff and `AGENTS.md` are sent to the model. No repository secrets
  are sent to the model.
- The GitHub token only has `contents: read`, `pull-requests: write`, and
  `models: read`.
- The script never auto-merges and never approves a PR.

## Run the script tests locally

```bash
python3 -m unittest discover -s scripts -p 'test_*.py'
```

CI also runs these tests in the `build, vet, test` job.

## Troubleshooting

- **Check fails with “no OpenAI/Anthropic key”**: add a secret or set
  `AI_REVIEW_PROVIDER=github-models`.
- **Model/API error**: rerun the workflow; the job fails loudly instead of
  silently skipping the review.
- **Too many files**: the script reviews the most important files first
  (critical paths and Go code) and lists truncated files in the review body.
  Raise `AI_REVIEW_MAX_DIFF_CHARS` (default 120000) if needed.

This is an extra safety net, not a replacement for tests, CI, or human review.
