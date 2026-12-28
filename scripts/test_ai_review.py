"""Unit tests for scripts/ai_review.py (stdlib unittest, no network)."""

from __future__ import annotations

import json
import os
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(__file__))
import ai_review  # noqa: E402


class ExtractAndNormaliseTests(unittest.TestCase):
    def test_extract_fenced_json(self):
        text = 'Here:\n```json\n{"summary":"ok","findings":[]}\n```\nThanks'
        data = ai_review.extract_json_object(text)
        self.assertEqual(data["summary"], "ok")

    def test_extract_plain_json_with_prefix(self):
        data = ai_review.extract_json_object('review: {"summary":"x","findings":[]}')
        self.assertEqual(data["summary"], "x")

    def test_extract_rejects_garbage(self):
        with self.assertRaises(ai_review.AIReviewError):
            ai_review.extract_json_object("not json at all")

    def test_normalise_sorts_and_defaults(self):
        review = ai_review.normalise_review(
            {
                "summary": "s",
                "findings": [
                    {"path": "./b.go", "line": "7", "severity": "HIGH", "message": "m1"},
                    {"path": "a/../a.go", "line": 3, "severity": "weird", "message": "m2"},
                    {"path": "x.go", "line": 1, "message": ""},
                ],
            }
        )
        self.assertEqual(len(review["findings"]), 2)
        self.assertEqual(review["findings"][0]["severity"], "high")
        self.assertEqual(review["findings"][0]["path"], "b.go")
        self.assertEqual(review["findings"][0]["line"], 7)
        self.assertEqual(review["findings"][1]["severity"], "medium")


class DiffLineTests(unittest.TestCase):
    def test_right_side_lines_cover_added_and_context_only(self):
        patch = (
            "@@ -10,4 +10,5 @@ func x() {\n"
            " context\n"
            "-old\n"
            "+added\n"
            " context2\n"
            "+added2\n"
            "@@ -30,2 +31,2 @@\n"
            "-gone\n"
            "+replacement\n"
        )
        lines = ai_review.parse_patch_right_lines(patch)
        self.assertEqual(lines, {10, 11, 12, 13, 31})

    def test_select_files_prioritises_critical_paths_and_skips_generated(self):
        files = [
            {
                "filename": "README.md",
                "patch": "x" * 5000,
                "status": "modified",
                "additions": 1,
            },
            {
                "filename": "internal/ledger/post.go",
                "patch": "@@ -1 +1 @@\n-a\n+b\n",
                "status": "modified",
                "additions": 1,
            },
            {"filename": "go.sum", "patch": "+huge", "status": "modified"},
            {"filename": "docs/big.md", "patch": "y" * 5000, "status": "modified"},
        ]
        selected, omitted = ai_review.select_files(files, 1200)
        names = [f["filename"] for f, _ in selected]
        self.assertEqual(names[0], "internal/ledger/post.go")
        self.assertIn("go.sum", omitted)
        self.assertNotIn("go.sum", names)


class PromptTests(unittest.TestCase):
    def test_prompt_includes_agents_rules_and_diff(self):
        pr = {"number": 4, "title": "Fix race", "body": "body", "user": {"login": "u"}}
        files = [
            {
                "filename": "internal/ledger/post.go",
                "status": "modified",
                "patch": "@@ -1 +1 @@\n-a\n+b\n",
                "additions": 1,
                "deletions": 1,
            }
        ]
        prompt, omitted = ai_review.user_prompt(pr, files, 10000)
        self.assertIn("Pull request #4: Fix race", prompt)
        self.assertIn("internal/ledger/post.go", prompt)
        self.assertIn("@@ -1 +1 @@", prompt)
        self.assertEqual(omitted, [])
        sys_prompt = ai_review.system_prompt("Never mutate the ledger.")
        self.assertIn("Never mutate the ledger.", sys_prompt)
        self.assertIn("Return ONLY one JSON object", sys_prompt)


class MappingTests(unittest.TestCase):
    def test_inline_only_for_valid_new_side_lines(self):
        files = [
            {
                "filename": "internal/payments/service.go",
                "status": "modified",
                "patch": "@@ -10,2 +10,3 @@\n ctx\n-old\n+new\n+new2\n",
                "additions": 2,
                "deletions": 1,
            }
        ]
        review = ai_review.normalise_review(
            {
                "summary": "s",
                "findings": [
                    {"path": "internal/payments/service.go", "line": 11, "severity": "high", "message": "inline"},
                    {"path": "internal/payments/service.go", "line": 999, "severity": "low", "message": "general"},
                ],
            }
        )
        inline, general = ai_review.map_findings(review, files)
        self.assertEqual(len(inline), 1)
        self.assertEqual(inline[0]["line"], 11)
        self.assertEqual(inline[0]["side"], "RIGHT")
        self.assertEqual(len(general), 1)
        self.assertEqual(general[0]["message"], "general")

    def test_renamed_file_maps_previous_name(self):
        files = [
            {
                "filename": "new.go",
                "previous_filename": "old.go",
                "status": "renamed",
                "patch": "@@ -1 +1 @@\n-a\n+b\n",
                "additions": 1,
                "deletions": 1,
            }
        ]
        review = ai_review.normalise_review(
            {
                "summary": "",
                "findings": [{"path": "old.go", "line": 1, "severity": "medium", "message": "m"}],
            }
        )
        inline, general = ai_review.map_findings(review, files)
        self.assertEqual(len(inline), 1)
        self.assertEqual(inline[0]["path"], "new.go")
        self.assertEqual(general, [])


class ThresholdAndBodyTests(unittest.TestCase):
    def test_should_block_thresholds(self):
        findings = [{"severity": "high"}]
        self.assertTrue(ai_review.should_block(findings, "high"))
        self.assertFalse(ai_review.should_block(findings, "critical"))
        self.assertTrue(ai_review.should_block([{"severity": "critical"}], "critical"))
        self.assertFalse(ai_review.should_block(findings, "none"))
        self.assertFalse(ai_review.should_block([{"severity": "low"}], "high"))

    def test_review_body_has_marker_and_findings(self):
        review = {"summary": "Looks good", "findings": [{"severity": "high"}]}
        body = ai_review.format_review_body(
            review,
            [{"severity": "high", "path": "a.go", "line": 2, "message": "bad", "suggestion": "fix"}],
            blocked=True,
            truncated_files=["big.go"],
            run_url="https://example/run",
        )
        self.assertIn(ai_review.MARKER, body)
        self.assertIn("changes requested", body)
        self.assertIn("big.go", body)
        self.assertIn("https://example/run", body)


class ProviderTests(unittest.TestCase):
    def test_resolve_provider_auto_prefers_keys(self):
        provider, model, key, _ = ai_review.resolve_provider(
            {"CLAUDE_CODE_OAUTH_TOKEN": "oauth-x", "OPENAI_API_KEY": "sk-x"}
        )
        self.assertEqual((provider, model, key), ("claude-cli", "sonnet", "oauth-x"))

        provider, model, key, _ = ai_review.resolve_provider({"OPENAI_API_KEY": "sk-x"})
        self.assertEqual((provider, model, key), ("openai", "gpt-4o-mini", "sk-x"))

        provider, _, key, _ = ai_review.resolve_provider({"ANTHROPIC_API_KEY": "sk-a"})
        self.assertEqual((provider, key), ("anthropic", "sk-a"))

    def test_resolve_provider_requires_key(self):
        with self.assertRaises(ai_review.AIReviewError):
            ai_review.resolve_provider({"AI_REVIEW_PROVIDER": "openai"})
        with self.assertRaises(ai_review.AIReviewError):
            ai_review.resolve_provider({})
        with self.assertRaises(ai_review.AIReviewError):
            ai_review.resolve_provider({"AI_REVIEW_PROVIDER": "claude-cli", "CI": "true"})
        with self.assertRaises(ai_review.AIReviewError):
            ai_review.resolve_provider({"AI_REVIEW_PROVIDER": "github-models"})

    def test_call_claude_cli_uses_oauth_and_parses_json(self):
        captured = {}

        def fake_run(args, **kwargs):
            captured["args"] = args
            captured["env"] = kwargs["env"]
            captured["input"] = kwargs["input"]
            result = json.dumps({"type": "result", "subtype": "success", "is_error": False, "result": "ok-json"})
            return mock.Mock(returncode=0, stdout=result, stderr="")

        env = {"CLAUDE_CODE_OAUTH_TOKEN": "oauth-secret"}
        with mock.patch.dict(ai_review.os.environ, env, clear=True), mock.patch.object(
            ai_review.shutil, "which", return_value="/usr/bin/claude"
        ), mock.patch.object(ai_review.subprocess, "run", side_effect=fake_run):
            out = ai_review.call_model(
                "claude-cli", "sonnet", "oauth-secret", "claude-cli", "sys", "user", 1000
            )
        self.assertEqual(out, "ok-json")
        self.assertIn("--tools", captured["args"])
        self.assertEqual(captured["args"][captured["args"].index("--tools") + 1], "")
        self.assertEqual(captured["env"]["CLAUDE_CODE_OAUTH_TOKEN"], "oauth-secret")
        self.assertEqual(captured["input"], "user")

    def test_call_openai_request_and_parse(self):
        captured = {}

        def fake_http(url, headers, payload, **kwargs):
            captured["url"] = url
            captured["headers"] = headers
            captured["payload"] = payload
            return {"choices": [{"message": {"content": '{"summary":"ok","findings":[]}'}}]}

        with mock.patch.object(ai_review, "_http_json", side_effect=fake_http):
            out = ai_review.call_model(
                "openai", "gpt-4o-mini", "key", "https://api.openai.com/v1", "sys", "user", 1000
            )
        self.assertEqual(out, '{"summary":"ok","findings":[]}')
        self.assertEqual(captured["url"], "https://api.openai.com/v1/chat/completions")
        self.assertEqual(captured["headers"]["Authorization"], "Bearer key")
        self.assertEqual(captured["payload"]["model"], "gpt-4o-mini")

    def test_call_anthropic_parses_text_blocks(self):
        def fake_http(url, headers, payload, **kwargs):
            self.assertIn("/v1/messages", url)
            self.assertEqual(headers["x-api-key"], "akey")
            return {"content": [{"type": "text", "text": "hello"}]}

        with mock.patch.object(ai_review, "_http_json", side_effect=fake_http):
            out = ai_review.call_model(
                "anthropic", "claude", "akey", "https://api.anthropic.com", "sys", "user", 1000
            )
        self.assertEqual(out, "hello")


class SkipTests(unittest.TestCase):
    def test_skip_markers(self):
        self.assertTrue(ai_review.should_skip_pr({"title": "Fix [skip ai-review]"}))
        self.assertTrue(
            ai_review.should_skip_pr({"title": "Fix", "labels": [{"name": "skip-ai-review"}]})
        )
        self.assertFalse(ai_review.should_skip_pr({"title": "Fix", "labels": []}))


class RunFlowTests(unittest.TestCase):
    def _env(self) -> dict[str, str]:
        tmp = tempfile.NamedTemporaryFile("w", suffix=".json", delete=False)
        with tmp:
            json.dump({"pull_request": {"number": 42}}, tmp)
        self.addCleanup(os.unlink, tmp.name)
        return {
            "GITHUB_REPOSITORY": "zayyadi/payment",
            "GITHUB_EVENT_PATH": tmp.name,
            "GITHUB_TOKEN": "tok",
            "OPENAI_API_KEY": "sk-test",
        }

    def test_run_posts_review_and_blocks_on_high(self):
        env = self._env()
        fake_github = mock.MagicMock()
        fake_github.pull_request.return_value = {
            "number": 42,
            "title": "Add thing",
            "body": "",
            "draft": False,
            "labels": [],
            "user": {"login": "u"},
            "head": {"sha": "abc123", "ref": "feat", "repo": {"full_name": "zayyadi/payment"}},
            "base": {"ref": "main"},
        }
        fake_github.files.return_value = [
            {
                "filename": "internal/payments/service.go",
                "status": "modified",
                "patch": "@@ -1 +1 @@\n-a\n+b\n",
                "additions": 1,
                "deletions": 1,
            }
        ]
        model_out = json.dumps(
            {
                "summary": "found a bug",
                "findings": [
                    {
                        "path": "internal/payments/service.go",
                        "line": 1,
                        "severity": "high",
                        "category": "money",
                        "message": "double credit",
                        "suggestion": "lock the row",
                    }
                ],
            }
        )
        with mock.patch.object(ai_review, "GitHub", return_value=fake_github), mock.patch.object(
            ai_review, "call_model", return_value=model_out
        ), mock.patch.object(ai_review, "read_agents_md", return_value="rules"):
            rc = ai_review.run(env)
        self.assertEqual(rc, 1)
        fake_github.post_review.assert_called_once()
        args, kwargs = fake_github.post_review.call_args
        self.assertEqual(args[4], "REQUEST_CHANGES")
        self.assertEqual(len(args[5]), 1)
        self.assertEqual(args[5][0]["line"], 1)

    def test_run_draft_skips(self):
        env = self._env()
        fake_github = mock.MagicMock()
        fake_github.pull_request.return_value = {"number": 42, "draft": True}
        with mock.patch.object(ai_review, "GitHub", return_value=fake_github):
            rc = ai_review.run(env)
        self.assertEqual(rc, 0)
        fake_github.post_review.assert_not_called()

    def test_fork_pr_does_not_attempt_to_comment(self):
        env = self._env()
        fake_github = mock.MagicMock()
        fake_github.pull_request.return_value = {
            "number": 42,
            "title": "Fork change",
            "body": "",
            "draft": False,
            "labels": [],
            "user": {"login": "outside"},
            "head": {"sha": "abc", "ref": "fork", "repo": {"full_name": "someone/payment"}},
            "base": {"ref": "main"},
        }
        fake_github.files.return_value = [
            {
                "filename": "README.md",
                "status": "modified",
                "patch": "@@ -1 +1 @@\n-a\n+b\n",
                "additions": 1,
                "deletions": 1,
            }
        ]
        model_out = json.dumps({"summary": "ok", "findings": []})
        with mock.patch.object(ai_review, "GitHub", return_value=fake_github), mock.patch.object(
            ai_review, "call_model", return_value=model_out
        ), mock.patch.object(ai_review, "read_agents_md", return_value="rules"):
            rc = ai_review.run(env)
        self.assertEqual(rc, 0)
        fake_github.post_review.assert_not_called()


if __name__ == "__main__":
    unittest.main()
