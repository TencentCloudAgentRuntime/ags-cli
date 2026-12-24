#!/usr/bin/env python3
"""Exercise CI routing, gates and shard completeness without cloud credentials."""
import json
import os
from fnmatch import fnmatchcase
from pathlib import Path
import re
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parent.parent
WORKFLOW = (ROOT / ".github/workflows/ci.yml").read_text()
GATE = WORKFLOW.split("      - name: Verify all required CI jobs succeeded\n", 1)[1]
GATE = GATE.split("        run: |\n", 1)[1]
GATE = "\n".join(line[10:] for line in GATE.splitlines() if line.startswith("          "))
# Ruby and Node are preinstalled on the Ubuntu runner; no test dependencies need downloading.
CONFIG = json.loads(subprocess.check_output(
    ["ruby", "-ryaml", "-rjson", "-e", "puts JSON.generate(YAML.load(STDIN.read))"],
    input=WORKFLOW, text=True))
# Psych uses YAML 1.1, where the unquoted `on` key is a boolean.
TRIGGERS = CONFIG.get("on", CONFIG.get("true"))
OFFLINE_UPDATE_TEST = "go test -v -race -count=1 -tags=agr_update_test -run '^TestUpdateOffline$' ./tests/root"


def evaluate(expression, github, steps=None, matrix=None):
    expression = expression.removeprefix("${{").removesuffix("}}")
    script = ('const [expression, github, steps, matrix] = JSON.parse(process.argv[1]);'
              'console.log(JSON.stringify(Function("github", "steps", "matrix", "return (" + expression + ");")(github, steps, matrix)));')
    return json.loads(subprocess.check_output(
        ["node", "-e", script, json.dumps([expression, github, steps or {}, matrix or {}])], text=True))


def context(event="pull_request", ref="refs/pull/164/merge", changed_files=2, run_id=1):
    return dict(workflow="CI", event_name=event, ref=ref,
                ref_type="tag" if ref.startswith("refs/tags/") else "branch",
                ref_name=ref.split("/", 2)[-1], run_id=run_id,
                event=dict(pull_request=dict(number=164, changed_files=changed_files))
                if event == "pull_request" else dict(pull_request={}))


class CIRoutingTest(unittest.TestCase):
    def test_only_one_automatic_ci_per_pr_update(self):
        push = TRIGGERS["push"] or {}
        for ref, expected in [("refs/heads/codex/ci-speedup", False),
                              ("refs/heads/feature/example", False),
                              ("refs/heads/main", True), ("refs/heads/master", True),
                              ("refs/tags/v0.7.1", True), ("refs/tags/test/nested", True)]:
            with self.subTest(ref=ref):
                kind = "tags" if ref.startswith("refs/tags/") else "branches"
                patterns = push.get(kind, [] if "branches" in push or "tags" in push else ["**"])
                self.assertEqual(any(fnmatchcase(ref.split("/", 2)[-1], p) for p in patterns), expected)
        self.assertIn("synchronize", TRIGGERS["pull_request"]["types"])
        self.assertIn("workflow_dispatch", TRIGGERS)

    def test_large_pr_cannot_skip_required_tests(self):
        changes = CONFIG["jobs"]["changes"]
        filter_step = next(step for step in changes["steps"] if step.get("id") == "filter")
        docs_only = dict(filter=dict(outputs=dict(code="false", changelog="false", skills="false")))
        for count in (2999, 3000, 3001):
            with self.subTest(changed_files=count):
                github = context(changed_files=count)
                # The filter is skipped at the cap, so it has no outputs.
                run_ci = evaluate(changes["outputs"]["ci"], github, docs_only if count < 3000 else {})
                self.assertEqual(run_ci, count >= 3000)
                self.assertEqual(evaluate(filter_step.get("if", "true"), github), count < 3000)
                needs = dict(changes=dict(result="success"), test=dict(result="skipped"))
                result = subprocess.run(["bash", "-euo", "pipefail", "-c", GATE], capture_output=True,
                                        env=dict(os.environ, RUN_CI=str(run_ci).lower(), NEEDS=json.dumps(needs)))
                self.assertEqual(result.returncode == 0, count < 3000)

    def test_small_pr_preserves_code_changelog_and_docs_routing(self):
        for code, changelog, skills, expected in [("false", "false", "false", False),
                                                  ("true", "false", "false", True),
                                                  ("false", "true", "false", True),
                                                  ("false", "false", "true", True)]:
            with self.subTest(code=code, changelog=changelog, skills=skills):
                steps = dict(filter=dict(outputs=dict(code=code, changelog=changelog, skills=skills)))
                self.assertEqual(evaluate(CONFIG["jobs"]["changes"]["outputs"]["ci"], context(), steps), expected)

        filter_step = next(step for step in CONFIG["jobs"]["changes"]["steps"] if step.get("id") == "filter")
        self.assertEqual(filter_step["with"]["predicate-quantifier"], "every")
        filters = json.loads(subprocess.check_output(
            ["ruby", "-ryaml", "-rjson", "-e", "puts JSON.generate(YAML.load(STDIN.read))"],
            input=filter_step["with"]["filters"], text=True))
        self.assertEqual(filters, {
            "code": ["**", "!**/*.md", "!docs/**", "!man/**"],
            "changelog": ["CHANGELOG*.md"],
            "skills": ["skills/**"],
        })

    def test_main_tag_and_manual_runs_always_validate(self):
        changes = CONFIG["jobs"]["changes"]
        self.assertFalse(any(step.get("uses", "").startswith("actions/checkout@") for step in changes["steps"]))
        filter_step = next(step for step in changes["steps"] if step.get("id") == "filter")
        for event, ref in [("push", "refs/heads/main"), ("push", "refs/heads/master"),
                           ("push", "refs/tags/v0.7.1"), ("workflow_dispatch", "refs/heads/feature/example")]:
            with self.subTest(event=event, ref=ref):
                github = context(event, ref)
                self.assertTrue(evaluate(changes["outputs"]["ci"], github))
                self.assertFalse(evaluate(filter_step["if"], github))

    def test_pull_request_triggers_keep_title_and_base_revalidation(self):
        types = TRIGGERS["pull_request"]["types"]
        for expected in ("opened", "edited", "synchronize", "reopened"):
            self.assertIn(expected, types)

    def test_test_cache_profiles_are_explicit_and_distinct(self):
        job = CONFIG["jobs"]["test"]
        setup = next(step for step in job["steps"] if step.get("uses", "").startswith("actions/setup-go@"))
        cache_inputs = setup["with"]["cache-dependency-path"].splitlines()
        self.assertIn("build/.ci-cache-profile", cache_inputs)
        self.assertFalse(any("_test.go" in path for path in cache_inputs))
        select_profile = next(step for step in job["steps"] if step.get("name") == "Select test cache profile")
        self.assertLess(job["steps"].index(select_profile), job["steps"].index(setup))
        axes = job["strategy"]["matrix"]
        profiles = set()
        with tempfile.TemporaryDirectory() as directory:
            for shard in axes["shard"]:
                matrix = dict(shard=shard)
                profile = re.sub(r"\$\{\{(.*?)\}\}",
                                 lambda m: str(evaluate(m[1], context(), matrix=matrix)), job["env"]["CACHE_PROFILE"])
                result = subprocess.run(["bash", "-euo", "pipefail", "-c", select_profile["run"]],
                                        cwd=directory, env=dict(os.environ, CACHE_PROFILE=profile), capture_output=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                content = (Path(directory) / "build/.ci-cache-profile").read_text()
                self.assertEqual(content, profile + "\n")
                profiles.add(content)
        self.assertEqual(len(profiles), len(axes["shard"]))

    def test_offline_update_runs_on_linux_unit_shard(self):
        steps = CONFIG["jobs"]["test"]["steps"]
        checks = [step for step in steps if "TestUpdateOffline" in step.get("run", "")]
        self.assertEqual(len(checks), 1)
        self.assertEqual(checks[0]["run"].strip(), OFFLINE_UPDATE_TEST)
        self.assertEqual(checks[0]["if"], "matrix.shard == 'unit'")

    def test_single_binary_jobs(self):
        jobs = CONFIG["jobs"]
        self.assertNotRegex(WORKFLOW, r"-tags[= ]preview|matrix\.channel")
        self.assertEqual(jobs["test"]["strategy"]["matrix"], {"os": ["ubuntu-latest"], "shard": ["unit", "scenarios"]})
        for name in ("test", "generator-gate", "release-ready"):
            self.assertNotIn("GOFLAGS", jobs[name].get("env", {}))
        self.assertNotIn("strategy", jobs["generator-gate"])
        coverage = next(step for step in jobs["generator-gate"]["steps"] if "apipatch coverage" in step.get("run", ""))
        self.assertNotIn("if", coverage)
        for job in ("archive-compatibility", "macos"):
            runs = "\n".join(step.get("run", "") for step in jobs[job]["steps"])
            self.assertEqual(runs.count("go test -v -race ./cmd/internal/patch-e2e"), 1)
        macos_runs = [step.get("run", "").strip() for step in jobs["macos"]["steps"]]
        for shard in ("unit", "scenarios"):
            self.assertEqual(macos_runs.count(f"bash scripts/ci-tests.sh {shard}"), 1)
        release = jobs["release-ready"]
        self.assertEqual(release["strategy"]["matrix"], {"platform": ["linux", "darwin", "windows"]})
        smoke = next(step for step in release["steps"] if step.get("name") == "agr version smoke test")
        self.assertEqual(smoke["if"], "matrix.platform == 'linux'")
        for prefix, channel, schema in [("", "stable", "instance.create"), ("AGR_UNSTABLE_PREVIEW=1 ", "preview", "harness.create")]:
            binary = prefix + "./build/agr-linux-amd64 "
            self.assertIn(f"""{binary}version -o json | grep -q '"Channel":"{channel}"'""", smoke["run"])
            self.assertIn(f"""{binary}schema {schema} -o json | grep -q '"Name":"{schema}"'""", smoke["run"])

    def test_main_commits_have_independent_non_cancelling_groups(self):
        for ref in ("refs/heads/main", "refs/heads/master"):
            groups = []
            for run_id in (1, 2):
                github = context("push", ref, run_id=run_id)
                self.assertFalse(evaluate(CONFIG["concurrency"]["cancel-in-progress"], github))
                groups.append(re.sub(r"\$\{\{(.*?)\}\}",
                                     lambda m: str(evaluate(m[1], github)), CONFIG["concurrency"]["group"]))
            self.assertNotEqual(*groups)

    def test_new_pr_run_cancels_older_run_of_the_same_pr(self):
        groups = []
        for run_id in (1, 2):
            github = context(run_id=run_id)
            self.assertTrue(evaluate(CONFIG["concurrency"]["cancel-in-progress"], github))
            groups.append(re.sub(r"\$\{\{(.*?)\}\}",
                                 lambda m: str(evaluate(m[1], github)), CONFIG["concurrency"]["group"]))
        self.assertEqual(*groups)


class MacOSRunnerTest(unittest.TestCase):
    def steps(self, job):
        return CONFIG["jobs"][job]["steps"]

    def step(self, job, name):
        return next(step for step in self.steps(job) if step.get("name") == name)

    @staticmethod
    def _contains_macos(value):
        if isinstance(value, str):
            return value.lower().startswith("macos")
        if isinstance(value, list):
            return any(MacOSRunnerTest._contains_macos(item) for item in value)
        if isinstance(value, dict):
            return any(MacOSRunnerTest._contains_macos(item) for item in value.values())
        return False

    def test_exactly_one_macos_runner(self):
        macos_jobs = [name for name, job in CONFIG["jobs"].items() if self._contains_macos(job.get("runs-on"))]
        # macOS is expensive and slow: one consolidated job, never a matrix.
        self.assertEqual(macos_jobs, ["macos"])
        self.assertNotIn("strategy", CONFIG["jobs"]["macos"])
        # No job may smuggle extra macOS runners via matrix axes or matrix.include.
        for name, job in CONFIG["jobs"].items():
            matrix = job.get("strategy", {}).get("matrix") or {}
            self.assertFalse(self._contains_macos(matrix), f"{name} matrix expands macOS runners: {matrix}")

    def test_linux_jobs_stay_on_linux(self):
        self.assertEqual(CONFIG["jobs"]["test"]["strategy"]["matrix"]["os"], ["ubuntu-latest"])
        self.assertEqual(CONFIG["jobs"]["archive-compatibility"]["runs-on"], "ubuntu-latest")
        self.assertNotIn("strategy", CONFIG["jobs"]["archive-compatibility"])

    def test_macos_job_is_required_by_the_gate(self):
        self.assertIn("macos", CONFIG["jobs"]["ci-gate"]["needs"])

    def test_macos_job_runs_independent_checks_after_shard_failures(self):
        job = CONFIG["jobs"]["macos"]
        self.assertEqual(job["needs"], "changes")
        self.assertEqual(job["if"], "needs.changes.outputs.ci == 'true'")

        continue_after_go = "${{ !cancelled() && steps.setup-go.outcome == 'success' }}"
        continue_after_checkout = "${{ !cancelled() && steps.checkout.outcome == 'success' }}"
        cases = [
            ("Run macOS unit tests", "bash scripts/ci-tests.sh unit", continue_after_go),
            ("Run macOS scenario tests", "bash scripts/ci-tests.sh scenarios", continue_after_go),
            ("Test offline update checks", OFFLINE_UPDATE_TEST, continue_after_go),
            ("Test one-line installer", "sh scripts/test-install.sh", continue_after_checkout),
        ]
        for name, command, expected_if in cases:
            step = self.step("macos", name)
            self.assertEqual(step.get("if"), expected_if, name)
            self.assertEqual(step["run"].strip(), command, name)
            self.assertNotIn("GOFLAGS", step.get("env", {}), name)

    def test_macos_job_still_runs_the_go_126_archive_check(self):
        steps = self.steps("macos")
        names = [step.get("name") for step in steps]
        setup_idx = names.index("Set up Go 1.26 for archive compatibility")
        archive_idx = names.index("Test archived runner with Go 1.26")
        self.assertLess(setup_idx, archive_idx)

        setup = steps[setup_idx]
        self.assertEqual(setup.get("id"), "setup-go-126")
        self.assertEqual(setup.get("if"), "${{ !cancelled() && steps.checkout.outcome == 'success' }}")
        self.assertEqual(setup["with"]["go-version"], "1.26.x")
        self.assertIs(setup["with"]["cache"], False)

        continue_after_126 = "${{ !cancelled() && steps.setup-go-126.outcome == 'success' }}"
        archive = steps[archive_idx]
        self.assertEqual(archive.get("if"), continue_after_126)
        self.assertEqual(archive["run"].strip(), "go test -v -race ./cmd/internal/patch-e2e -count=1")
        self.assertNotIn("GOFLAGS", archive.get("env", {}))

    def test_macos_suite_runs_in_required_order(self):
        steps = self.steps("macos")
        checkout_idx = next(i for i, step in enumerate(steps) if step.get("uses", "").startswith("actions/checkout@"))
        self.assertEqual(steps[checkout_idx].get("id"), "checkout")
        names = [step.get("name") for step in steps]
        profile_idx = names.index("Select test cache profile")
        setup_go_idx = names.index("Set up Go")
        self.assertEqual(steps[setup_go_idx].get("id"), "setup-go")
        ordered = [
            checkout_idx,
            profile_idx,
            setup_go_idx,
            names.index("Run macOS unit tests"),
            names.index("Run macOS scenario tests"),
            names.index("Test offline update checks"),
            names.index("Test one-line installer"),
            names.index("Set up Go 1.26 for archive compatibility"),
            names.index("Test archived runner with Go 1.26"),
        ]
        self.assertEqual(ordered, sorted(ordered))
        self.assertEqual(len(set(ordered)), len(ordered))
        self.assertIn("build/.ci-cache-profile",
                      steps[setup_go_idx]["with"]["cache-dependency-path"])


class CIGateTest(unittest.TestCase):
    def test_gate_fails_closed(self):
        cases = [
            ("true", "success", "success", True),
            ("false", "success", "skipped", True),
            ("true", "success", "skipped", False),
            ("true", "success", "failure", False),
            ("true", "success", "cancelled", False),
            ("false", "failure", "skipped", False),
            ("false", "cancelled", "skipped", False),
            ("false", "success", "failure", False),
            ("", "success", "skipped", False),
        ]
        for run_ci, changes, test, success in cases:
            with self.subTest(run_ci=run_ci, changes=changes, test=test):
                needs = dict(changes=dict(result=changes), test=dict(result=test))
                env = dict(os.environ, RUN_CI=run_ci, NEEDS=json.dumps(needs))
                result = subprocess.run(["bash", "-euo", "pipefail", "-c", GATE],
                                        env=env, capture_output=True)
                self.assertEqual(result.returncode == 0, success)


class ShardTest(unittest.TestCase):
    def run_shard(self, directory, shard, list_status=0):
        root = Path(directory)
        go = root / "go"
        go.write_text('#!/usr/bin/env python3\n'
                      'import json, os, sys\n'
                      'if sys.argv[1] == "list":\n'
                      '    print(os.environ["PACKAGES"])\n'
                      '    sys.exit(int(os.environ["LIST_STATUS"]))\n'
                      'with open(os.environ["CALLS"], "a") as output:\n'
                      '    output.write(json.dumps(sys.argv[1:]) + "\\n")\n')
        go.chmod(0o755)
        calls = root / "calls"
        calls.unlink(missing_ok=True)
        # Include a future package: additions must not silently escape both shards.
        packages = ["example/cmd/agr", "example/internal/cli", "example/internal/commands",
                    "example/internal/commands/new/command", "example/internal/patchscenarios",
                    "example/tests/channels", "example/tests/integ", "example/new/package"]
        env = dict(os.environ, PATH=str(root) + os.pathsep + os.environ["PATH"],
                   PACKAGES="\n".join(packages), CALLS=str(calls), LIST_STATUS=str(list_status))
        result = subprocess.run(["bash", str(ROOT / "scripts/ci-tests.sh"), shard],
                                env=env, capture_output=True)
        return result, [json.loads(line) for line in calls.read_text().splitlines()] if calls.exists() else [], packages

    def test_shards_cover_every_package_exactly_once(self):
        selected = []
        with tempfile.TemporaryDirectory() as directory:
            for shard in ("unit", "scenarios"):
                result, calls, packages = self.run_shard(directory, shard)
                self.assertEqual(result.returncode, 0, result.stderr)
                for call in calls:
                    self.assertEqual(call[0], "test")
                    self.assertIn("-race", call)
                    self.assertIn("-count=1", call)
                    self.assertTrue(any(arg.startswith("-coverprofile=") for arg in call))
                    selected.extend("example/tests/integ" if arg == "./tests/integ/" else arg
                                    for arg in call if arg.startswith(("example/", "./tests/integ/")))
                    if "./tests/integ/" in call:
                        self.assertIn("-timeout", call)
                        self.assertEqual(call[call.index("-timeout") + 1], "30s")
        self.assertCountEqual(selected, packages)

    def test_invalid_shard_and_failed_discovery_do_not_run_tests(self):
        with tempfile.TemporaryDirectory() as directory:
            for shard, status in (("typo", 0), ("unit", 1)):
                result, calls, _ = self.run_shard(directory, shard, status)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(calls, [])


if __name__ == "__main__":
    unittest.main()
