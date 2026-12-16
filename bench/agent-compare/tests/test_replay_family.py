"""Tests der Erweiterungen der Aufgaben-Pipeline: Dubletten und Freigabe-PRs, Alt-Linie über PR-Merge-Commits, Nachbarmodule
(`replace ../x`), mehrere go.mod, TypeScript (Deklarationsdiff, Vertrag, Gerüst). Nur selbst erzeugte Mini-Repos."""
import os
import shutil
import sys
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest import mock

BASE = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(BASE))
sys.path.insert(0, str(BASE / "tests"))
from replay import candidates, f2p, tsclass  # noqa: E402
from replay import common as c  # noqa: E402
from test_replay import BODY, Repo, pr_row  # noqa: E402


class DuplicateAndPromotionTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="replay-fam-")
        self.patch = mock.patch.multiple(c, MIN_NONTEST_LINES=10)
        self.patch.start()

    def tearDown(self):
        self.patch.stop()
        shutil.rmtree(self.tmp, ignore_errors=True)

    def test_freigabe_pr_und_diff_dublette_zaehlen_nicht(self):
        repo = Repo(Path(self.tmp) / "src")
        files = {"a.go": BODY, "a_test.go": "package fix\n"}
        first = repo.pr("a", files)
        # derselbe Diff auf einer zweiten Linie, die vom Stand vor dem ersten PR abzweigt
        start = repo.git("rev-parse", first + "^")
        repo.git("switch", "-q", "-c", "linie2", start)
        repo.git("switch", "-q", "-c", "feat2")
        for p, t in files.items():
            repo.write(p, t)
        repo.commit("gleicher Diff")
        repo.git("switch", "-q", "linie2")
        repo.git("merge", "--no-ff", "-q", "-m", "Merge feat2", "feat2")
        second = repo.git("rev-parse", "HEAD")
        repo.git("switch", "-q", "main")
        repo.git("merge", "-q", "-m", "Linien vereinen", "linie2")
        third = repo.pr("c", {"c.go": BODY, "c_test.go": "package fix\n"})
        mirror = repo.mirror(Path(self.tmp) / "m.git")
        prs = [pr_row(1, first, 2), {**pr_row(2, second, 2), "headRefName": "x"},
               {**pr_row(3, third, 2), "headRefName": "dev", "baseRefName": "main"}]
        cands, rej = candidates.build_candidates(prs, mirror, "2026-07-01", "o/r", scope="reachable")
        reasons = {r["pr"]: r["grund"] for r in rej}
        self.assertEqual([x["pr"] for x in cands], [1])
        self.assertEqual(reasons[2], "diff_dublette")
        self.assertEqual(reasons[3], "freigabe_promotion")

    def test_alt_linie_aus_den_merge_commits_selbst(self):
        repo = Repo(Path(self.tmp) / "src")
        old1 = repo.pr("a", {"a.go": BODY, "a_test.go": "package fix\n"})
        old2 = repo.pr("b", {"b.go": BODY, "b_test.go": "package fix\n"})
        repo.git("switch", "-q", "--orphan", "neu")
        repo.write("x.go", "package fix\n")
        repo.commit("neu")
        mirror = repo.mirror(Path(self.tmp) / "m.git")
        prs = [pr_row(1, old1, 2, merged="2026-05-01T00:00:00Z"), pr_row(2, old2, 2, merged="2026-06-01T00:00:00Z")]
        self.assertEqual(candidates.merge_shas(prs, "2026-01-01", "2026-05-15"), [old1])
        tips = candidates.merge_shas(prs, "2026-01-01")
        cands, rej = candidates.build_candidates(prs, mirror, "2026-01-01", "o/r@alt", ref=tips)
        self.assertEqual([x["pr"] for x in cands], [1, 2], rej)
        self.assertEqual(candidates.fetch_missing(mirror, tips), 0)  # alles da: kein Abruf


FUTURE = (datetime.now(timezone.utc) + timedelta(days=1)).strftime("%Y-%m-%dT%H:%M:%SZ")


class SiblingAndModuleTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="replay-fam-")

    def tearDown(self):
        shutil.rmtree(self.tmp, ignore_errors=True)

    def test_replace_auf_nachbarverzeichnis_wird_erkannt(self):
        repo = Repo(Path(self.tmp) / "src")
        repo.write("go.mod", "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v0.0.0\n\n"
                             "replace example.com/lib => ../lib\n")
        repo.write("tools/x/go.mod", "module example.com/x\n\nreplace (\n\texample.com/lib v0.1.0 => ../../../lib2\n"
                                     "\texample.com/in => ../in\n)\n")
        sha = repo.commit("replace")
        mirror = repo.mirror(Path(self.tmp) / "m.git")
        needs = f2p.sibling_needs(mirror, sha)
        self.assertIn(("example.com/lib", "/lib"), needs)
        self.assertIn(("example.com/lib", "/lib2"), needs)
        self.assertEqual(len(needs), 2)  # `../in` aus tools/x zeigt auf tools/in und liegt im Baum

    def test_nachbarstand_traegt_den_gesuchten_modulpfad(self):
        lib = Repo(Path(self.tmp) / "lib")
        lib.write("go.mod", "module old.example/lib\n")
        old = lib.commit("alt")
        lib.write("go.mod", "module new.example/lib\n")
        lib.commit("umbenannt")
        mirror = lib.mirror(Path(self.tmp) / "lib.git")
        self.assertEqual(f2p.sibling_state(mirror, "old.example/lib", FUTURE), old)
        self.assertIsNone(f2p.sibling_state(mirror, "andere.example/lib", FUTURE))

    def test_lauf_je_modul_und_zusammenfassung(self):
        mods = [("tools/x", "m/x"), ("", "m")]
        self.assertEqual(f2p.module_root(mods, "tools/x/sub"), "tools/x")
        self.assertEqual(f2p.module_root(mods, "internal/a"), "")
        calls = []

        class Fake:
            def phase(self, tree, pkgs, label, slot, tags, cwd="/work", extra=()):
                calls.append((cwd, pkgs))
                return {"label": label, "passed": {f"{cwd}::T"}, "failed": set(), "skipped": set(), "pkgs": {}, "build_failed": [],
                        "output_tail": "", "rc": 0, "timed_out": False, "seconds": 1.0, "sandbox": {}, "stderr_tail": ""}

        res = f2p.run_phase(Fake(), "t", ["tools/x", "internal/a", ""], "l", 0, (), mods)
        self.assertEqual(sorted((cwd, sorted(pk)) for cwd, pk in calls), [("/work", [".", "./internal/a"]), ("/work/tools/x", ["."])])
        self.assertEqual(len(res["passed"]), 2)
        self.assertEqual(res["seconds"], 2.0)

    def test_variantenname_mit_ts(self):
        self.assertEqual(c.variant_name(True, True, True), "relaxed-ts")
        self.assertEqual(c.variant_name(False, False, True), "strict-ts")
        self.assertEqual(c.base_variant("relaxed-ts"), "relaxed")
        self.assertEqual(c.base_variant("strict"), "strict")


def ts_module():
    for cand in (os.environ.get("REPLAY_TS_MODULE"), Path.home() / "bench-private/replay/tsscan-node/node_modules/typescript"):
        if cand and Path(cand).exists():
            return Path(cand)
    return None


class TypeScriptContractTest(unittest.TestCase):
    def test_import_aufloesen_ueber_relativen_pfad_und_alias(self):
        tree = {"ui/src/lib/a.ts", "ui/src/hooks/index.ts", "ui/src/c.tsx"}
        alias = {"@/": "ui/src"}
        self.assertEqual(tsclass.resolve("@/lib/a", "ui/src/x.test.ts", tree, alias), "ui/src/lib/a.ts")
        self.assertEqual(tsclass.resolve("./hooks", "ui/src/x.test.ts", tree, alias), "ui/src/hooks/index.ts")
        self.assertEqual(tsclass.resolve("../c", "ui/src/lib/x.test.ts", tree, alias), "ui/src/c.tsx")
        self.assertIsNone(tsclass.resolve("react", "ui/src/x.test.ts", tree, alias))

    def test_diff_benutzte_deklarationen_und_vertrag(self):
        def d(name, sig, kind="func", value=True, file="src/m.ts"):
            return {"file": file, "name": name, "kind": kind, "sig": sig, "value": value}

        base = [d("keep", "export function keep(): void"), d("chg", "export function chg(a: string): void")]
        merge = [d("keep", "export function keep(): void"), d("chg", "export function chg(a: string, b: number): void"),
                 d("added", "export function added(o: Opts): Res"), d("Opts", "export interface Opts { a: number }", "type", False),
                 d("Res", "export type Res = string", "type", False), d("unused", "export function unused(): void")]
        changed = tsclass.diff_decls(base, merge)
        self.assertEqual({(x["name"], x["change"]) for x in changed},
                         {("chg", "geändert"), ("added", "neu"), ("Opts", "neu"), ("Res", "neu"), ("unused", "neu")})
        uses = [{"file": "src/m.test.ts", "idents": ["added", "keep", "chg"],
                 "imports": [{"spec": "./m", "names": ["added", "keep"], "def": False, "ns": False, "dynamic": False, "typeOnly": False}]}]
        used = tsclass.used_decls(changed, uses, {("src/m.test.ts", "./m"): "src/m.ts"})
        self.assertEqual([x["name"] for x in used], ["added"])  # chg ist nicht importiert, keep nicht neu
        entries = tsclass.contract_entries(used, changed)
        self.assertEqual([e["name"] for e in entries], ["Opts", "Res", "added"])  # Typen aus der Signatur gehören dazu
        self.assertIn("export function added(o: Opts): Res", tsclass.render_contract(entries))

    def test_geruest_haengt_stuecke_fuer_neue_werte_an(self):
        tmp = Path(tempfile.mkdtemp(prefix="replay-fam-"))
        try:
            (tmp / "src").mkdir()
            (tmp / "src/m.ts").write_text("export const old = 1;\n")
            entries = [{"file": "src/m.ts", "kind": "func", "name": "added", "change": "neu", "value": True},
                       {"file": "src/n.tsx", "kind": "class", "name": "K", "change": "neu", "value": True},
                       {"file": "src/m.ts", "kind": "type", "name": "T", "change": "neu", "value": False},
                       {"file": "src/m.ts", "kind": "func", "name": "chg", "change": "geändert", "value": True}]
            tsclass.scaffold(tmp, entries)
            m = (tmp / "src/m.ts").read_text()
            self.assertIn("export function added(", m)
            self.assertNotIn("chg", m)
            self.assertNotIn("export type T", m)
            self.assertIn("export class K", (tmp / "src/n.tsx").read_text())
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    def test_auswertung_des_vitest_berichts(self):
        text = ('{"testResults":[{"name":"/work/ui/src/a.test.ts","status":"failed","assertionResults":['
                '{"fullName":"a ok","status":"passed"},{"fullName":"a bad","status":"failed","failureMessages":["x"]}]},'
                '{"name":"/work/ui/src/b.test.ts","status":"failed","assertionResults":[],"message":"Failed to resolve import \\"./b\\""},'
                '{"name":"/work/ui/src/c.test.ts","status":"failed","assertionResults":[],"message":"Error: boom"}]}')
        from replay import tsf2p
        out = tsf2p.parse_vitest(text, "/work/ui")
        self.assertEqual(out["passed"], {"src/a.test.ts::a ok"})
        self.assertEqual(out["failed"], {"src/a.test.ts::a bad"})
        self.assertEqual(out["build_failed"], ["src/b.test.ts"])  # c bricht beim Ausführen ab, lädt aber
        self.assertIsNone(tsf2p.parse_vitest("kein json", "/work/ui"))

    @unittest.skipUnless(shutil.which("node") and ts_module(), "node und der TypeScript-Compiler (REPLAY_TS_MODULE) fehlen")
    def test_tsscan_liest_exporte_und_importe(self):
        tmp = Path(tempfile.mkdtemp(prefix="replay-fam-"))
        try:
            (tmp / "m.ts").write_text(
                "export function f(a: number): string { return String(a); }\n"
                "export const g = (x: string): number => x.length;\n"
                "export const h: Record<string, number> = {};\n"
                "export interface I { a: number }\n"
                "export class K { private p = 1; run(n: number): void {} }\n"
                "function hidden() {}\n")
            (tmp / "m.test.ts").write_text('import { f, g as gg } from "./m";\nimport * as ns from "./n";\nconst z = await import("./o");\n')
            with mock.patch.object(tsclass, "typescript_module", return_value=ts_module()):
                ds = {d["name"]: d for d in tsclass.decls(tmp, ["m.ts"])}
                us = tsclass.uses(tmp, ["m.test.ts"])[0]
            self.assertEqual(set(ds), {"f", "g", "h", "I", "K"})
            self.assertEqual(ds["f"]["sig"], "export function f(a: number): string")
            self.assertEqual(ds["g"]["sig"], "export const g = (x: string): number =>")
            self.assertFalse(ds["I"]["value"])
            self.assertNotIn("private", ds["K"]["sig"])
            self.assertIn("run(n: number): void", ds["K"]["sig"])
            self.assertEqual(us["imports"][0]["names"], ["f", "g"])
            self.assertTrue(us["imports"][1]["ns"])
            self.assertTrue(us["imports"][2]["dynamic"])
        finally:
            shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    unittest.main()


class TsResultReadTest(unittest.TestCase):
    """Der vitest-Bericht entsteht im Baum des Zielrepos; der Harness folgt dort keinem Symlink."""

    def test_a_regular_report_is_read(self):
        from replay import tsf2p
        with tempfile.TemporaryDirectory() as d:
            tree = Path(d) / "tree"
            (tree / "app").mkdir(parents=True)
            (tree / "app" / tsf2p.RESULT).write_text('{"ok": true}')
            self.assertEqual(tsf2p.read_result(tree / "app" / tsf2p.RESULT, tree), '{"ok": true}')

    def test_a_symlinked_report_is_not_followed(self):
        from replay import tsf2p
        with tempfile.TemporaryDirectory() as d:
            secret = Path(d) / "host-secret"
            secret.write_text("geheim")
            tree = Path(d) / "tree"
            (tree / "app").mkdir(parents=True)
            os.symlink(secret, tree / "app" / tsf2p.RESULT)
            self.assertIsNone(tsf2p.read_result(tree / "app" / tsf2p.RESULT, tree))

    def test_a_symlinked_parent_directory_is_not_followed(self):
        from replay import tsf2p
        with tempfile.TemporaryDirectory() as d:
            outside = Path(d) / "outside"
            outside.mkdir()
            (outside / tsf2p.RESULT).write_text("geheim")
            tree = Path(d) / "tree"
            tree.mkdir()
            os.symlink(outside, tree / "app")
            self.assertIsNone(tsf2p.read_result(tree / "app" / tsf2p.RESULT, tree))
