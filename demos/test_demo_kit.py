#!/usr/bin/env python3
"""Tests for the demo kit: scripts/demo_kit.py and hooks/demo_embed.py.

Run from the repository root:

    python3 -m unittest discover -s demos -v

Standard library only. The browser-backed assertions skip themselves when no chromium is on PATH;
everything else runs anywhere python3 does.
"""

from __future__ import annotations

import argparse
import copy
import importlib.util
import json
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def _load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


kit = _load("demo_kit", ROOT / "scripts" / "demo_kit.py")
hook = _load("demo_embed", ROOT / "hooks" / "demo_embed.py")

CHROMIUM = shutil.which("chromium") or shutil.which("chromium-browser") \
    or shutil.which("google-chrome") or shutil.which("chrome")

XSS = "</script><script>alert(1)</script>"


def example():
    return copy.deepcopy(kit.EXAMPLE)


class ScenarioValidationTest(unittest.TestCase):
    def test_example_is_valid(self):
        errors, warnings = kit.validate(example())
        self.assertEqual(errors, [])
        self.assertEqual(warnings, [])

    def test_missing_track_is_rejected(self):
        scenario = example()
        del scenario["steps"][1]["track"]
        errors, _ = kit.validate(scenario)
        self.assertTrue(any("missing 'track'" in e for e in errors), errors)

    def test_non_monotonic_t_is_rejected(self):
        scenario = example()
        scenario["steps"][2]["t"] = 0
        errors, _ = kit.validate(scenario)
        self.assertTrue(any("goes backwards" in e for e in errors), errors)

    def test_unknown_kind_is_rejected(self):
        scenario = example()
        scenario["steps"][1]["kind"] = "screenshot"
        errors, _ = kit.validate(scenario)
        self.assertTrue(any("kind must be one of" in e for e in errors), errors)

    def test_unknown_key_is_rejected(self):
        scenario = example()
        scenario["steps"][0]["colour"] = "red"
        scenario["surprise"] = 1
        errors, _ = kit.validate(scenario)
        self.assertTrue(any("unknown key 'colour'" in e for e in errors), errors)
        self.assertTrue(any("unknown top-level key 'surprise'" in e for e in errors), errors)

    def test_terminal_text_must_be_a_verbatim_string(self):
        scenario = example()
        scenario["steps"][2]["text"] = {"en": "x", "zh": "y"}
        errors, _ = kit.validate(scenario)
        self.assertTrue(any("verbatim string" in e for e in errors), errors)

    def test_scenario_without_terminal_output_is_rejected(self):
        scenario = example()
        scenario["steps"] = [s for s in scenario["steps"] if s["track"] != "terminal"]
        errors, _ = kit.validate(scenario)
        self.assertTrue(any("no terminal steps" in e or "no terminal output" in e for e in errors), errors)

    def test_block_step_must_declare_elision(self):
        scenario = example()
        scenario["steps"].append({"t": 30, "track": "terminal", "kind": "block",
                                  "text": "⋯", "elided": False})
        errors, _ = kit.validate(scenario)
        self.assertTrue(any("elided must be true" in e for e in errors), errors)

    def test_assertion_must_exist_in_the_track(self):
        scenario = example()
        scenario["assertions"].append({"id": "nope", "expect": "NOT-IN-THE-DATA",
                                       "track": "terminal"})
        errors, _ = kit.validate(scenario)
        self.assertTrue(any("does not appear" in e for e in errors), errors)

    def test_forbidden_string_in_scenario_text_is_rejected(self):
        for bad in ("192.168.1.10", "evaluser", "byre-eval", "run-cmd", "sudo -u bob",
                    "ask-user", "/opt/data/x", "hermes"):
            scenario = example()
            scenario["steps"][2]["text"] = "connected to " + bad
            errors, _ = kit.validate(scenario)
            self.assertTrue(any("forbidden string" in e for e in errors),
                            "%s was not rejected: %s" % (bad, errors))

    def test_runnable_command_guard(self):
        scenario = example()
        scenario["steps"][1]["text"] = "sudo rm -rf /tmp/demo"
        errors, _ = kit.validate(scenario)
        self.assertTrue(any("privilege escalation" in e for e in errors), errors)

    def test_non_runnable_command_is_not_exported(self):
        scenario = example()
        scenario["steps"].append({"t": 25, "track": "terminal", "kind": "command",
                                  "text": "ssh -i key host"})     # no runnable flag
        script = kit.export_script(scenario)
        self.assertNotIn("ssh -i key host", script)
        self.assertIn("./run.sh up", script)                   # the flagged one is exported

    def test_export_script_shape(self):
        script = kit.export_script(example())
        self.assertTrue(script.startswith("#!/usr/bin/env bash\nset -euo pipefail"))
        self.assertIn("# --- setup ---", script)
        self.assertIn("# --- cleanup ---", script)

    def test_expect_exit_is_guarded(self):
        scenario = example()
        scenario["steps"][1]["expect_exit"] = 3
        script = kit.export_script(scenario)
        self.assertIn("expect exit code: 3", script)
        self.assertIn("set +e", script)


class BuildTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="demo-kit-test-"))
        self.addCleanup(shutil.rmtree, self.tmp, True)

    def build(self, scenario, name="out.html"):
        out = self.tmp / name
        result = kit.build_one(scenario, out)
        return out, result

    def test_build_is_deterministic(self):
        scenario = example()
        first, result_a = self.build(scenario, "a.html")
        second, result_b = self.build(scenario, "b.html")
        self.assertEqual(first.read_bytes(), second.read_bytes())
        self.assertEqual(result_a["html_sha256"], result_b["html_sha256"])

    def test_data_block_is_escaped_and_parses(self):
        scenario = example()
        scenario["steps"][2]["text"] = "plain <output> & more"
        out, _ = self.build(scenario)
        page = out.read_text(encoding="utf-8")
        block = kit.DATA_BLOCK_RE.search(page).group(1)
        self.assertNotIn("<", block)
        self.assertNotIn(">", block)
        self.assertNotIn("&", block)
        data = json.loads(block)
        self.assertEqual(data["steps"][2]["lines"][0]["t"], "plain <output> & more")

    def test_xss_string_never_terminates_the_data_block(self):
        scenario = example()
        scenario["steps"][2]["text"] = XSS
        scenario["steps"][0]["text"] = {"en": XSS, "zh": XSS}
        out, _ = self.build(scenario)
        page = out.read_text(encoding="utf-8")
        block = kit.DATA_BLOCK_RE.search(page).group(1)
        self.assertNotIn("</script", block.lower())
        self.assertNotIn("<script", block.lower())
        self.assertIn("\\u003c/script\\u003e", block)
        self.assertEqual(page.count("</script>"), 2)   # the data block and the runtime, nothing else

    def test_runtime_never_assigns_markup(self):
        out, _ = self.build(example())
        page = out.read_text(encoding="utf-8")
        for needle in ("innerHTML", "outerHTML", "insertAdjacentHTML", "document.write"):
            self.assertNotIn(needle, page)

    def test_build_all_is_atomic(self):
        good = self.tmp / "scenarios"
        good.mkdir()
        (good / "ok.json").write_text(json.dumps(example()), encoding="utf-8")
        (good / "bad.json").write_text(json.dumps({"schema": "nope"}), encoding="utf-8")
        args = argparse.Namespace(directory=str(good), output=str(self.tmp / "out"),
                                  no_scripts=False)
        self.assertEqual(kit.cmd_build_all(args), 2)
        self.assertFalse((self.tmp / "out").exists())

    def test_build_all_skips_the_schema_document(self):
        good = self.tmp / "scenarios3"
        good.mkdir()
        (good / "ok.json").write_text(json.dumps(example()), encoding="utf-8")
        (good / "schema.json").write_text(json.dumps(kit.SCHEMA), encoding="utf-8")
        args = argparse.Namespace(directory=str(good), output=str(self.tmp / "out3"),
                                  no_scripts=False)
        self.assertEqual(kit.cmd_build_all(args), 0)
        self.assertTrue((self.tmp / "out3" / "minimal-example.html").is_file())

    def test_build_all_writes_html_and_script(self):
        good = self.tmp / "scenarios2"
        good.mkdir()
        (good / "ok.json").write_text(json.dumps(example()), encoding="utf-8")
        args = argparse.Namespace(directory=str(good), output=str(self.tmp / "out2"),
                                  no_scripts=False)
        self.assertEqual(kit.cmd_build_all(args), 0)
        self.assertTrue((self.tmp / "out2" / "minimal-example.html").is_file())
        self.assertTrue((self.tmp / "out2" / "minimal-example.agent.sh").is_file())


class VerifyTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="demo-kit-verify-"))
        self.addCleanup(shutil.rmtree, self.tmp, True)

    def verify(self, scenario, page_path):
        args = argparse.Namespace(scenario=None, html=str(page_path), chromium=None,
                                  no_browser=True)
        scenario_path = self.tmp / "scenario.json"
        scenario_path.write_text(json.dumps(scenario), encoding="utf-8")
        args.scenario = str(scenario_path)
        return kit.cmd_verify(args)

    def test_valid_build_verifies(self):
        scenario = example()
        out = self.tmp / "page.html"
        kit.build_one(scenario, out)
        self.assertEqual(self.verify(scenario, out), 0)

    def test_forbidden_string_in_the_page_is_caught(self):
        scenario = example()
        out = self.tmp / "page.html"
        kit.build_one(scenario, out)
        page = out.read_text(encoding="utf-8")
        out.write_text(page.replace("byre · minimal example", "byre · 192.168.0.1"), encoding="utf-8")
        self.assertEqual(self.verify(scenario, out), 1)

    def test_missing_assertion_in_the_page_is_caught(self):
        scenario = example()
        out = self.tmp / "page.html"
        kit.build_one(scenario, out)
        page = out.read_text(encoding="utf-8")
        out.write_text(page.replace("HOSTNAME_MATCH=yes", "HOSTNAME_MATCH=no"), encoding="utf-8")
        self.assertEqual(self.verify(scenario, out), 1)


@unittest.skipUnless(CHROMIUM, "no chromium on PATH")
class BrowserTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="demo-kit-browser-"))
        self.addCleanup(shutil.rmtree, self.tmp, True)

    def test_xss_renders_as_text(self):
        scenario = example()
        scenario["steps"][2]["text"] = XSS
        out = self.tmp / "xss.html"
        kit.build_one(scenario, out)
        page = out.read_text(encoding="utf-8")
        _, total = kit.schedule(scenario)
        probe = kit.run_probe(CHROMIUM, page, "?noplay&t=%d" % total, False, XSS, 300, 8000)
        self.assertNotIn("error", probe, probe)
        self.assertEqual(probe["errors"], [])
        self.assertTrue(probe["marker"], "the injected string should be visible as text")
        self.assertEqual(probe["paneScripts"], 0)

    def test_final_state_and_reduced_motion(self):
        scenario = example()
        out = self.tmp / "page.html"
        kit.build_one(scenario, out)
        page = out.read_text(encoding="utf-8")
        term_total, chat_total, note_total = kit.expected_counts(scenario)
        _, total = kit.schedule(scenario)
        final = kit.run_probe(CHROMIUM, page, "?noplay&t=%d" % total, False, None, 300, 8000)
        self.assertEqual(kit._probe_findings("final", final, term_total, chat_total, note_total), [])
        reduced = kit.run_probe(CHROMIUM, page, "", True, None, 300, 8000)
        self.assertEqual(
            kit._probe_findings("reduced", reduced, term_total, chat_total, note_total), [])


class SchemaFileTest(unittest.TestCase):
    def test_committed_schema_matches_the_engine(self):
        committed = json.loads((ROOT / "demos" / "schema.json").read_text(encoding="utf-8"))
        self.assertEqual(committed, kit.SCHEMA)

    def test_committed_scenario_builds_and_verifies(self):
        path = ROOT / "demos" / "onboarding-lease-proof.json"
        if not path.is_file():
            self.skipTest("scenario not present")
        scenario = json.loads(path.read_text(encoding="utf-8"))
        errors, _ = kit.validate(scenario)
        self.assertEqual(errors, [])
        tmp = Path(tempfile.mkdtemp(prefix="demo-kit-scenario-"))
        self.addCleanup(shutil.rmtree, tmp, True)
        out = tmp / "onboarding.html"
        first = kit.build_one(scenario, out)
        second = kit.build_one(scenario, tmp / "again.html")
        self.assertEqual(first["html_sha256"], second["html_sha256"])
        args = argparse.Namespace(scenario=str(path), html=str(out), chromium=None, no_browser=True)
        self.assertEqual(kit.cmd_verify(args), 0)


class HookTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="demo-embed-"))
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.scenarios = self.tmp / "demos"
        self.build = self.tmp / "docs" / ".generated" / "demos"
        self.scenarios.mkdir(parents=True)
        self.build.mkdir(parents=True)
        (self.scenarios / "demo-one.json").write_text(json.dumps({
            "id": "demo-one",
            "title": {"en": "A demo <one>", "zh": "演示 <一>"},
        }), encoding="utf-8")
        (self.build / "demo-one.agent.sh").write_text(
            "#!/usr/bin/env bash\nset -euo pipefail\n\n./run.sh up\n", encoding="utf-8")
        self._old = (hook.SCENARIO_DIR, hook.BUILD_DIR)
        hook.SCENARIO_DIR, hook.BUILD_DIR = self.scenarios, self.build
        self.addCleanup(self._restore)

    def _restore(self):
        hook.SCENARIO_DIR, hook.BUILD_DIR = self._old

    def test_language_follows_the_source_file(self):
        class File:
            def __init__(self, src_uri):
                self.src_uri = src_uri

        class Page:
            def __init__(self, src_uri, url):
                self.file = File(src_uri)
                self.url = url

        self.assertEqual(hook.page_lang(Page("index.zh.md", "zh/")), "zh")
        self.assertEqual(hook.page_lang(Page("index.md", "")), "en")
        self.assertEqual(hook.root_prefix(Page("index.md", "")), "")
        self.assertEqual(hook.root_prefix(Page("for-agents.zh.md", "zh/for-agents/")), "../../")

    def test_directive_expands_to_iframe_and_script(self):
        out = hook.rewrite("<!-- demo: demo-one -->", "en", "../../")
        self.assertIn('src="../../demos/demo-one.html?lang=en"', out)
        self.assertIn("<details class=\"demo-script\">", out)
        self.assertIn("./run.sh up", out)

    def test_zh_page_gets_zh_query(self):
        out = hook.rewrite("<!-- demo: demo-one -->", "zh", "")
        self.assertIn('src="demos/demo-one.html?lang=zh"', out)
        self.assertIn("运行这些命令", out)

    def test_variants(self):
        script_only = hook.rewrite("<!-- demo: demo-one script-only -->", "en", "")
        self.assertNotIn("<iframe", script_only)
        self.assertIn("<details", script_only)
        replay_only = hook.rewrite("<!-- demo: demo-one replay-only -->", "en", "")
        self.assertIn("<iframe", replay_only)
        self.assertNotIn("<details", replay_only)

    def test_script_text_is_escaped(self):
        (self.build / "demo-one.agent.sh").write_text(
            "#!/usr/bin/env bash\necho '<script>alert(1)</script>' &\n", encoding="utf-8")
        out = hook.rewrite("<!-- demo: demo-one script-only -->", "en", "")
        self.assertNotIn("<script>alert(1)</script>", out)
        self.assertIn("&lt;script&gt;alert(1)&lt;/script&gt;", out)
        self.assertIn("&amp;", out)

    def test_title_is_escaped(self):
        out = hook.rewrite("<!-- demo: demo-one -->", "en", "")
        self.assertIn("A demo &lt;one&gt;", out)

    def test_directive_inside_a_fenced_block_is_left_alone(self):
        markdown = ("Docs:\n\n```markdown\n<!-- demo: demo-one -->\n```\n\n"
                    "~~~\n<!-- demo: demo-one -->\n~~~\n\n<!-- demo: demo-one -->\n")
        out = hook.rewrite(markdown, "en", "")
        self.assertEqual(out.count("<!-- demo: demo-one -->"), 2)
        self.assertEqual(out.count("<iframe"), 1)

    def test_indented_code_block_is_left_alone(self):
        out = hook.rewrite("    <!-- demo: demo-one -->\n", "en", "")
        self.assertIn("    <!-- demo: demo-one -->", out)
        self.assertNotIn("<iframe", out)

    def test_unknown_scenario_fails_the_build(self):
        with self.assertRaises(Exception) as caught:
            hook.rewrite("<!-- demo: no-such-demo -->", "en", "")
        self.assertIn("no-such-demo", str(caught.exception))

    def test_missing_artifact_keeps_the_page_buildable(self):
        (self.build / "demo-one.agent.sh").unlink()
        out = hook.rewrite("<!-- demo: demo-one script-only -->", "en", "")
        self.assertIn("demo-missing", out)

    def test_on_post_build_copies_html_and_scripts(self):
        (self.build / "demo-one.html").write_text("<!doctype html>", encoding="utf-8")
        site = self.tmp / "site"
        hook.on_post_build({"site_dir": str(site)})
        self.assertTrue((site / "demos" / "demo-one.html").is_file())
        self.assertTrue((site / "demos" / "demo-one.agent.sh").is_file())


if __name__ == "__main__":
    unittest.main()
