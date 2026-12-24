"""Tests der Aufgaben-Pipeline (replay/). Alles läuft gegen ein selbst erzeugtes Mini-Repo, nie gegen ein Zielrepo.

Die Tests mit Go brauchen `go` im PATH (goscan, Gerüst, Läufe auf dem Host); der Containertest steht in
test_replay_live.py. Ohne Go werden die Go-Tests übersprungen.
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from argparse import Namespace
from pathlib import Path
from unittest import mock

BASE = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(BASE))
from replay import candidates, classify, f2p, layer, pipeline  # noqa: E402
from replay import common as c  # noqa: E402
from replay import goscan  # noqa: E402

# Gebaute Hilfsprogramme und Arbeitsverzeichnisse der Tests landen in einem Wegwerf-Ordner, nie in ~/bench-private.
_PRIVATE = tempfile.mkdtemp(prefix="replay-private-")
os.environ["BENCH_PRIVATE"] = _PRIVATE
HAVE_GO = shutil.which("go") is not None
GIT_ENV = {"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid", "GIT_COMMITTER_NAME": "t",
           "GIT_COMMITTER_EMAIL": "t@example.invalid", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.devnull}

MOD = "module example.com/fix\n\ngo 1.22\n"
BODY = "package fix\n\n" + "".join(f"// Zeile {i}\n" for i in range(60))


class Repo:
    """Ein Mini-Repo mit Standardbranch `main` und PRs als Merge-Commits (--no-ff) oder Squash-Commits."""

    def __init__(self, root):
        self.root = Path(root)
        self.root.mkdir(parents=True, exist_ok=True)
        self.env = {**os.environ, **GIT_ENV}
        self.git("init", "-q", "-b", "main")
        self.write("go.mod", MOD)
        self.write("fix.go", "package fix\n\nfunc Old() int { return 1 }\n")
        self.commit("start")

    def git(self, *args):
        r = subprocess.run(["git", "-C", str(self.root), *args], capture_output=True, text=True, env=self.env)
        assert r.returncode == 0, r.stderr
        return r.stdout.strip()

    def write(self, path, text):
        p = self.root / path
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)

    def commit(self, msg):
        self.git("add", "-A")
        self.git("commit", "-q", "-m", msg)
        return self.git("rev-parse", "HEAD")

    def pr(self, name, files, squash=False):
        """Legt Dateien auf einem Zweig an und führt ihn zusammen. Gibt den Merge-Commit zurück."""
        self.git("switch", "-q", "-c", name)
        for path, text in files.items():
            self.write(path, text)
        self.commit(f"work {name}")
        self.git("switch", "-q", "main")
        if squash:
            self.git("merge", "--squash", name)
            return self.commit(f"{name} (#1)")
        self.git("merge", "--no-ff", "-q", "-m", f"Merge {name}", name)
        return self.git("rev-parse", "HEAD")

    def mirror(self, dest):
        subprocess.run(["git", "clone", "-q", "--mirror", str(self.root), str(dest)], check=True, env=self.env)
        return Path(dest)


def pr_row(number, sha, files, base="main", merged="2026-08-01T10:00:00Z"):
    return {"number": number, "title": f"t{number}", "body": "b", "mergedAt": merged, "baseRefName": base,
            "mergeCommit": {"oid": sha}, "changedFiles": files, "url": f"u{number}"}


class CandidateRuleTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="replay-test-")
        self.repo = Repo(Path(self.tmp) / "src")
        self.patch = mock.patch.multiple(c, MIN_NONTEST_LINES=10)
        self.patch.start()

    def tearDown(self):
        self.patch.stop()
        shutil.rmtree(self.tmp, ignore_errors=True)

    def test_base_ist_erster_elternteil_bei_merge_und_squash(self):
        m1 = self.repo.pr("a", {"a.go": BODY, "a_test.go": "package fix\n"})
        main_before_squash = self.repo.git("rev-parse", "HEAD")
        m2 = self.repo.pr("b", {"b.go": BODY, "b_test.go": "package fix\n"}, squash=True)
        mirror = self.repo.mirror(Path(self.tmp) / "m.git")
        prs = [pr_row(1, m1, 2), pr_row(2, m2, 2)]
        cands, rejected = candidates.build_candidates(prs, mirror, "2026-07-01", "o/r")
        self.assertEqual([x["pr"] for x in cands], [1, 2], rejected)
        by_pr = {x["pr"]: x for x in cands}
        self.assertEqual(by_pr[2]["base_sha"], main_before_squash)
        self.assertEqual(by_pr[1]["merge_sha"], m1)
        self.assertEqual(by_pr[1]["base_sha"], c.parents(mirror, m1)[0])
        self.assertEqual(by_pr[1]["test_files"], ["a_test.go"])
        self.assertEqual(by_pr[1]["paths"], ["a.go"])
        self.assertLess(by_pr[1]["position"], by_pr[2]["position"])

    def test_ablehnungen_mit_grund(self):
        no_test = self.repo.pr("n", {"n.go": BODY})
        small = self.repo.pr("s", {"s.go": "package fix\n", "s_test.go": "package fix\n"})
        other = self.repo.pr("o", {"o.go": BODY, "o_test.go": "package fix\n"})
        mirror = self.repo.mirror(Path(self.tmp) / "m.git")
        prs = [pr_row(1, no_test, 1), pr_row(2, small, 2), pr_row(3, other, 2, base="integ"),
               pr_row(4, other, 2, merged="2026-06-30T00:00:00Z")]
        cands, rejected = candidates.build_candidates(prs, mirror, "2026-07-01", "o/r")
        self.assertEqual(cands, [])
        reasons = {r["pr"]: r["grund"] for r in rejected}
        self.assertEqual(reasons[1], "keine_testdatei")
        self.assertEqual(reasons[2], "groesse_zeilen")
        self.assertEqual(reasons[3], "anderer_zielbranch")
        self.assertEqual(reasons[4], "ausserhalb_zeitraum")

    def test_geteilter_merge_und_abweichende_dateizahl(self):
        m = self.repo.pr("a", {"a.go": BODY, "a_test.go": "package fix\n"})
        mirror = self.repo.mirror(Path(self.tmp) / "m.git")
        shared = [pr_row(1, m, 2), pr_row(2, m, 2)]
        _, rej = candidates.build_candidates(shared, mirror, "2026-07-01", "o/r")
        self.assertEqual({r["grund"] for r in rej}, {"merge_commit_geteilt"})
        # GitHub meldet 9 Dateien, der Diff des Commits hat 2: Rebase-Merge, kein brauchbarer Stand vor dem PR
        _, rej = candidates.build_candidates([pr_row(1, m, 9)], mirror, "2026-07-01", "o/r")
        self.assertEqual(rej[0]["grund"], "diff_weicht_ab")

    def test_erreichbar_nimmt_gestapelte_prs_mit(self):
        self.repo.git("switch", "-q", "-c", "integ")
        self.repo.write("i.go", BODY)
        self.repo.write("i_test.go", "package fix\n")
        inner = self.repo.commit("stacked")
        self.repo.git("switch", "-q", "main")
        self.repo.git("merge", "--no-ff", "-q", "-m", "Merge integ", "integ")
        mirror = self.repo.mirror(Path(self.tmp) / "m.git")
        prs = [pr_row(1, inner, 2, base="integ")]
        self.assertEqual(candidates.build_candidates(prs, mirror, "2026-07-01", "o/r")[0], [])
        cands, _ = candidates.build_candidates(prs, mirror, "2026-07-01", "o/r", scope="reachable")
        self.assertEqual([x["pr"] for x in cands], [1])

    def test_groesse_ignoriert_erzeugte_dateien_und_tests(self):
        files = [("a.go", 30, 0), ("go.sum", 900, 0), ("x.pb.go", 500, 0), ("a_test.go", 400, 0), ("ui/a.test.ts", 10, 0)]
        lines, tlines, nontest, tests = candidates.size_of(files)
        self.assertEqual(lines, 30)
        self.assertEqual(tlines, 410)
        self.assertEqual(sorted(tests), ["a_test.go", "ui/a.test.ts"])
        self.assertEqual(sorted(nontest), ["a.go", "go.sum", "x.pb.go"])


class OldLineTest(unittest.TestCase):
    """--ref: die Erster-Elternteil-Linie eines Refs bildet die Kette; Linie `@alt` trennt die Ausgaben."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="replay-old-")
        self.patch = mock.patch.multiple(c, MIN_NONTEST_LINES=10)
        self.patch.start()

    def tearDown(self):
        self.patch.stop()
        shutil.rmtree(self.tmp, ignore_errors=True)

    def test_ref_ordnet_prs_ueber_merge_sha_zu_und_ignoriert_zielbranch(self):
        repo = Repo(Path(self.tmp) / "src")
        old1 = repo.pr("a", {"a.go": BODY, "a_test.go": "package fix\n"})
        old2 = repo.pr("b", {"b.go": BODY, "b_test.go": "package fix\n"})
        repo.git("tag", "alt-ende")
        # danach geht main auf einer ganz anderen Linie weiter: Wurzel ohne Verbindung zur alten
        repo.git("switch", "-q", "--orphan", "neu")
        repo.write("x.go", "package fix\n")
        repo.commit("neu")
        mirror = repo.mirror(Path(self.tmp) / "m.git")
        prs = [pr_row(1, old1, 2, base="alt-dev", merged="2026-05-01T00:00:00Z"),
               pr_row(2, old2, 2, base="alt-dev", merged="2026-06-01T00:00:00Z"),
               pr_row(3, old2, 2, base="alt-dev", merged="2026-07-02T00:00:00Z")]
        cands, rej = candidates.build_candidates(prs[:2], mirror, "2026-01-01", "o/r@alt", ref="alt-ende", until="2026-06-30")
        self.assertEqual([x["pr"] for x in cands], [1, 2], rej)
        self.assertLess(cands[0]["position"], cands[1]["position"])
        self.assertEqual(cands[1]["base_sha"], c.parents(mirror, old2)[0])
        _, rej = candidates.build_candidates([prs[2]], mirror, "2026-01-01", "o/r@alt", ref="alt-ende", until="2026-06-30")
        self.assertEqual(rej[0]["grund"], "ausserhalb_zeitraum")
        # ohne --ref ist die Alt-Linie von main aus nicht erreichbar
        none, rej = candidates.build_candidates(prs[:2], mirror, "2026-01-01", "o/r", branch="neu")
        self.assertEqual(none, [])

    def test_linie_trennt_ausgaben_teilt_spiegel_und_modulcache(self):
        with mock.patch.dict(os.environ, {"BENCH_PRIVATE": self.tmp}):
            self.assertEqual(c.repo_dir("o/r@alt").name, "r-alt")
            self.assertEqual(c.repo_dir("o/r").name, "r")
            self.assertEqual(c.mirror_path("o/r@alt"), c.mirror_path("o/r"))
            self.assertEqual(c.shared_dir("o/r@alt"), c.repo_dir("o/r"))
            self.assertEqual(c.base_slug("o/r@alt"), "o/r")
            with self.assertRaises(SystemExit):
                c.split_slug("o/r@a b")

    def test_schichtregeln(self):
        chain = [{"pr": 1, "paths": ["a/x.go", "a/y.go"]}, {"pr": 2, "paths": ["b/q.go"]}, {"pr": 3, "paths": ["a/z.go"]},
                 {"pr": 4, "paths": ["a/y.go"]}, {"pr": 5, "paths": ["c/w.go"]}, {"pr": 6, "paths": ["c/v.go"]}]
        layers = lambda rule: [layer.assign(chain, rule)[i]["layer"][0] for i in range(1, 7)]  # noqa: E731
        # l = lokal, w = wissensabhängig
        self.assertEqual(layers("dir"), ["l", "l", "w", "w", "l", "w"])
        self.assertEqual(layers("file"), ["l", "l", "l", "w", "l", "l"])  # nur PR 4 berührt dieselbe Datei wie PR 1
        self.assertEqual(layers("recent:1"), ["l", "l", "l", "w", "l", "w"])  # PR 3 liegt direkt vor PR 4 (Abstand 1); PR 3 selbst sieht nur PR 1 im Abstand 2
        self.assertEqual(layers("files:2"), ["l", "l", "l", "l", "l", "l"])  # nie zwei gemeinsame Dateien
        chain.append({"pr": 7, "paths": ["a/x.go", "a/y.go"]})
        self.assertEqual(layer.assign(chain, "files:2")[7]["layer"], "wissensabhängig")
        self.assertEqual(layer.assign(chain, "file")[4]["earlier_prs"], [1])
        with self.assertRaises(SystemExit):
            layer.assign(chain, "recent:x")


class PureLogicTest(unittest.TestCase):
    def d(self, name, kind="func", sig=None, recv="", dir="p", exported=None, file="p/x.go"):
        return {"dir": dir, "pkg": "p", "name": name, "kind": kind, "recv": recv, "sig": sig or f"func {name}()",
                "exported": name[0].isupper() if exported is None else exported, "file": file}

    def test_diff_decls_neu_und_geaendert(self):
        base = [self.d("Keep"), self.d("Chg", sig="func Chg(a int)"), self.d("T", kind="type", sig="type T struct{}")]
        merge = [self.d("Keep"), self.d("Chg", sig="func  Chg(a string)"), self.d("Fresh"),
                 self.d("T", kind="type", sig="type T struct{}"), self.d("F", kind="field", recv="T", sig="int"),
                 self.d("N", kind="type", sig="type N struct{}"), self.d("G", kind="field", recv="N", sig="int")]
        out = {(x["name"], x["change"]) for x in classify.diff_decls(base, merge)}
        # Mitglieder eines neuen Typs stehen im Typ selbst, nicht einzeln
        self.assertEqual(out, {("Chg", "geändert"), ("Fresh", "neu"), ("F", "neu"), ("N", "neu")})

    def test_used_decls_schneidet_mit_testbezeichnern(self):
        mods = [("", "ex.com/m")]
        changed = [{**self.d("Fresh"), "change": "neu"}, {**self.d("other"), "change": "neu"},
                   {**self.d("Far", dir="q"), "change": "neu"}]
        uses = [{"file": "p/a_test.go", "imports": [], "idents": ["Fresh", "Far", "other"], "local": ["other"]}]
        names = {d["name"] for d in classify.used_decls(changed, uses, mods)}
        # Far liegt in q und wird nicht importiert; other ist in der Testdatei selbst definiert
        self.assertEqual(names, {"Fresh", "other"} - {"other"})
        uses[0]["imports"] = ["ex.com/m/q"]
        names = {d["name"] for d in classify.used_decls(changed, uses, mods)}
        self.assertEqual(names, {"Fresh", "Far"})

    def test_vertrag_enthaelt_typ_bei_benutzter_methode(self):
        t = {**self.d("T", kind="type", sig="type T struct{}"), "change": "neu"}
        m = {**self.d("Do", kind="method", recv="T", sig="func (t *T) Do() error"), "change": "neu"}
        entries = classify.contract_entries([m], [t, m], {"p/x.go": [{"alias": "fmt", "path": "fmt"}]})
        self.assertEqual([e["name"] for e in entries], ["T", "Do"])
        md = classify.render_contract(entries, [("", "ex.com/m")])
        self.assertIn("func (t *T) Do() error", md)
        self.assertIn("`ex.com/m/p`", md)
        self.assertNotIn("{\n", md.replace("struct{}", ""))

    def test_go_json_baufehler_und_tests(self):
        raw = "\n".join(json.dumps(e) for e in [
            {"Action": "build-output", "Output": "x_test.go:3:1: undefined: Foo\n"},
            {"Action": "pass", "Package": "m/a", "Test": "TestOk"},
            {"Action": "fail", "Package": "m/a", "Test": "TestBad"},
            {"Action": "pass", "Package": "m/a", "Test": "TestOk/sub"},
            {"Action": "fail", "Package": "m/b", "FailedBuild": "m/b"},
            {"Action": "pass", "Package": "m/a"}])
        r = f2p.parse_go_json(raw)
        self.assertEqual(r["passed"], {"m/a::TestOk", "m/a::TestOk/sub"})
        self.assertEqual(r["failed"], {"m/a::TestBad"})
        self.assertEqual(r["build_failed"], ["m/b"])
        self.assertIn("undefined: Foo", r["output_tail"])
        self.assertEqual(f2p.top_level("m/a::TestOk/sub"), ("m/a", "TestOk"))

    def phase(self, passed=(), build_failed=(), tail="", timed_out=False):
        return {"passed": set(passed), "failed": set(), "build_failed": list(build_failed), "output_tail": tail,
                "timed_out": timed_out}

    def test_decide_klasse_i_und_ii(self):
        names = {("m/a", "TestNew")}
        merge = self.phase(["m/a::TestNew", "m/a::TestOld"])
        # I: baut auf base, TestNew scheitert dort
        r = f2p.decide("I", merge, self.phase(["m/a::TestOld"]), None, names, set())
        self.assertEqual((r["class"], r["f2p_ok"], r["f2p"]), ("I", True, ["m/a::TestNew"]))
        # I, aber base baut nicht: der Vertrag fehlt
        r = f2p.decide("I", merge, self.phase(build_failed=["m/a"]), None, names, set())
        self.assertEqual((r["class"], r["reasons"]), ("III", ["baut_nicht_ohne_erkannten_vertrag"]))
        # II, aber base baut: kein Vertrag nötig
        r = f2p.decide("II", merge, self.phase(["m/a::TestOld"]), None, names, set())
        self.assertEqual((r["class"], r["reasons"]), ("I", ["vertrag_unnötig_baut_ohne_gerüst"]))
        # II mit drei bestandenen Proben
        base = self.phase(build_failed=["m/a"], tail="undefined: X")
        r = f2p.decide("II", merge, base, self.phase(["m/a::TestOld"]), names, set())
        self.assertEqual(r["class"], "II")
        self.assertEqual(r["probes"], {"merge_besteht": True, "base_baut": False, "ohne_gerüst_baut_nicht": True,
                                       "gerüst_baut": True, "gerüst_scheitert": True})
        # II, Gerüst baut nicht
        r = f2p.decide("II", merge, base, self.phase(build_failed=["m/a"]), names, set())
        self.assertEqual((r["class"], r["reasons"]), ("III", ["vertragsprobe_gerüst_baut_nicht"]))
        r = f2p.decide("II", merge, base, self.phase(build_failed=["m/a"]), names, set(), gomod_changed=True)
        self.assertEqual(r["reasons"], ["abhängigkeit_geändert"])
        # II, Gerüst baut, aber alle Tests bestehen trotzdem
        r = f2p.decide("II", merge, base, self.phase(["m/a::TestNew"]), names, set())
        self.assertEqual(r["reasons"], ["vertragsprobe_gerüst_scheitert_nicht"])
        # fehlende Abhängigkeit
        r = f2p.decide("II", merge, self.phase(build_failed=["m/a"], tail="no required module provides package x"),
                       None, names, set())
        self.assertEqual(r["reasons"], ["abhängigkeit_fehlt"])

    def test_decide_ohne_fail_to_pass_und_merge_scheitert(self):
        merge = self.phase(["m/a::TestNew"])
        r = f2p.decide("I", merge, self.phase(["m/a::TestNew"]), None, {("m/a", "TestNew")}, set())
        self.assertEqual((r["class"], r["f2p_ok"], r["reasons"]), ("III", False, ["kein_fail_to_pass"]))
        r = f2p.decide("I", self.phase(build_failed=["m/a"]), self.phase(), None, set(), set())
        self.assertEqual(r["reasons"], ["merge_nicht_bestanden"])

    def test_build_tags(self):
        with tempfile.TemporaryDirectory() as t:
            repo = Repo(t)
            repo.write("a_test.go", "//go:build bdd && !ee\n\npackage x\n")
            repo.write("b_test.go", "//go:build linux\n\npackage x\n")
            sha = repo.commit("tags")
            self.assertEqual(f2p.build_tags(repo.root / ".git", sha, ["a_test.go", "b_test.go"]), ["bdd"])

    def test_schicht(self):
        chain = [{"pr": 1, "paths": ["a/x.go"]}, {"pr": 2, "paths": ["b/y.go"]}, {"pr": 3, "paths": ["a/z.go", "c/w.go"]}]
        got = layer.assign(chain)
        self.assertEqual([got[i]["layer"] for i in (1, 2, 3)], ["lokal", "lokal", "wissensabhängig"])
        self.assertEqual(got[3]["shared_dirs"], ["a"])
        self.assertEqual(got[3]["earlier_prs"], [1])
        self.assertEqual(got[3]["rubrik"], "offen")


@unittest.skipUnless(HAVE_GO, "go fehlt")
class GoScanTest(unittest.TestCase):
    """Klassen, Vertrag und Gerüst am Mini-Repo (Standardbibliothek, offline)."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.mkdtemp(prefix="replay-go-")
        r = cls.repo = Repo(Path(cls.tmp) / "src")
        cls.sha = {}
        cls.sha["ii"] = r.pr("ii", {
            "fix.go": "package fix\n\nimport \"strings\"\n\nfunc Old() int { return 1 }\n\ntype Box struct{ N int }\n\n"
                      "func NewBox(n int) *Box { return &Box{N: n} }\n\nfunc (b *Box) Up(s string) string { return strings.ToUpper(s) }\n",
            "box_test.go": "package fix\n\nimport \"testing\"\n\nfunc TestBox(t *testing.T) {\n\tb := NewBox(2)\n"
                           "\tif b.Up(\"a\") != \"A\" || b.N != 2 {\n\t\tt.Fatal(\"x\")\n\t}\n}\n"})
        cls.sha["i"] = r.pr("i", {"old_test.go": "package fix\n\nimport \"testing\"\n\nfunc TestOld2(t *testing.T) {\n\tif Old() != 2 {\n\t\tt.Fatal(\"x\")\n\t}\n}\n",
                                  "fix.go": "package fix\n\nimport \"strings\"\n\nfunc Old() int { return 2 }\n\ntype Box struct{ N int }\n\n"
                                            "func NewBox(n int) *Box { return &Box{N: n} }\n\nfunc (b *Box) Up(s string) string { return strings.ToUpper(s) }\n"})
        cls.sha["iii"] = r.pr("iii", {"fix.go": r.root.joinpath("fix.go").read_text() + "\nfunc hidden() int { return 3 }\n",
                                      "h_test.go": "package fix\n\nimport \"testing\"\n\nfunc TestH(t *testing.T) {\n\tif hidden() != 3 {\n\t\tt.Fatal(\"x\")\n\t}\n}\n"})
        cls.mirror = r.mirror(Path(cls.tmp) / "m.git")

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp, ignore_errors=True)

    def cand(self, key):
        sha = self.sha[key]
        base = c.parents(self.mirror, sha)[0]
        files = c.changed_files(self.mirror, base, sha)
        _, _, nontest, tests = candidates.size_of(files)
        return {"repo": "o/r", "pr": 1, "merge_sha": sha, "base_sha": base, "paths": nontest, "test_files": tests}

    def test_klassen(self):
        for key, want in (("ii", "II"), ("i", "I"), ("iii", "III")):
            with tempfile.TemporaryDirectory() as t:
                res, entries = classify.classify_candidate(self.mirror, self.cand(key), t)
            self.assertEqual(res["class"], want, (key, res))
        self.assertEqual(res["reasons"], ["nicht_exportierte_bezeichner"])

    def test_vertrag_und_geruest_bauen_und_scheitern(self):
        cand = self.cand("ii")
        with tempfile.TemporaryDirectory() as t:
            res, entries = classify.classify_candidate(self.mirror, cand, t)
        names = [(e["kind"], e["name"]) for e in entries]
        self.assertIn(("type", "Box"), names)
        self.assertIn(("func", "NewBox"), names)
        self.assertIn(("method", "Up"), names)
        self.assertNotIn("return", res["contract_md"])  # keine Rümpfe
        with tempfile.TemporaryDirectory() as t:
            tree = Path(t) / "tree"
            goscan.export_tree(self.mirror, cand["base_sha"], tree)
            f2p.overlay(self.mirror, cand["merge_sha"], tree, ["box_test.go"])
            env = {**os.environ, "GOFLAGS": "-mod=mod", "GOPROXY": "off", "GOTOOLCHAIN": "local"}
            run = lambda: subprocess.run(["go", "test", "./..."], cwd=tree, capture_output=True, text=True, env=env)  # noqa: E731
            self.assertNotEqual(run().returncode, 0)  # Probe 3: ohne Gerüst baut es nicht
            self.assertIn("undefined", run().stdout + run().stderr)
            goscan.scaffold(tree, entries)
            r = run()
            self.assertNotIn("[build failed]", r.stdout + r.stderr, r.stdout + r.stderr)  # Probe 1: baut ...
            self.assertNotEqual(r.returncode, 0)  # ... und scheitert (Rumpf bricht ab)
            self.assertIn("contract", r.stdout + r.stderr)

    def test_geruest_ersetzt_geaenderte_signatur_und_ergaenzt_feld(self):
        with tempfile.TemporaryDirectory() as t:
            (Path(t) / "go.mod").write_text(MOD)
            (Path(t) / "p.go").write_text("package fix\n\nimport \"time\"\n\ntype S struct{ A int }\n\n"
                                          "func F(d time.Duration) int { return int(d) }\n")
            entries = [
                {"dir": "", "pkg": "fix", "kind": "field", "recv": "S", "name": "B", "sig": "string", "imports": {}},
                {"dir": "", "pkg": "fix", "kind": "func", "recv": "", "name": "F", "sig": "func F(s string) int", "imports": {}},
            ]
            goscan.scaffold(t, entries)
            body = (Path(t) / "p.go").read_text()
            self.assertIn("B string", body)
            self.assertIn("panic(\"contract\")", body)
            r = subprocess.run(["go", "vet", "./..."], cwd=t, capture_output=True, text=True,
                               env={**os.environ, "GOFLAGS": "-mod=mod", "GOPROXY": "off", "GOTOOLCHAIN": "local"})
            self.assertEqual(r.returncode, 0, r.stderr)  # der unbenutzte Import time wurde zu _


class RelaxedVariantsTest(unittest.TestCase):
    """--allow-unexported und --allow-module-bump."""

    def phase(self, passed=(), build_failed=(), tail=""):
        return {"passed": set(passed), "failed": set(), "build_failed": list(build_failed), "output_tail": tail,
                "timed_out": False}

    def test_variantennamen(self):
        self.assertEqual([c.variant_name(), c.variant_name(True), c.variant_name(False, True), c.variant_name(True, True)],
                         ["strict", "unexported", "bump", "relaxed"])

    def test_bump_macht_klasse_i_zu_ii_nur_mit_schalter(self):
        names = {("m/a", "TestNew")}
        merge = self.phase(["m/a::TestNew"])
        base = self.phase(build_failed=["m/a"], tail="no required module provides package x")
        r = f2p.decide("I", merge, base, None, names, set(), gomod_changed=True)
        self.assertEqual((r["class"], r["reasons"]), ("III", ["abhängigkeit_fehlt"]))
        r = f2p.decide("I", merge, base, self.phase(build_failed=["m/a"]), names, set(), True, allow_bump=True)
        self.assertEqual(r["reasons"], ["vertragsprobe_gerüst_baut_nicht"])
        r = f2p.decide("I", merge, base, self.phase(["m/a::Other"]), names, set(), True, allow_bump=True)
        self.assertEqual((r["class"], r["reasons"], r["module_bump_in_contract"]), ("II", ["vertrag_nur_modulversion"], True))
        r = f2p.decide("II", merge, base, self.phase(["m/a::Other"]), names, set(), True, allow_bump=True)
        self.assertEqual((r["class"], r["f2p_ok"]), ("II", True))
        # ohne Änderung an go.mod hilft der Schalter nicht
        r = f2p.decide("I", merge, base, None, names, set(), False, allow_bump=True)
        self.assertEqual(r["class"], "III")

    def test_bump_vertrag_nennt_go_mod_aenderung(self):
        with tempfile.TemporaryDirectory() as t:
            repo = Repo(Path(t) / "src")
            base = repo.git("rev-parse", "HEAD")
            merge = repo.pr("b", {"go.mod": MOD + "\nrequire example.org/dep v1.2.3\n", "go.sum": "x\n"})
            cand = {"base_sha": base, "merge_sha": merge, "paths": ["go.mod", "go.sum"]}
            self.assertEqual(f2p.module_files(cand), ["go.mod", "go.sum"])
            md = f2p.bump_contract_md(None, repo.root / ".git", cand)
            self.assertIn("+require example.org/dep v1.2.3", md)
            self.assertIn("## Modulversionen", md)

    def test_stichprobe_und_wiederverwendung(self):
        classified = {n: {"class": "I", "reasons": []} for n in range(1, 11)}
        cands = [{"pr": n, "position": n, "base_sha": "b", "merge_sha": "m", "paths": []} for n in range(1, 11)]
        strict = {1: {"repo": "o/r", "pr": 1, "class_static": "I", "class": "I", "f2p_ok": True, "reasons": [], "seconds": 5}}
        calls = []

        def fake(slug, cd, cres, entries, slot, runner=None, allow_bump=False, siblings=None):
            calls.append(cd["pr"])
            return {"repo": slug, "pr": cd["pr"], "class_static": "I", "class": "I", "f2p_ok": True, "reasons": [], "seconds": 1}

        with tempfile.TemporaryDirectory() as t, mock.patch.dict(os.environ, {"BENCH_PRIVATE": t}), \
                mock.patch.object(f2p, "check_candidate", fake), mock.patch.object(f2p, "warm_modules"):
            res = f2p.run("o/r", cands, classified, variant="relaxed", jobs=2, sample=4, seed=7, reuse=strict)
            first = sorted(res)
            calls.clear()
            res2 = f2p.run("o/r", cands, classified, variant="relaxed", jobs=2, sample=4, seed=7, reuse=strict)
            self.assertEqual(sorted(res2), first)  # fester Seed: dieselbe Stichprobe
            self.assertEqual(len(first), 4)
            self.assertNotIn(1, calls)  # Kandidat 1 kommt aus der strengen Variante, falls gezogen
            if 1 in first:
                self.assertEqual(res[1]["reused_from"], "strict")
            meta = json.loads((Path(t) / "r" / "f2p.relaxed.meta.json").read_text())
            self.assertEqual((meta["geprüft"], meta["kandidaten_i_ii"]), (4, 10))
            rep = pipeline.count_report("o/r", cands, {n: {"class": "I", "f2p_ok": True, "reasons": [], "static": {"class": "I"}}
                                                       for n in first}, [{"class": "I", "layer": "lokal"}] * 4, "relaxed", meta)
            self.assertEqual(rep["hochrechnung"]["aufgaben_geschätzt"], 10)


@unittest.skipUnless(HAVE_GO, "go fehlt")
class UnexportedContractTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.mkdtemp(prefix="replay-unexp-")
        r = Repo(Path(cls.tmp) / "src")
        cls.sha = r.pr("u", {
            "fix.go": "package fix\n\nfunc Old() int { return 1 }\n\ntype box struct{ n int }\n\nfunc newBox(n int) *box { return &box{n: n} }\n",
            "u_test.go": "package fix\n\nimport \"testing\"\n\nfunc TestU(t *testing.T) {\n\tif newBox(2).n != 2 {\n\t\tt.Fatal(\"x\")\n\t}\n}\n"})
        cls.mirror = r.mirror(Path(cls.tmp) / "m.git")
        base = c.parents(cls.mirror, cls.sha)[0]
        _, _, nontest, tests = candidates.size_of(c.changed_files(cls.mirror, base, cls.sha))
        cls.cand = {"repo": "o/r", "pr": 1, "merge_sha": cls.sha, "base_sha": base, "paths": nontest, "test_files": tests}

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp, ignore_errors=True)

    def test_streng_iii_locker_ii_mit_geruest(self):
        with tempfile.TemporaryDirectory() as t:
            res, _ = classify.classify_candidate(self.mirror, self.cand, t)
        self.assertEqual((res["class"], res["reasons"]), ("III", ["nicht_exportierte_bezeichner"]))
        with tempfile.TemporaryDirectory() as t:
            res, entries = classify.classify_candidate(self.mirror, self.cand, t, allow_unexported=True)
        self.assertEqual(res["class"], "II", res)
        self.assertEqual(res["unexported_in_contract"], 1)
        self.assertIn("type box struct", res["contract_md"])  # der Typ aus der Signatur gehört dazu
        self.assertIn("func newBox(n int) *box", res["contract_md"])
        with tempfile.TemporaryDirectory() as t:
            tree = Path(t) / "tree"
            goscan.export_tree(self.mirror, self.cand["base_sha"], tree)
            f2p.overlay(self.mirror, self.sha, tree, ["u_test.go"])
            env = {**os.environ, "GOFLAGS": "-mod=mod", "GOPROXY": "off", "GOTOOLCHAIN": "local"}
            go = lambda: subprocess.run(["go", "test", "./..."], cwd=tree, capture_output=True, text=True, env=env)  # noqa: E731
            r0 = go()
            self.assertIn("undefined", r0.stdout + r0.stderr)
            goscan.scaffold(tree, entries)
            r1 = go()
            out = r1.stdout + r1.stderr
            self.assertNotIn("[build failed]", out, out)
            self.assertIn("contract", out)


class TasksFilesTest(unittest.TestCase):
    """`tasks` aus vorgefertigten privaten Dateien: Felder, Reihenfolge, Zählbericht."""

    def test_tasks_jsonl_und_bericht(self):
        with tempfile.TemporaryDirectory() as t, mock.patch.dict(os.environ, {"BENCH_PRIVATE": t}):
            out = Path(t) / "r"
            (out / "texts").mkdir(parents=True)
            cands = [{"repo": "o/r", "pr": n, "base_sha": f"b{n}", "merge_sha": f"m{n}", "position": n * 10,
                      "merged_at": "2026-08-01T00:00:00Z", "paths": paths, "test_files": ["x_test.go"]}
                     for n, paths in ((1, ["a/x.go"]), (2, ["b/x.go"]), (3, ["a/y.go"]), (4, ["c/x.go"]))]
            for cd in cands:
                (out / "texts" / f"{cd['pr']}.json").write_text(json.dumps({"title": "t", "body": str(cd["pr"])}))
            c.write_jsonl(out / "candidates.jsonl", cands)
            classified = [{"repo": "o/r", "pr": 1, "class": "I", "reasons": []},
                          {"repo": "o/r", "pr": 2, "class": "II", "reasons": [], "contract_sha256": "abc"},
                          {"repo": "o/r", "pr": 3, "class": "I", "reasons": []},
                          {"repo": "o/r", "pr": 4, "class": "III", "reasons": ["nicht_exportierte_bezeichner"]}]
            c.write_jsonl(out / "classified.strict.jsonl", classified)
            c.write_jsonl(out / "f2p.strict.jsonl", [
                {"pr": 1, "class": "I", "f2p_ok": True, "reasons": [], "f2p": ["p::T1"]},
                {"pr": 2, "class": "II", "f2p_ok": True, "reasons": [], "f2p": ["p::T2", "p::T3"]},
                {"pr": 3, "class": "III", "f2p_ok": False, "reasons": ["kein_fail_to_pass"], "f2p": []}])
            a = Namespace(repo="o/r", only=None, limit=0, variant=None, allow_unexported=False, allow_module_bump=False)
            pipeline.layer(a)
            pipeline.tasks(a)
            rows = c.read_jsonl(out / "tasks.strict.jsonl")
            self.assertEqual([(r["pr"], r["position"], r["class"], r["layer"]) for r in rows],
                             [(1, 1, "I", "lokal"), (2, 2, "II", "lokal")])
            for key in ("repo", "pr", "base", "merge", "position", "class", "layer", "task_text_sha256", "contract_sha256"):
                self.assertIn(key, rows[0])
            self.assertIsNone(rows[0]["contract_sha256"])
            self.assertEqual(rows[1]["contract_sha256"], "abc")
            self.assertEqual(rows[1]["f2p_tests"], 2)
            rep = json.loads((out / "report.strict.json").read_text())
            self.assertEqual(rep["variante"], "strict")
            self.assertEqual(rep["je_klasse"], {"I": 1, "II": 1})
            self.assertFalse(rep["ziel_erreicht"])
            self.assertEqual(rep["gründe_klasse_iii"], {"nicht_exportierte_bezeichner": 1, "kein_fail_to_pass": 1})

    def test_cli_lehnt_unbekannte_schritte_und_repo_ohne_besitzer_ab(self):
        from replay import tasks
        with self.assertRaises(SystemExit), mock.patch("sys.stderr"):
            tasks.main(["unbekannt", "--repo", "o/r"])
        with self.assertRaises(SystemExit):
            c.repo_name("ohne-besitzer")
        self.assertEqual(c.repo_name("o/r"), "r")


def tearDownModule():
    shutil.rmtree(_PRIVATE, ignore_errors=True)


if __name__ == "__main__":
    unittest.main()
