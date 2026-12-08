"""Replay ft-zqi, or reuse its five questions with --compare BASE CANDIDATE."""

import argparse
import io
import json
import re
import shutil
import subprocess
import tarfile
import tempfile
from pathlib import Path


REPO = Path(__file__).resolve().parents[1]
BEFORE = "feaac67efa23f24c811f7133cb4cc1d38b2fe934"
AFTER = "0fc9869266f00f2e46ade72dd2bacba29a08e713"
AT = "2026-11-23T12:00:00Z"
GUIDE = "/guides/migrating-okf"
MOVED = "/guides/bundle-upgrades"
RECOVERY = "How do I recover if an upgrade is interrupted?"

# Check the delivered text from the designated source. Keep each set of clues
# together in one paragraph so unrelated sections cannot satisfy a question.
QUESTIONS = [
    ("How do I preview a migration?", GUIDE, (r"^factile migrate \S+ --json\b",)),
    ("Which older formats can I upgrade?", GUIDE, (r"\b0\.1\b", r"\b0\.2\b", r"\bunversioned\b")),
    (RECOVERY, GUIDE, (r"(?:fix|correct) the (?:reported\s+problem|error)",
                       r"preview the current bytes|fresh plan from the current files", r"\bretry\b|\brerun\b")),
    ("How do I keep old links when I move a document?", "/guides/editing-documents",
     (r"--keep-old", r"both the preview and apply")),
    ("How do I list documents that need review?", "/reference/commands", (r"factile review list\b",)),
]


def factile(binary, *args, allow_missing_concept=False):
    command = [binary, *args, "--json"]
    result = subprocess.run(command, capture_output=True, text=True)
    if result.returncode:
        if allow_missing_concept and result.returncode == 4:
            if json.loads(result.stderr).get("error", {}).get("code") == "concept_not_found":
                return {}
        raise RuntimeError(f"{command} failed ({result.returncode}): {result.stderr or result.stdout}")
    return json.loads(result.stdout)


def snapshot(revision, directory):
    commit = subprocess.check_output(["git", "rev-parse", "--verify", "--end-of-options",
                                      f"{revision}^{{commit}}"], cwd=REPO, text=True).strip()
    archive = subprocess.check_output(["git", "archive", commit, "docs", "factile.toml"], cwd=REPO)
    with tarfile.open(fileobj=io.BytesIO(archive)) as tree:
        tree.extractall(directory, filter="data")


def evaluate(binary, directory, label):
    selector = ["--okf-bundle", directory / "docs"]
    results = {}
    print(f"\n{label}")
    for question, source, clues in QUESTIONS:
        read = factile(binary, *selector, "read", source, allow_missing_concept=True)
        target = read.get("concept", {}).get("successor", source)
        response = factile(binary, *selector, "context", "/", question, "--current-only", "--passages",
                           "--max-tokens", "4000", "--evaluated-at", AT)
        passage = next((p for p in response.get("passages", []) if p["path"] == target), None)
        if passage:
            paragraphs = re.split(r"\n\s*\n", passage["markdown"])
            present = any(all(re.search(clue, para, re.I | re.M) for clue in clues) for para in paragraphs)
            detail = f"{target} | {passage.get('heading', '')}"
            if not present:
                detail += " | instruction missing from delivered passage"
        else:
            present = False
            reason = next((o["reason"] for o in response.get("omitted", []) if o["path"] == target),
                          "source absent from delivered passages")
            detail = f"{target} | {reason}"
        results[question] = present
        print(f"  {'PASS' if present else 'MISS'}  {question}  {detail}")
    return results


def patch_text(binary, workspace, old, new):
    selector = ["--workspace", workspace]
    revision = factile(binary, *selector, "read", MOVED)["concept"]["revision"]
    factile(binary, *selector, "patch", MOVED, "--rev", revision, "--replace-text", old, new)


def compare(binary, tmp, base, candidate):
    before, after = tmp / "before", tmp / "after"
    snapshot(base, before)
    snapshot(candidate, after)
    print(f"{factile(binary, 'version')['version']} | scope / | current-only passages | 4000 tokens | {AT}")
    old = evaluate(binary, before, base)
    new = evaluate(binary, after, candidate)
    for question in old:
        if old[question] != new[question]:
            print(f"Real revision {'gained' if new[question] else 'lost'} evidence: {question}")
    if old == new:
        print("All five questions have the same pass/miss result in both revisions.")
    return any(old[q] and not new[q] for q in old)


def run_controls(binary, tmp):
    controls = tmp / "controls"
    shutil.copytree(tmp / "after", controls)
    # The 0.2 changelog has an invalid 0.3 date heading. Omit that optional
    # file from every controlled variant; both historical snapshots stay exact.
    (controls / "docs/log.md").unlink()
    factile(binary, "migrate", controls / "docs", "--apply")
    baseline = evaluate(binary, controls, "Controlled 0.3 baseline")
    if not all(baseline.values()):
        raise RuntimeError("Every instruction must be retrievable before testing a controlled edit")

    rename = ["--workspace", controls, "rename", GUIDE, MOVED, "--keep-old"]
    preview = factile(binary, *rename, "--preview")
    factile(binary, *rename, "--apply-plan", preview["plan"])
    successor = factile(binary, "--okf-bundle", controls / "docs", "read", GUIDE)["concept"].get("successor")
    if successor != MOVED or evaluate(binary, controls, "Declared move") != baseline:
        raise RuntimeError("Declared move lost evidence")

    original = "Fix the reported\nproblem, preview the current bytes, and retry."
    paraphrase = "Correct the error, generate a fresh plan from the current files, and rerun the migration."
    patch_text(binary, controls, original, paraphrase)
    if evaluate(binary, controls, "Paraphrased recovery") != baseline:
        raise RuntimeError("Harmless wording change lost evidence")

    patch_text(binary, controls, paraphrase, "")
    missing = evaluate(binary, controls, "Recovery instruction removed")
    if [q for q in missing if not missing[q]] != [RECOVERY]:
        raise RuntimeError("The removal must flag only the recovery question")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, help="use this Factile executable")
    parser.add_argument("--compare", nargs=2, metavar=("BASE", "CANDIDATE"),
                        help="compare CLI docs at two Git revisions; exit 1 for newly missing guidance")
    args = parser.parse_args()
    binary = str(args.binary.resolve()) if args.binary else "factile"
    with tempfile.TemporaryDirectory(prefix="factile-context-pilot-") as scratch:
        tmp = Path(scratch)
        lost = compare(binary, tmp, *(args.compare or (BEFORE, AFTER)))
        if not args.compare:
            run_controls(binary, tmp)
        raise SystemExit(1 if lost else 0)
