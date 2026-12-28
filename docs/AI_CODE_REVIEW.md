# AI code review (simple version)

Every pull request gets an automatic AI review before it can be merged.

## What happens on a pull request

1. GitHub runs `.github/workflows/ai-review.yml` on a pull request.
2. `scripts/ai_review.py` reads the PR title, description and changed files
   through the GitHub API. It does not build or run the application; normal
   CI does that separately.
3. It sends the diff, plus the rules from `AGENTS.md`, to an AI model.
4. The model returns a short summary and a list of concrete findings
   (severity, file, line, what is wrong, how to fix it).
5. The script posts them as a GitHub review:
   - inline comments on lines that exist in the diff;
   - everything else in the review body;
   - `REQUEST_CHANGES` and a failed check when there is a **critical** or
     **high** finding (configurable).
6. Findings also appear in the Actions run summary. Fork PRs get no secrets,
   so the check skips them with a warning.

It focuses on real defects: money/ledger bugs, race conditions, idempotency
holes, auth and security issues, risky migrations, broken contracts, missing
tests, and PII in logs.

Draft PRs and PRs with `[skip ai-review]` in the title/body or the
`skip-ai-review` label are skipped.

## How to turn it on

### Claude login / subscription (no API key needed)

If you use Claude Code with your Claude login (Pro, Max, Team or Enterprise):

1. In a terminal on your computer, generate a long-lived login token:

   ```bash
   claude setup-token
   ```

2. Add it as a repository secret:

   ```bash
   gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo zayyadi/payment
   # paste the token when prompted
   ```

The workflow automatically sees `CLAUDE_CODE_OAUTH_TOKEN`, installs the
Claude Code CLI, and runs the review with your Claude subscription. It runs
Claude with no tools (`--tools ""`), only the diff and `AGENTS.md`, so it only
reviews and never edits code.

### Or an API key (optional)

- `OPENAI_API_KEY` — uses OpenAI chat completions (`gpt-4o-mini` default).
- or `ANTHROPIC_API_KEY` — uses the Anthropic Messages API
  (`claude-sonnet-4-5` default).

```bash
gh secret set OPENAI_API_KEY --repo zayyadi/payment
# or
gh secret set ANTHROPIC_API_KEY --repo zayyadi/payment
```

The workflow prefers `CLAUDE_CODE_OAUTH_TOKEN` when several secrets exist.
Without any credential, the `ai-review` check is skipped with a warning.
(GitHub Models was retired on 30 July 2026 and is not used.)

### Optional repository variables

Set these under **Settings → Secrets and variables → Actions → Variables**:

| Variable | Values | Default |
|---|---|---|
| `AI_REVIEW_PROVIDER` | `auto`, `claude-cli`, `openai`, `anthropic` | `auto` |
| `AI_REVIEW_MODEL` | model name or alias, e.g. `sonnet`, `haiku`, `gpt-4o-mini` | `sonnet` for Claude CLI, `gpt-4o-mini` for OpenAI |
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

- The workflow uses the standard `pull_request` event (not the riskier
  `pull_request_target`, which public repositories block by default).
- Same-repo PRs get the write token and repository secrets. Fork PRs
  automatically get a read-only token and no secrets, so the check skips them
  with a warning (the script also refuses to comment on fork PRs if run).
- The workflow runs `scripts/ai_review.py` to read the diff via the GitHub
  API; it does not build or execute the application. In Claude CLI mode the
  CLI is started with no built-in tools (`--tools ""`) and settings disabled.
- Only the diff and `AGENTS.md` are sent to the model. No repository secrets
  are sent to the model. Prompt-injection text in the PR is treated as data.
- The GitHub token only has `contents: read` and `pull-requests: write`.
- The script never auto-merges and never approves a PR.
- Keep workflow files and branch protections under trusted maintainer control
  (normal GitHub practice for any CI workflow).

## Run the script tests locally

```bash
python3 -m unittest discover -s scripts -p 'test_*.py'
```

CI also runs these tests in the `build, vet, test` job.

## Troubleshooting

- **Check skipped with a warning**: run `claude setup-token` and add the
  result as `CLAUDE_CODE_OAUTH_TOKEN` (or add `OPENAI_API_KEY` /
  `ANTHROPIC_API_KEY`).
- **Model/API error**: rerun the workflow; the job fails loudly instead of
  silently skipping the review.
- **Too many files**: the script reviews the most important files first
  (critical paths and Go code) and lists truncated files in the review body.
  Raise `AI_REVIEW_MAX_DIFF_CHARS` (default 120000) if needed.

This is an extra safety net, not a replacement for tests, CI, or human review.
