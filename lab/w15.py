#!/usr/bin/env python3
# lab/sw W15 (SW-RESULTS.md, W15): reads the outputs lab/w15.sh leaves in its directory and W12's own lines, prints the
# tables the rule reports and judges its clauses 1 to 6. Usage: w15.py <w15 dir> <w12 dir>. The w15 dir holds what
# lab/w15.sh writes: progress.txt, base.txt, code-*.txt and vet-tfregrow.txt (step 0); the sights (step 1); the
# equality and correctness runs (steps 2 and 3); w13/ (step 4); the probe's a-*.txt, join.txt, b-*.txt, brace-*.txt
# and bnocas2-*.txt (step 5). The w12 dir holds a-default.txt, a-drip.txt and b-drip.txt, W12's lines; W13's own
# reading, for its table, is read from the w13 directory beside it. A line's build, seed and delay come from its
# fields, never from its file's name; only the kind of a leg B run (with CAS2, under -race, under TF_NOCAS2) comes from
# its file's name, since its lines share every field. A clause with nothing to read is NOTHING READ, and one read on
# part of its list NOTHING READ (in part): never a pass. Clause 5 is read only where clauses 1 to 4 and 6 hold, else
# it is NOT READ. Every mean and error is an exact fraction of the lines' integer sums. Exits 1 if a clause does not
# hold, 2 on a usage error or a fixed list that names a check the tests do not print.
import os
import re
import sys
from collections import defaultdict
from fractions import Fraction

if len(sys.argv) != 3 or not os.path.isdir(sys.argv[1]) or not os.path.isdir(sys.argv[2]):
    print("usage: w15.py <w15 dir> <w12 dir>")
    sys.exit(2)
O, W12 = sys.argv[1], sys.argv[2]
W13R = os.path.join(os.path.dirname(os.path.abspath(W12)), "w13")

WINS = [1, 5, 15, 30, 60]
BUILDS = ("default", "tfdrip", "tfregrow")
DRIP = ("tfdrip", "tfregrow")
SEEDS = ["9,9", "2026,41", "2026,42", "2026,43", "2026,44"]
DELAYS = ["none"] + [f"{m}:{j}" for m in ("jitter", "stall") for j in (1, 10, 100, 1000)]
POINTS = [(s, d) for s in SEEDS for d in DELAYS]  # 45 a build
STALL = "stall:1000"
BAR = Fraction(1, 20)  # target 7's bar, 0.050
RECS = 240_000

# Leg B: (9,9), the nine delays; with CAS2 in three modes, three repeats, plus leg A and the owned keys once; under
# -race the shared keys once at jitter:1000, plain; under TF_NOCAS2 the shared keys in two modes, three repeats.
B_SEED = "9,9"
B_MODES = ("plain", "bg", "ct")
NOCAS2_MODES = ("plain", "bg")
REPS = 3
B_KINDS = {"b": "with CAS2", "brace": "under -race", "bnocas2": "under TF_NOCAS2"}

# --- the sights' checks, as drip_regrow_test.go and drip_regrow_cut_test.go name them -----------------------------
# Each W15 case line names t.Name() and the check; realignModes runs a subtest per mode, cas2 then hold (this machine
# has CMPXCHG16B), so the mode is in the name.
MODES = ("cas2", "hold")
NEXT_CASES = ["valid-in-order", "valid-gap-11", "valid-behind-in-unit", "valid-earlier-unit-behind",
              "bare-marker-gap-0", "bare-marker-gap-1", "bare-marker-gap-5", "bare-marker-gap-10",
              "marker-stays-in-field", "marker-reaches-bit-11", "marker-passes-bit-11", "marker-10-gap-10",
              "regrowing-gap-11", "regrowing-earlier-unit-behind", "regrowing-behind-in-unit",
              "nothing-in-order", "nothing-gap-11", "nothing-behind-in-unit", "nothing-earlier-unit-behind",
              "nothing-restart", "nothing-restart-then-push-1", "nothing-restart-then-push-2", "nothing-restart-then-push-3"]
SIGHT_CHECKS = ["layout", "dead"] + [f"push-{i}" for i in range(1, 7)] + ["in-order", "count"]
RACE_CHECKS = {"valid": ["layout", "inhook", "retried", "words", "log", "answers"],
               "regrowing": ["layout", "restart", "inhook", "retried", "words", "log", "answers"],
               "promote": ["layout", "inhook", "filled", "promoted", "words", "log", "answers"]}
MOVED_CHECKS = ["layout", "inhook", "retried", "picked", "moved", "words", "log", "answers"]
RECALL_CHECKS = ["layout", "pushed", "evicted", "victim", "restored", "state", "log", "answers"]
CUT_CASES = ["valid-all-ones", "valid-field-0", "valid-field-1", "valid-mixed", "regrowing-marker-4-codes",
             "regrowing-marker-4-no-codes", "regrowing-marker-1", "regrowing-marker-10-all-codes", "bare-marker", "nothing"]
HOLDLOOP_CHECKS = ["setup", "cut", "field", "last"]
READ_CHECKS = ["layout", "parked", "handshake", "retried", "straddle", "pairing"]
READBOUND_CHECKS = ["setup", "pushes", "calls", "returned"]
READABSENT_CHECKS = ["absent", "evicted", "stash"]
DRIP_TESTS = ["TestDripRegrowNext", "TestDripRegrowSight", "TestDripRegrowRace", "TestDripRegrowMoved", "TestDripRegrowRecall"]
CUT_TESTS = ["TestDripRegrowCut", "TestDripRegrowHoldLoop", "TestDripRegrowRead", "TestDripRegrowReadBound",
             "TestDripRegrowReadAbsent"]


def case_names(regrowing, cut):
    # the case lines a run prints: drip_regrow_test.go's (its regrowing race variant where regrowOn is true: the head's
    # tfregrow build, and e46c0d6's with the stub), and with cut drip_regrow_cut_test.go's (tfdrip,tfregrow alone)
    n = [f"TestDripRegrowNext/{c}" for c in NEXT_CASES] + [f"TestDripRegrowSight/{c}" for c in SIGHT_CHECKS]
    for v, cs in RACE_CHECKS.items():
        if v != "regrowing" or regrowing:
            n += [f"TestDripRegrowRace/{v}/{m}/{c}" for m in MODES for c in cs]
    n += [f"TestDripRegrowMoved/{m}/{c}" for m in MODES for c in MOVED_CHECKS]
    n += [f"TestDripRegrowRecall/{c}" for c in RECALL_CHECKS]
    if cut:
        n += [f"TestDripRegrowCut/{c}{a}" for c in CUT_CASES for a in ("", "-again")]
        n += [f"TestDripRegrowHoldLoop/{c}" for c in HOLDLOOP_CHECKS]
        n += [f"TestDripRegrowRead/{m}/{c}" for m in MODES for c in READ_CHECKS]
        n += [f"TestDripRegrowReadBound/{c}" for c in READBOUND_CHECKS]
        n += [f"TestDripRegrowReadAbsent/{c}" for c in READABSENT_CHECKS]
    return n


E46_NAMES = case_names(True, False)  # e46c0d6 with the stub, regrowOn true: -tags tfdrip, no cut file
HEAD_DRIP = case_names(False, False)
HEAD_REGROW = case_names(True, True)

# E46_FAIL: the cases that fail on e46c0d6's library with the stub, where the mend's value differs from W4e's. Read
# from drip_regrow_test.go (TestDripRegrowNext's table pairs, the restart below it, and the sights' regrowOn branches),
# and seen so by the sight before the rule: 44 of its 97 cases.
E46_FAIL = {f"TestDripRegrowNext/{c}" for c in (
    "valid-earlier-unit-behind", "bare-marker-gap-0", "bare-marker-gap-1", "bare-marker-gap-5", "bare-marker-gap-10",
    "marker-stays-in-field", "marker-reaches-bit-11", "marker-passes-bit-11", "marker-10-gap-10",
    "regrowing-earlier-unit-behind", "regrowing-behind-in-unit", "nothing-earlier-unit-behind",
    "nothing-restart", "nothing-restart-then-push-1", "nothing-restart-then-push-2", "nothing-restart-then-push-3")}
E46_FAIL |= {f"TestDripRegrowSight/{c}" for c in ["dead"] + [f"push-{i}" for i in range(1, 7)] + ["in-order", "count"]}
E46_FAIL |= {f"TestDripRegrowRace/{v}/{m}/log" for v in ("valid", "promote") for m in MODES}
E46_FAIL |= {f"TestDripRegrowRace/regrowing/{m}/{c}" for m in MODES for c in ("restart", "inhook", "log")}
E46_FAIL |= {f"TestDripRegrowMoved/{m}/{c}" for m in MODES for c in ("words", "log", "answers")}
E46_FAIL |= {f"TestDripRegrowRecall/{c}" for c in ("state", "log", "answers")}

# SWITCH_FAIL: with lab/w15-cut.patch, TF_W15_OFF=<site> takes one part of the mend out; each must fail the checks
# named here and no other (W15 case lines; TestSlotUnitRaces' leaves, which log no case line, by go test -v's
# --- PASS / --- FAIL lines). From the design's mutation list, and seen so by the switches before the rule.
SLOT_LEAVES = [f"TestSlotUnitRaces/{r}/{m}" for r in ("demote", "stamp", "unpoint") for m in MODES]
SWITCH_FAIL = {
    "bump": ({f"TestDripRegrowRace/valid/{m}/{c}" for m in MODES for c in ("words", "log", "answers")}
             | {f"TestDripRegrowRace/regrowing/{m}/{c}" for m in MODES for c in ("words", "log")}
             | {f"TestDripRegrowMoved/{m}/{c}" for m in MODES for c in ("words", "log", "answers")}
             | {f"TestDripRegrowRead/{m}/straddle" for m in MODES},
             {f"TestSlotUnitRaces/stamp/{m}" for m in MODES}),
    "unpoint": (set(), {f"TestSlotUnitRaces/unpoint/{m}" for m in MODES}),
    "promote": ({f"TestDripRegrowRace/promote/{m}/{c}" for m in MODES for c in ("words", "log", "answers")}, set()),
    "miss": ({f"TestDripRegrowRecall/{c}" for c in ("state", "log", "answers")}, set()),
    "snap": ({f"TestDripRegrowRead/{m}/pairing" for m in MODES}
             | {f"TestDripRegrowReadBound/{c}" for c in ("calls", "returned")}, set()),
}

# The probe's sight (TestShortWindowRegrowSight): W12b's fifteen states, then the mend's eleven.
PROBE_STATES = ["1", "2", "3a", "3b", "3c", "4a", "4b", "4c", "5a", "5b", "5c", "6", "7", "8", "k8",
                "9a", "9b", "9c", "9d", "10a", "10b", "11a", "11b", "11c", "12", "13"]
PROBE_SIGHT = "TestShortWindowRegrowSight"

# --- step 0 ----------------------------------------------------------------------------------------------------
LIB = sorted("go/" + f for f in ("cuckoo.go", "drip.go", "hot.go", "register.go", "regrow_needs_drip.go",
                                  "regrow_off.go", "regrow_on.go", "slots.go", "touch.go"))
EQUAL_LABELS = ["gate-amd64-default", "gate-amd64-tfdrip", "gate-arm64-default", "gate-arm64-tfdrip",
                "shift-amd64-default", "shift-amd64-tfdrip"]
MEND_LABELS = {"mend-amd64": "amd64", "mend-arm64": "arm64"}
GUARD_LABEL = "guard-amd64-tfdrip"
GUARD_FUNC = "touch.go:(*Filter).touch"
VET_MSG = "undefined: tfregrow_needs_tfdrip"

# DIFFER_SET: the functions whose -m=2 or -S differ between the head's tfdrip and tfdrip,tfregrow builds, per arch, as
# w15-code.py names them (m2_differ: file:function; S_differ: the symbol). Read from the compiled code before the
# rule: the seven functions the mend changes (next0, bump, unpoint, promote, miss, touch, slotWords), the same set on
# both arches. None of them is inlined: slotWords costs 134 under tfdrip and 84 under tfdrip,tfregrow, above the
# inliner's budget of 80, so read and lookupStable call it and their code does not change; touch changes by its ref
# guard (touch.go:372, whose dripForget, cost 45, is inlined under tfdrip alone).
_MEND = [("drip.go", "next0"), ("register.go", "bump"), ("register.go", "unpoint"), ("hot.go", "promote"),
         ("cuckoo.go", "miss"), ("touch.go", "touch"), ("slots.go", "slotWords")]
DIFFER_SET = {a: {f"{f}:(*Filter).{n}" for f, n in _MEND} | {f"(*Filter).{n}" for f, n in _MEND}
              for a in ("amd64", "arm64")}

# --- steps 2 and 3 ---------------------------------------------------------------------------------------------
PROGRESS_KEYS = [("2a default exact", "IDENTICAL"), ("2b default digest", "IDENTICAL"),
                 ("2c tfdrip exact", "IDENTICAL to W4e's"), ("2d tfregrow exact", "IDENTICAL to tfdrip's"),
                 ("2e tfregrow digest", "IDENTICAL to tfdrip's")]
CONF_OPS = [11, 162]
UNIT_MODES = ("plain", "TF_CT=1", "TF_BG=1", "TF_NOCAS2=1")
# W4e's failing suite tests (lab/w4e/progress.txt) and TestMerge's 1 s bar there (lab/w4e/unit-plain.txt).
W4E_FAIL = {m: {"TestConformance", "TestUnitOfMatchesDivision", "TestCountsLastTouchWhole"}
            | ({"TestMerge"} if m in ("plain", "TF_NOCAS2=1") else set()) for m in UNIT_MODES}
MERGE_BAR = (1, 50202, 16537)  # window 1 s: the merged filter's count error against the single filter's
MAIN_PKG = "github.com/scooter-sensei/clepsydra/go"
RACE_TESTS = ["TestSlotUnitRaces", "TestDripRegrowRace", "TestDripRegrowMoved", "TestDripRegrowRecall", "TestDripRegrowRead"]
PUSHONCE_ROUNDS = {"pushonce.txt": 5000, "pushonce-race.txt": 500}
BGC_RUNS = {"bgc.txt": 200, "bgc-race.txt": 20}

# W13's head checks (lab/w13.py's patterns, copied: the legs, the paths and their counts, the race's classes).
LEGS = ['c1', '1', 'c2', '2', 'c3', '3', 'c4', '4', 'c5', '5', 'c6', '6', '7', '8', '9']
PLACED = ['1', '2', '4', '5']  # the history goes in, then its entry is reclaimed
WAITED = ['3', '6']            # the history waits, then its entry is reclaimed
# a log class and the push class that tells the same story, on the head: lab/w13.py's pairs less (twice, twice),
# which only 23f03b6's library gives; on the head no touch stores twice
AGREE = {('once', 'once'), ('fresh', 'fresh'), ('fresh', 'once afresh')}
PATHS = {'realign': 'once: stores 1 [realign into last 10000, flag false]',
         'stamp': 'once: stores 1 [stamp into last 10000, flag false]',
         'silent': 'none: stores 0 [], skips table 0 miss 0, silent 1,'}
PATH_COUNTS = {'calls': 48, 'once': 27, 'none': 21, 'silent': 21, 'first fresh': 3, 'stores claim': 3,
               'stores table': 22, 'stores realign': 1, 'stores stamp': 1}
W13_LEGRUNS = {'head': 'legs-head.txt', 'head-race': 'legs-head-race.txt'}
W13_RACES = {'head': ('race-head.txt', 200_000), 'head-race': ('race-head-race.txt', 20_000)}
W13_FUZZ = {'as is': 'cfuzz-head.txt', 'straggler': 'cfuzz-head-straggle.txt', 'tags 8': 'cfuzz-head-tags.txt'}
W13_MODES = ['plain', 'ConstantTime', 'Background']
W7_ROUNDS = 20_000

# --- the probe's lines -----------------------------------------------------------------------------------------
CLASSES = ("none", "dead", "grow", "clean", "off")  # a split line's classes: they partition its queries
AGES = tuple(f"age{i}" for i in range(5))
SPLIT_GROUPS = CLASSES + ("deadhot", "deadreg") + AGES
WIN_CLASSES = ("none", "dead", "clean", "off")  # the win line's groups, by tfdrip's class
WIN_GROUPS = WIN_CLASSES + ("deadhot", "deadreg") + AGES
SPLIT_INTS = ("recs", "keymism", "winmism", "exactmism", "keymism0", "winmism0", "deadmism", "growmism", "badcls")
W12_INTS = [f"{p}{w}" for p in ("es", "xs") for w in WINS] + \
    [f"{p}_{c}" for p in ("q", "x", "e") for c in ("none", "nolog", "dead", "valid")] + ["lagged", "ovl", "ovlu", "mism", "rep"]
W15_INTS = ["q_none", "q_nolog", "q_dead", "q_grow", "q_clean", "q_off", "hotdead", "lastbad", "modelmism", "clsmism",
            "qmoved", "recs"]
AUDIT_INTS = ["rep", "gates", "audited", "bad"]
INT = re.compile(r"^-?\d+$")

# The fixed lists name only checks the tests print: a name outside them is the joiner's own defect.
_bad_lists = sorted((E46_FAIL - set(E46_NAMES)) | {n for c, _ in SWITCH_FAIL.values() for n in c if n not in HEAD_REGROW}
                    | {n for _, s in SWITCH_FAIL.values() for n in s if n not in SLOT_LEAVES})
if _bad_lists:
    print(f"w15.py: the fixed lists name checks the tests do not print: {_bad_lists}")
    sys.exit(2)

missing_files = []


def read(name, base=None, quiet=False):
    # a file's lines, or None if it is not there (listed among the missing unless quiet)
    try:
        with open(os.path.join(base or O, name), encoding="utf-8", errors="replace") as f:
            return f.read().splitlines()
    except FileNotFoundError:
        if not quiet:
            missing_files.append(name)
        return None


def kv(s):
    return dict(x.split("=", 1) for x in s.split() if "=" in x)


def after(x, tag):
    return x[x.find(tag) + len(tag):]


def tagged(lines, tag):
    # the fields of every line holding tag (a go test -v prefix comes before it); tokens without an = are dropped, so a
    # line cut short parses and is judged by its missing fields (see fine)
    return [kv(after(x, tag)) for x in lines or () if tag in x]


def fine(r, ints, keys=("build", "seed", "delay")):
    try:
        for k in keys:
            r[k]
        for k in ints:
            int(r[k])
        return True
    except (KeyError, ValueError):
        return False


def I(r, k):
    return int(r[k])


def windows(r):
    # the line's five window errors as exact fractions of its integer sums; None (refused) where an exact sum is 0
    xs = [I(r, f"xs{w}") for w in WINS]
    if 0 in xs:
        return None
    return [Fraction(I(r, f"es{w}"), x) for w, x in zip(WINS, xs)]


def mean(r):
    ws = windows(r)
    return None if ws is None else sum(ws) / 5


def short(items, n=8):
    items = list(items)
    return items if len(items) <= n else items[:n] + [f"... {len(items) - n} more"]


def by_seed(items):
    # a long list of points not read, one entry a seed: "(2026,43): 40 points" beside the entries naming no seed
    seeds, rest = defaultdict(int), []
    for x in items:
        m = re.search(r"\((\d+,\d+)\)", x)
        if m:
            seeds[m.group(1)] += 1
        else:
            rest.append(x)
    return rest + [f"({s}): {n} points" for s, n in seeds.items()]


def items(s):
    # a w15-code.py list's names, split at the commas outside brackets and parentheses
    out, depth, cur = [], 0, ""
    for ch in s:
        if ch in "[(":
            depth += 1
        elif ch in "])":
            depth -= 1
        if ch == "," and depth == 0:
            out.append(cur)
            cur = ""
        else:
            cur += ch
    if cur:
        out.append(cur)
    return out


class Clause:
    def __init__(self, n, what):
        self.n, self.what = n, what
        self.fails, self.missing, self.notes, self.read = [], [], [], 0

    def status(self):
        if self.fails:
            return "FAILS"
        if not self.read:
            return "NOTHING READ"
        if self.missing:
            return "NOTHING READ (in part)"
        return "holds"

    def detail(self):
        if self.fails:
            return "; ".join(short(self.fails))
        d = "; ".join(self.notes)
        if self.missing:
            d += ("; " if d else "") + f"not read: {short(by_seed(self.missing))}"
        return d

    def line(self):
        return f"W15 clause {self.n} ({self.what}): {self.status()}: {self.detail()}"


CASE = re.compile(r"W15 case (\S+): ok=(true|false)\b")
RESULT = re.compile(r"--- (PASS|FAIL|SKIP): (\S+) \(")
PROBE = re.compile(r"W15 sight (\S+): build=(\S+) cls=(\S+) log=(\S+) model=(\S+) since=(-?\d+) hot=(\S+) ok=(\S+)")
PROBE_DONE = re.compile(r"W15 sight done: build=(\S+) states=(\d+)")
CODE = re.compile(r"W15 code: (\S+) m2=(\S+) S=(\S+) m2_differ=\[(.*)\] S_differ=\[(.*)\] added=\[(.*)\] "
                  r"added_text=\[(.*)\] added_data=\[(.*)\] calls_to_added=(\d+)\s*$")
EXIT = re.compile(r"^exit=(\d+)\s*$")
RACE_WARN = "WARNING: DATA RACE"


def results(ls):
    # every --- PASS/FAIL/SKIP line's test (any depth) and its status; a test named twice keeps a FAIL
    out = {}
    for x in ls or ():
        m = RESULT.search(x)
        if m and out.get(m.group(2)) != "FAIL":
            out[m.group(2)] = m.group(1)
    return out


CRASH = re.compile(r"^(panic:|fatal error:|exit status |signal: )|\[(build|setup) failed\]")


def panicked(ls):
    # a test binary that panicked, died (a runtime fatal error, a signal) or did not build: go test in package-list
    # mode prints no "exit status" line for tests that merely fail
    return any(CRASH.search(x) for x in ls or ())


def ended(ls, pkg=MAIN_PKG):
    # the package's result line is preceded by the bare FAIL or PASS that the test binary's m.Run prints on finishing:
    # a binary killed or crashed before it ends has no such line there
    i = [j for j, x in enumerate(ls or ()) if re.match(rf"^(ok|FAIL)\s+{re.escape(pkg)}(\s|$)", x)]
    return len(i) == 1 and i[0] > 0 and ls[i[0] - 1].strip() in ("FAIL", "PASS")


# --- the files ---------------------------------------------------------------------------------------------------
progress = read("progress.txt") or []

# leg A, three builds: W12's line and W15's per run, the done lines; and lab/w12's own lines
harness = []  # lines unreadable, outside the fixed lists or twice: clause 4's
A12, A15, ADONE = {}, {}, defaultdict(list)


def keep(store, r, ints, what):
    if not fine(r, ints):
        harness.append(f"{what} ({r.get('build', '?')}, ({r.get('seed', '?')}), {r.get('delay', '?')}) cut or unreadable, not used")
        return
    k = (r["build"], r["seed"], r["delay"])
    if k[0] not in BUILDS or (k[1], k[2]) not in POINTS:
        harness.append(f"{what} {k} is outside the fixed lists")
    elif k in store:
        harness.append(f"{what} {k} twice")
    else:
        store[k] = r


for b in BUILDS:
    ls = read(f"a-{b}.txt")
    for r in tagged(ls, "W12 run: "):
        if r.get("leg") != "A":
            harness.append(f"a-{b}.txt: a W12 line of leg {r.get('leg')}")
            continue
        keep(A12, r, W12_INTS, "W12 run")
    for r in tagged(ls, "W15 run: "):
        keep(A15, r, W15_INTS, "W15 run")
    for r in tagged(ls, "W15 done: "):
        if r.get("leg") == "a":
            ADONE[r.get("build")].append(r.get("runs"))
REF12 = {}
for name in ("a-default.txt", "a-drip.txt"):
    for r in tagged(read(name, W12), "W12 run: "):
        if "build" in r:
            REF12[(r["build"], r.get("seed"), r.get("delay"))] = r

# the join
join = read("join.txt")
SPLIT, WIN, JDONE = {}, {}, []
for r in tagged(join, "W15 split: "):
    try:
        k = (r["build"], r["seed"], r["delay"])
        if k[0] not in DRIP or (k[1], k[2]) not in POINTS:
            harness.append(f"split {k} is outside the fixed lists")
            continue
        if k in SPLIT:
            harness.append(f"split {k} twice")
            continue
        sp = {x: int(r[x]) for x in SPLIT_INTS}
        sp["X"], sp["X0"] = [int(v) for v in r["X"].split(",")], [int(v) for v in r["X0"].split(",")]
        sp["head"] = r["head"]
        sp["c"] = {g: [[int(v) for v in w.split("/")] for w in r[f"c_{g}"].split(";")] for g in SPLIT_GROUPS}
        if len(sp["X"]) != 5 or len(sp["X0"]) != 5 or any(len(ws) != 5 or any(len(w) != 6 for w in ws) for ws in sp["c"].values()):
            raise ValueError
        SPLIT[k] = sp
    except (KeyError, ValueError):
        harness.append(f"split line of {r.get('build')} ({r.get('seed')}) {r.get('delay')} cut or unreadable")
for r in tagged(join, "W15 win: "):
    try:
        k = (r["seed"], r["delay"])
        if k not in POINTS:
            harness.append(f"win {k} is outside the fixed lists")
            continue
        if k in WIN:
            harness.append(f"win {k} twice")
            continue
        wn = {g: [[int(v) for v in w.split("/")] for w in r[f"c_{g}"].split(";")] for g in WIN_GROUPS}
        if any(len(ws) != 5 or any(len(w) != 5 for w in ws) for ws in wn.values()):
            raise ValueError
        WIN[k] = wn
    except (KeyError, ValueError):
        harness.append(f"win line of ({r.get('seed')}) {r.get('delay')} cut or unreadable")
JDONE = [r.get("triples") for r in tagged(join, "W15 join done: ")]
refusals = [after(x, ".go:").split(": ", 1)[-1].strip() for x in join or () if "the triple is skipped" in x]
join_failed = "FAIL" == results(join).get("TestShortWindowRegrowJoin")

# leg B: each shared run's W12 line and, on the line after it, its audit line
B12, AUD, BDONE, BLINES = {}, {}, {}, {}
bissues, first_failed = [], []
brace_race = {}
for kind in B_KINDS:
    for fb in DRIP:
        name = f"{kind}-{fb}.txt"
        ls = read(name)
        if ls is None:
            continue
        n12, used = 0, set()
        for i, x in enumerate(ls):
            if "W15 first failed audit: " in x:
                first_failed.append(f"{name}: {after(x, 'W15 first failed audit: ').strip()}")
            if "W12 run: " in x:
                r = kv(after(x, "W12 run: "))
                if not fine(r, W12_INTS, ("build", "seed", "delay", "mode", "keys")):
                    bissues.append(f"{name}: a W12 line cut or unreadable")
                    continue
                n12 += 1
                if r["build"] != fb:
                    bissues.append(f"{name}: a W12 line of build {r['build']}")
                k = (kind, r["build"], r["seed"], r["delay"], r["mode"], r["keys"], r["rep"])
                if k in B12:
                    bissues.append(f"{name}: the W12 line {k[1:]} twice")
                B12[k] = r
                if r["keys"] != "shared":
                    continue
                nxt = ls[i + 1] if i + 1 < len(ls) else ""
                if "W15 audit: " not in nxt:
                    bissues.append(f"{name}: the shared run {k[1:]} has no audit line after it")
                    continue
                used.add(i + 1)
                a = kv(after(nxt, "W15 audit: "))
                if not fine(a, AUDIT_INTS, ("build", "seed", "delay", "mode", "nocas2")):
                    bissues.append(f"{name}: the audit line of {k[1:]} cut or unreadable")
                elif any(a[f] != r[f] for f in ("build", "seed", "delay", "mode", "rep")):
                    bissues.append(f"{name}: the audit line after {k[1:]} names another run: "
                                   f"{a['build']} ({a['seed']}) {a['delay']} {a['mode']} rep {a['rep']}")
                else:
                    AUD[(kind, a["build"], a["seed"], a["delay"], a["mode"], a["rep"])] = a
            elif "W15 audit: " in x and i not in used:
                a = kv(after(x, "W15 audit: "))
                bissues.append(f"{name}: an audit line with no shared run's W12 line before it: "
                               f"({a.get('seed')}) {a.get('delay')} {a.get('mode')} rep {a.get('rep')}")
        BLINES[(kind, fb)] = n12
        BDONE[(kind, fb)] = [(r.get("leg"), r.get("runs")) for r in tagged(ls, "W15 done: ")]
        if kind == "brace":
            brace_race[fb] = (RACE_WARN in "\n".join(ls), results(ls).get("TestShortWindowRegrow"))
REFB = {}
for r in tagged(read("b-drip.txt", W12), "W12 run: "):
    if fine(r, W12_INTS, ("build", "seed", "delay", "mode", "keys")):
        REFB[(r["delay"], r["mode"], r["keys"], r["rep"])] = r

base_ls = read("base.txt")
base = tagged(base_ls, "W15 base: ")
base_head = base[0].get("head") if len(base) == 1 else None

# --- clause 1 ----------------------------------------------------------------------------------------------------
c1 = Clause(1, "the sights: e46c0d6 fails exactly E46_FAIL, the head passes in both drip builds, each switch fails "
               "exactly its checks, the probe's sight reads every state as made in three builds")


def cases_of(ls):
    seen = defaultdict(list)
    for x in ls:
        m = CASE.search(x)
        if m:
            seen[m.group(1)].append(m.group(2) == "true")
    return seen


def judge_cases(label, ls, want, fail):
    # every name in want has one line, ok=false exactly for those in fail; a line outside want must read ok=true
    seen = cases_of(ls)
    lost = [n for n in want if n not in seen]
    twice = [n for n in want if len(seen.get(n, ())) > 1]
    passed = sorted(n for n in fail if seen.get(n) and seen[n][0])
    failed = sorted(n for n in want if n not in fail and seen.get(n) and not seen[n][0])
    extra = sorted(n for n in seen if n not in want)
    for what, xs in (("no line", lost), ("more than one line", twice), ("ok though named to fail", passed),
                     ("not ok though not named", failed)):
        if xs:
            c1.fails.append(f"{label}: {what}: {short(xs, 6)}")
    bad_extra = [n for n in extra if not all(seen[n])]
    if bad_extra:
        c1.fails.append(f"{label}: not ok, outside the list: {short(bad_extra, 6)}")
    if panicked(ls):
        c1.fails.append(f"{label}: a panic or a failed build")
    c1.notes.append(f"{label}: {len(seen)} cases, {sum(1 for v in seen.values() if not v[0])} not ok"
                    + (f", {len(extra)} outside the list" if extra else ""))
    return seen


ls = read("sight-e46.txt")
if ls is None:
    c1.missing.append("sight-e46.txt")
else:
    c1.read += 1
    judge_cases("e46c0d6", ls, E46_NAMES, E46_FAIL)
for b, want, tests in (("tfdrip", HEAD_DRIP, DRIP_TESTS), ("tfregrow", HEAD_REGROW, DRIP_TESTS + CUT_TESTS)):
    name = f"sight-head-{b}.txt"
    ls = read(name)
    if ls is None:
        c1.missing.append(name)
        continue
    c1.read += 1
    judge_cases(f"head {b}", ls, want, set())
    res = results(ls)
    notp = [t for t in tests if res.get(t) != "PASS"]
    fl = sorted(t for t, v in res.items() if v == "FAIL")
    if notp or fl:
        c1.fails.append(f"head {b}: not passed {notp}, failing {short(fl, 6)}")
for site, (fails, slots) in SWITCH_FAIL.items():
    name = f"switch-{site}.txt"
    ls = read(name)
    if ls is None:
        c1.missing.append(name)
        continue
    c1.read += 1
    judge_cases(f"switch {site}", ls, HEAD_REGROW, fails)
    res = results(ls)
    # each leaf FAIL if named, else PASS: one skipped or with no result has not passed
    off = [f"{x} {res.get(x, 'no result')}" for x in SLOT_LEAVES if res.get(x) != ("FAIL" if x in slots else "PASS")]
    if off:
        c1.fails.append(f"switch {site}: TestSlotUnitRaces leaves not as named (FAIL {sorted(slots)}, the rest PASS): {off}")
psight, pdone, ppass, pfail = defaultdict(list), defaultdict(list), defaultdict(bool), defaultdict(bool)
for b in BUILDS:
    name = f"probe-sight-{b}.txt"
    ls = read(name)
    if ls is None:
        continue
    here = set()
    for x in ls:
        m = PROBE.search(x)
        if m:
            psight[m.group(2)].append((m.group(1), m.group(8) == "true"))
            here.add(m.group(2))
        m = PROBE_DONE.search(x)
        if m:
            pdone[m.group(1)].append(int(m.group(2)))
            here.add(m.group(1))
    res = results(ls).get(PROBE_SIGHT)
    for hb in here:
        ppass[hb] = ppass[hb] or res == "PASS"
        pfail[hb] = pfail[hb] or res == "FAIL"
for b in BUILDS:
    if not psight[b] and not pdone[b]:
        c1.missing.append(f"the probe's sight in {b}")
        continue
    c1.read += 1
    names = [n for n, _ in psight[b]]
    lost = [n for n in PROBE_STATES if n not in names]
    extra = sorted({n for n in names if n not in PROBE_STATES})
    twice = sorted({n for n in names if names.count(n) > 1})
    notok = [n for n, ok in psight[b] if not ok]
    for what, xs in (("states missing", lost), ("states outside the list", extra), ("states twice", twice), ("not ok", notok)):
        if xs:
            c1.fails.append(f"probe sight {b}: {what} {xs}")
    if pdone[b] != [len(PROBE_STATES)]:
        c1.fails.append(f"probe sight {b}: done lines {pdone[b]}, want one of {len(PROBE_STATES)}")
    if not ppass[b] or pfail[b]:
        c1.fails.append(f"probe sight {b}: {PROBE_SIGHT} not passed")
    c1.notes.append(f"probe sight {b}: {len(names)} states, {len(notok)} not ok")

# --- clause 2 ----------------------------------------------------------------------------------------------------
c2 = Clause(2, "equality: the exact outputs and digests, the periodic and sustained lines, TestConformance's ops, "
               "leg A at none against swRecord in three builds and tfregrow's line tfdrip's")
for key, want in PROGRESS_KEYS:
    ln = [x for x in progress if f"{key}: " in x]
    if not ln:
        c2.missing.append(f"progress.txt's {key} line")
        continue
    c2.read += 1
    got = after(ln[-1], f"{key}: ").strip()
    if len(ln) > 1:
        c2.fails.append(f"{key}: {len(ln)} lines")
    if got != want:
        c2.fails.append(f"{key}: {got}")
robust = {}
for b in DRIP:
    ls = read(f"robust-{b}.txt")
    if ls is None:
        c2.missing.append(f"robust-{b}.txt")
        continue
    got = defaultdict(list)
    for x in ls:
        m = re.search(r"workload (periodic|sustained): (filter .*)$", x)
        if m:
            got[m.group(1)].append(m.group(2).strip())
    robust[b] = got
if len(robust) == 2:
    c2.read += 1
    for w in ("periodic", "sustained"):
        a, b = robust["tfdrip"].get(w, []), robust["tfregrow"].get(w, [])
        if len(a) != 1 or len(b) != 1:
            c2.fails.append(f"TestShortWindowRobust {w}: {len(a)} tfdrip and {len(b)} tfregrow lines, want one each")
        elif a != b:
            c2.fails.append(f"TestShortWindowRobust {w}: tfregrow's {b[0]} against tfdrip's {a[0]}")


def norm_conf(lines):
    out = []
    for s in lines:
        s = re.sub(r'\(\d+(\.\d+)?s\)', '(t)', s)
        s = re.sub(r'\t\d+(\.\d+)?s$', '\tt', s)
        out.append(s)
    return out


conf = {b: read(f"conf-{b}.txt") for b in DRIP}
if any(v is None for v in conf.values()):
    c2.missing += [f"conf-{b}.txt" for b, v in conf.items() if v is None]
else:
    c2.read += 1
    for b, ls in conf.items():
        ops = [int(m.group(1)) for x in ls for m in [re.search(r"\.\.\. (\d+) ops differ in all", x)] if m]
        if ops != CONF_OPS or results(ls).get("TestConformance") != "FAIL":
            c2.fails.append(f"TestConformance {b}: ops differing {ops}, want {CONF_OPS}, the test {results(ls).get('TestConformance')}")
    if norm_conf(conf["tfdrip"]) != norm_conf(conf["tfregrow"]):
        c2.fails.append("TestConformance prints other lines under tfregrow than under tfdrip")
for s in SEEDS:
    for b in BUILDS:
        r = A12.get((b, s, "none"))
        if r is None:
            c2.missing.append(f"leg A {b} ({s}) none")
            continue
        c2.read += 1
        if r["mism"] != "0":
            c2.fails.append(f"leg A {b} ({s}) none: mism={r['mism']} against swRecord")
    rd, rr = A12.get(("tfdrip", s, "none")), A12.get(("tfregrow", s, "none"))
    if rd and rr:
        diff = sorted(k for k in set(rd) | set(rr) if k != "build" and rd.get(k) != rr.get(k))
        if diff:
            c2.fails.append(f"leg A ({s}) none: tfregrow's W12 fields differ from tfdrip's: {short(diff, 6)}")
c2.notes.append(f"{sum(1 for k in A12 if k[2] == 'none')} leg A lines at none")

# --- clause 3 ----------------------------------------------------------------------------------------------------
c3 = Clause(3, "correctness: the suites fail W4e's and no more in both drip builds, the races, the push-once probe, "
               "TestBackgroundConcurrentCounts, the soak and fuzzer, W13's head runs, leg B's owned keys, the audit")
unit = {}
for b in DRIP:
    for m in UNIT_MODES:
        name = f"unit-{b}-{m}.txt"
        ls = read(name)
        if ls is None:
            c3.missing.append(name)
            continue
        c3.read += 1
        tops = {mm.group(1) for x in ls for mm in [re.match(r"^--- FAIL: (\S+)", x)] if mm}
        pk = [(mm.group(1), mm.group(2)) for x in ls for mm in [re.match(r"^(ok|FAIL|\?)\s+(github\.com/\S+)", x)] if mm]
        unit[b, m] = tops
        if tops != W4E_FAIL[m]:
            c3.fails.append(f"{name}: failing {sorted(tops)}, W4e's {sorted(W4E_FAIL[m])}")
        badpk = [p for st, p in pk if st == "FAIL" and p != MAIN_PKG]
        if badpk or not pk or panicked(ls) or not ended(ls):
            c3.fails.append(f"{name}: packages failing {badpk}, {len(pk)} package lines, a crash or failed build "
                            f"{panicked(ls)}, the main package's binary ran to its end {ended(ls)}")
        if "TestMerge" in tops:
            i = next(j for j, x in enumerate(ls) if x.startswith("--- FAIL: TestMerge"))
            block = []
            for x in ls[i + 1:]:
                if not x.startswith("    "):
                    break
                block.append(x)
            bars = [tuple(int(v) for v in mm.groups()) for x in block
                    for mm in [re.search(r"window (\d+)s: merged count error (\d+) over 1\.5x the single filter's (\d+)", x)] if mm]
            other = [x.strip() for x in block if re.search(r"Seen differs|Upper below the truth|evictions: the comparison|no checkpoint", x)]
            if bars != [MERGE_BAR] or other:
                c3.fails.append(f"{name}: TestMerge's bars {bars}, want the 1 s bar alone {MERGE_BAR}; other errors {other}")
for m in UNIT_MODES:
    if ("tfdrip", m) in unit and ("tfregrow", m) in unit and unit["tfdrip", m] != unit["tfregrow", m]:
        c3.fails.append(f"suites {m}: tfregrow fails {sorted(unit['tfregrow', m])}, tfdrip {sorted(unit['tfdrip', m])}")
for name, race in (("races.txt", False), ("races-race.txt", True)):
    ls = read(name)
    if ls is None:
        c3.missing.append(name)
        continue
    c3.read += 1
    res = results(ls)
    notp = [t for t in RACE_TESTS if res.get(t) != "PASS"]
    fl = sorted(t for t, v in res.items() if v == "FAIL")
    if notp or fl or panicked(ls) or (race and RACE_WARN in "\n".join(ls)):
        c3.fails.append(f"{name}: not passed {notp}, failing {short(fl, 6)}, panic {panicked(ls)}, data race {RACE_WARN in chr(10).join(ls)}")
for name, rounds in PUSHONCE_ROUNDS.items():
    ls = read(name)
    if ls is None:
        c3.missing.append(name)
        continue
    c3.read += 1
    got = [tuple(int(v) for v in mm.groups()) for x in ls
           for mm in [re.search(r"(\d+) of (\d+) keys' logs hold more events than their registers \(rounds (\d+)\)", x)] if mm]
    if len(got) != 1 or got[0][0] != 0 or got[0][2] != rounds or results(ls).get("TestDripPushOnce") != "PASS" \
            or RACE_WARN in "\n".join(ls):
        c3.fails.append(f"{name}: {got} (keys, of, rounds), want 0 keys in {rounds} rounds and a pass")
for name, runs in BGC_RUNS.items():
    got = [(r.get("runs"), r.get("fails")) for r in tagged(read(name), "W15 bgc: ")]
    if not got and name in missing_files:
        c3.missing.append(name)
        continue
    c3.read += 1
    if got != [(str(runs), "0")]:
        c3.fails.append(f"{name}: TestBackgroundConcurrentCounts {got} (runs, fails), want {runs} runs and 0 fails")
FAIL_KINDS = re.compile(r"failing answers and logs by kind: ([^;]*)")


def parse_counts(s):
    d = {}
    for item in s.split(', '):
        k, _, v = item.rpartition(' ')
        if k and v.lstrip('-').isdigit():
            d[k] = int(v)
    return d


# the soak, and the fuzzer, whose summary (W10b's part, printed in every build) must give its failing answers and
# logs by kind: a summary without them reads no failing kind
for name, test, need_kinds in (("soak-race.txt", "TestStressSoak", False), ("cfuzz-race.txt", "TestFuzzConcurrent", True)):
    ls = read(name)
    if ls is None:
        c3.missing.append(name)
        continue
    c3.read += 1
    kinds = {k: v for x in ls for mm in [FAIL_KINDS.search(x)] if mm for k, v in parse_counts(mm.group(1)).items()}
    if results(ls).get(test) != "PASS" or RACE_WARN in "\n".join(ls) or panicked(ls) or any(kinds.values()) \
            or (need_kinds and not kinds):
        c3.fails.append(f"{name}: {test} {results(ls).get(test)}, data race {RACE_WARN in chr(10).join(ls)}, crash "
                        f"{panicked(ls)}, failing kinds {({k: v for k, v in kinds.items() if v}) if kinds else 'no line'}")


# W13's head runs, read with lab/w13.py's patterns
def pclass(rest):
    c = rest.split(':', 1)[0].strip()
    if c == 'once' and re.search(r'stores 1 \[\w+ afresh', rest):
        return 'once afresh'
    return c


def parse_legs(lines):
    legs, paths = {}, {}
    for s in lines:
        m = re.search(r"W13 leg (\S+) \| (.*?) \| log (\S+) \| K's touches (\d+) \| K's touch: (.*)$", s)
        if m:
            legs[m.group(1)] = {'name': m.group(2), 'log': m.group(3), 'n': int(m.group(4)), 'touch': m.group(5),
                                'push': pclass(m.group(5))}
        m = re.search(r'W13 path (\S+)[^|]*\| (.*)$', s)
        if m:
            paths[m.group(1).rstrip(',')] = m.group(2)
    return legs, paths


def parse_race(lines):
    rounds, total, looked = {}, None, None
    for s in lines:
        m = re.search(r'W13 race: (\d+) of (\d+) rounds: log (\S+), push (.*)$', s)
        if m:
            rounds[(m.group(3), m.group(4))] = int(m.group(1))
            total = int(m.group(2))
        m = re.search(r'W11b race: (\d+) of \d+ rounds: .*K looked again (true|false)$', s)
        if m:
            looked = (looked or 0) + (int(m.group(1)) if m.group(2) == 'true' else 0)
    return rounds, total, looked


def parse_fuzz(lines):
    out = None
    for s in lines:
        m = re.search(r'(\d+) cases from seed \d+ in (\S+) \(([\d.]+) M ops/s\): .*W13: push counts: plain \{(.*?)\}; '
                      r'ConstantTime \{(.*?)\}; Background \{(.*?)\}; cases with a touch twice (\d+)', s)
        if m:
            out = {'cases': int(m.group(1)), 'took': m.group(2), 'rate': float(m.group(3)),
                   'modes': {md: parse_counts(m.group(4 + i)) for i, md in enumerate(W13_MODES)}, 'twice cases': int(m.group(7))}
    failing = [s.strip() for s in lines if re.match(r'\s*fuzzconc_test\.go:\d+: case \d+: ', s)]
    kinds = {k: v for x in lines for mm in [FAIL_KINDS.search(x)] if mm for k, v in parse_counts(mm.group(1)).items()}
    rest = [m.groups() for x in lines for m in [re.search(r"at rest, (\d+) keys' drip logs checked \((\d+) saying nothing or absent", x)] if m]
    return out, failing, kinds, rest


def expect_head(i):
    if i.startswith('c') or i in PLACED:
        return 'once'
    if i in WAITED:
        return 'fresh'
    return 'once afresh'


W13D = "w13"
w13 = {}
for r, f in W13_LEGRUNS.items():
    ls = read(os.path.join(W13D, f))
    if ls is None:
        c3.missing.append(f"w13/{f}")
        continue
    c3.read += 1
    legs, paths = parse_legs(ls)
    w13[r] = (legs, paths)
    res = results(ls)
    for i in LEGS:
        d = legs.get(i)
        if not d:
            c3.fails.append(f"W13 {r} leg {i}: no line")
            continue
        if d['n'] != 1 or d['push'] != expect_head(i) or (d['log'], d['push']) not in AGREE:
            c3.fails.append(f"W13 {r} leg {i}: {d['n']} notes, log {d['log']}, push {d['push']}, read on the head {expect_head(i)}")
        if i in PLACED and not ('skips table 1' in d['touch'] and 'missPlaced 1' in d['touch']):
            c3.fails.append(f"W13 {r} leg {i}: not missPlaced then the table's skip: {d['touch']}")
        if i in WAITED and not ('missPlaced 1' in d['touch'] and 'behind false' in d['touch']):
            c3.fails.append(f"W13 {r} leg {i}: not missPlaced, or behind: {d['touch']}")
    for p, want in PATHS.items():
        if not paths.get(p, "").startswith(want):
            c3.fails.append(f"W13 {r} path {p}: {paths.get(p)}, read on the head {want}...")
    got = parse_counts(paths.get('counts', ''))
    off = {k: v for k, v in got.items() if v != PATH_COUNTS.get(k, 0)}
    if not got or off or set(PATH_COUNTS) - set(got):
        c3.fails.append(f"W13 {r} path counts: {off or 'no line'}, read on the head {PATH_COUNTS} and 0 elsewhere")
    fl = sorted(t for t, v in res.items() if v == "FAIL")
    notp = [t for t in ('TestDripHotRestoreFresh', 'TestPushPaths', 'TestPushNames') if res.get(t) != "PASS"]
    if fl or notp or RACE_WARN in "\n".join(ls):
        c3.fails.append(f"W13 {r}: failing {short(fl, 4)}, not passed {notp}, data race {RACE_WARN in chr(10).join(ls)}")
w13race = {}
for r, (f, want) in W13_RACES.items():
    ls = read(os.path.join(W13D, f))
    if ls is None:
        c3.missing.append(f"w13/{f}")
        continue
    rounds, total, looked = parse_race(ls)
    w13race[r] = (rounds, total, looked)
    if not rounds:
        c3.fails.append(f"W13 race {r}: no lines")
        continue
    c3.read += 1
    if total != want or sum(rounds.values()) != total:
        c3.fails.append(f"W13 race {r}: {sum(rounds.values())} rounds classed of {total}, want {want}")
    for (lg, pu), n in rounds.items():
        if (lg, pu) not in AGREE:
            c3.fails.append(f"W13 race {r}: {n} rounds log {lg} beside push {pu}")
    tw = sum(n for (_, pu), n in rounds.items() if pu == 'twice')
    if tw:  # lab/w13.py's clause 4 on the head: no round's touch stores twice
        c3.fails.append(f"W13 race {r}: {tw} rounds with K's touch twice")
    if results(ls).get('TestDripHotFreshRace') != "PASS" or RACE_WARN in "\n".join(ls):
        c3.fails.append(f"W13 race {r}: TestDripHotFreshRace {results(ls).get('TestDripHotFreshRace')}, data race {RACE_WARN in chr(10).join(ls)}")
ls = read(os.path.join(W13D, "w11-head.txt"))
if ls is None:
    c3.missing.append("w13/w11-head.txt")
else:
    c3.read += 1
    res = results(ls)
    notp = [t for t in ('TestDripHotRestoreLegs', 'TestDripHotRestorePushOnce') if res.get(t) != "PASS"]
    if notp or any(v == "FAIL" for v in res.values()):
        c3.fails.append(f"W13 W11's and W4e's tests: not passed {notp}")
w7c = []
ls = read(os.path.join(W13D, "w7-head.txt"))
if ls is None:
    c3.missing.append("w13/w7-head.txt")
else:
    w7c = [m for s in ls for m in [re.search(r'W13 (\S+) build, mode (\S+), shape (\S+): push counts: (.*)$', s)] if m]
    w7r = [int(m.group(1)) for s in ls for m in [re.search(r'build, mode \S+, shape \S+: (\d+) rounds', s)] if m]
    if not w7c:
        c3.fails.append("W13 W7: no push count line")
    else:
        c3.read += 1
    for m in w7c:
        cnt = parse_counts(m.group(4))
        if cnt.get('calls', 0) == 0 or cnt.get('twice', 0):
            c3.fails.append(f"W13 W7 {m.group(2)} {m.group(3)}: calls {cnt.get('calls', 0)}, twice {cnt.get('twice', 0)}")
    if w7r != [W7_ROUNDS] or results(ls).get('TestDripConcurrentCounts') != "PASS":
        c3.fails.append(f"W13 W7: rounds {w7r}, want {W7_ROUNDS}; TestDripConcurrentCounts {results(ls).get('TestDripConcurrentCounts')}")
w13fuzz = {}
for n, f in W13_FUZZ.items():
    ls = read(os.path.join(W13D, f))
    if ls is None:
        c3.missing.append(f"w13/{f}")
        continue
    fz, failing, kinds, rest = parse_fuzz(ls)
    w13fuzz[n] = (fz, rest)
    if not fz:
        c3.fails.append(f"W13 fuzzer {n}: no summary with push counts")
        continue
    c3.read += 1
    if fz['twice cases']:
        c3.fails.append(f"W13 fuzzer {n}: {fz['twice cases']} cases with a touch twice")
    for md in W13_MODES:
        cnt = fz['modes'][md]
        if cnt.get('calls', 0) == 0:
            c3.missing.append(f"W13 fuzzer {n}, {md}: no calls")
        elif cnt.get('twice', 0):
            c3.fails.append(f"W13 fuzzer {n}, {md}: {cnt['twice']} touches twice")
    if failing or not kinds or any(kinds.values()) or RACE_WARN in "\n".join(ls) or panicked(ls) \
            or results(ls).get('TestFuzzConcurrent') != "PASS":
        c3.fails.append(f"W13 fuzzer {n}: failing case lines {len(failing)}, failing kinds {kinds or 'no line'}, "
                        f"TestFuzzConcurrent {results(ls).get('TestFuzzConcurrent')}")

# leg B: the owned keys, the audit, the hold, the -race run
for kind in B_KINDS:  # every leg B file of both drip builds: the audit's baseline and the -race run's too
    for fb in DRIP:
        if (kind, fb) not in BLINES:
            c3.missing.append(f"{kind}-{fb}.txt")
for (kind, fb), n12 in BLINES.items():
    c3.read += 1
    done = BDONE[(kind, fb)]
    leg = "b" if kind == "b" else "bshared"
    if done != [(leg, str(n12))]:
        c3.fails.append(f"{kind}-{fb}.txt: done lines {done}, {n12} W12 lines (leg {leg})")
c3.fails += bissues


def shared_keys(kind):
    if kind == "b":
        return [(d, m, str(r)) for d in DELAYS for m in B_MODES for r in range(REPS)]
    if kind == "brace":
        return [("jitter:1000", "plain", "0")]
    return [(d, m, str(r)) for d in DELAYS for m in NOCAS2_MODES for r in range(REPS)]


# every leg B line is in the fixed lists, so that no run (another seed, mode or repeat) escapes the checks below
want12, wantaud = set(), set()
for b in DRIP:
    for d in DELAYS:
        want12.add(("b", b, B_SEED, d, "plain", "-", "0"))
        want12 |= {("b", b, B_SEED, d, m, "owned", "0") for m in B_MODES}
    for kind in B_KINDS:
        for d, m, rep in shared_keys(kind):
            want12.add((kind, b, B_SEED, d, m, "shared", rep))
            wantaud.add((kind, b, B_SEED, d, m, rep))
c3.fails += [f"{k[0]} W12 line {k[1:]} is outside the fixed lists" for k in sorted(set(B12) - want12)]
c3.fails += [f"{k[0]} audit {k[1:]} is outside the fixed lists" for k in sorted(set(AUD) - wantaud)]
for b in DRIP:
    for d in DELAYS:
        for m in B_MODES:
            r = B12.get(("b", b, B_SEED, d, m, "owned", "0"))
            if r is None:
                c3.missing.append(f"leg B owned {b} {d} {m}")
            elif r["mism"] != "0":
                c3.fails.append(f"leg B owned {b} {d} {m}: mism={r['mism']} against leg A")
hold_read, hold_gap = False, []
for kind in B_KINDS:
    for d, m, rep in shared_keys(kind):
        a = AUD.get((kind, "tfregrow", B_SEED, d, m, rep))
        if a is None:
            c3.missing.append(f"{kind} tfregrow audit {d} {m} rep {rep}")
            continue
        if int(a["bad"]) != 0:
            c3.fails.append(f"{kind} tfregrow {d} {m} rep {rep}: the audit finds bad={a['bad']} of {a['audited']}")
        if int(a["audited"]) == 0:
            c3.missing.append(f"{kind} tfregrow {d} {m} rep {rep}: nothing audited")
        if kind == "bnocas2":
            if a["nocas2"] != "true":
                hold_gap.append(f"{d} {m} rep {rep} ran with CAS2 (nocas2={a['nocas2']})")
            r = B12.get((kind, "tfregrow", B_SEED, d, m, "shared", rep))
            if d != "none" and r is not None and I(r, "ovlu") > 0:
                hold_read = True
        elif a["nocas2"] != "false":
            c3.missing.append(f"{kind} tfregrow {d} {m} rep {rep}: nocas2={a['nocas2']}, the CAS2 path not read")
if any(k[0] == "bnocas2" and k[1] == "tfregrow" for k in AUD):
    if hold_gap:
        c3.missing.append(f"the hold under TF_NOCAS2: {short(hold_gap, 3)}")
    if not hold_read:
        c3.missing.append("the hold under TF_NOCAS2: ovlu 0 at every delayed run, the hold not reached")
for b, (race, res) in brace_race.items():
    if race or res == "FAIL":
        c3.fails.append(f"brace-{b}.txt: data race {race}, TestShortWindowRegrow {res}")
c3.notes.append(f"{c3.read} runs read; suites {sorted(len(v) for v in unit.values())} failing tests a file; leg B "
                f"{len(B12)} W12 lines, {len(AUD)} audits ({sum(1 for k in AUD if k[1] == 'tfregrow')} tfregrow); "
                f"the hold under TF_NOCAS2 {'reached' if hold_read else 'not reached'}")

# --- clause 4 ----------------------------------------------------------------------------------------------------
c4 = Clause(4, "the harness: the base, the compiled code and its sights, vet, 45 runs a build, W12's lines, the "
               "probe's checks 0, the join's 45 triples tied to the W12 and run lines")
if base_ls is not None:
    c4.read += 1
    if len(base) != 1:
        c4.fails.append(f"base.txt: {len(base)} base lines")
    else:
        r = base[0]
        files = items(r.get("files", "[]").strip("[]"))
        if files != LIB:
            c4.fails.append(f"base: the library files that differ from e46c0d6's are {files}, want {LIB}")
        for k, want in (("w12", "equal"), ("swsplit", "equal"), ("committed", "yes")):
            if r.get(k) != want:
                c4.fails.append(f"base: {k}={r.get(k)}")
        if not re.match(r"^[0-9a-f]{40}$", r.get("head", "")):
            c4.fails.append(f"base: head={r.get('head')}")
else:
    c4.missing.append("base.txt")
code = {}
for label in EQUAL_LABELS + list(MEND_LABELS) + [GUARD_LABEL]:
    ls = read(f"code-{label}.txt")
    if ls is None:
        c4.missing.append(f"code-{label}.txt")
        continue
    c4.read += 1
    ms = [m for x in ls for m in [CODE.search(x)] if m]
    ex = [int(m.group(1)) for x in ls for m in [EXIT.match(x)] if m]
    if len(ms) != 1 or ms[0].group(1) != label or len(ex) != 1:
        c4.fails.append(f"code-{label}.txt: {len(ms)} code lines, exit lines {ex}")
        continue
    m = ms[0]
    g = {"m2": m.group(2), "S": m.group(3), "m2_differ": items(m.group(4)), "S_differ": items(m.group(5)),
         "added": items(m.group(6)), "added_text": items(m.group(7)), "added_data": items(m.group(8)),
         "calls": int(m.group(9)), "exit": ex[0]}
    code[label] = g
    if label in EQUAL_LABELS:
        if g["m2"] != "equal" or g["S"] != "equal" or g["calls"] != 0 or g["exit"] != 0:
            c4.fails.append(f"{label}: m2={g['m2']} S={g['S']} calls_to_added={g['calls']} exit={g['exit']} "
                            f"(m2_differ {short(g['m2_differ'], 4)}, S_differ {short(g['S_differ'], 4)})")
    elif label in MEND_LABELS:
        got, want = set(g["m2_differ"]) | set(g["S_differ"]), DIFFER_SET[MEND_LABELS[label]]
        if got != want or g["exit"] != 1:
            c4.fails.append(f"{label}: differ beyond DIFFER_SET {sorted(got - want)}, not differing {sorted(want - got)}, exit={g['exit']}")
    else:
        if g["m2"] != "differ" or g["m2_differ"] != [GUARD_FUNC] or g["S"] != "equal" or g["exit"] != 1:
            c4.fails.append(f"{label}: m2={g['m2']} m2_differ={g['m2_differ']} S={g['S']} exit={g['exit']}, "
                            f"want m2 to differ in {GUARD_FUNC} alone and S equal")
ls = read("vet-tfregrow.txt")
if ls is None:
    c4.missing.append("vet-tfregrow.txt")
else:
    c4.read += 1
    msgs = sorted({re.sub(r"^.*\.go:\d+:\d+: ", "", x).strip() for x in ls if re.search(r"\.go:\d+:\d+: ", x)})
    ex = [int(m.group(1)) for x in ls for m in [EXIT.match(x)] if m]
    if msgs != [VET_MSG] or len(ex) != 1 or ex[0] == 0:
        c4.fails.append(f"go vet -tags tfregrow: exit {ex}, distinct messages {msgs}, want a failure with {VET_MSG} alone")
c4.fails += harness
for b in BUILDS:
    n12, n15 = sum(1 for k in A12 if k[0] == b), sum(1 for k in A15 if k[0] == b)
    if n12 or n15 or ADONE[b]:
        c4.read += 1
        if ADONE[b] != [str(n15)] or n12 != n15:
            c4.fails.append(f"{b}: done lines {ADONE[b]}, {n15} W15 run lines, {n12} W12 lines")
    for s, d in POINTS:
        t = f"{b} ({s}) {d}"
        r, l = A15.get((b, s, d)), A12.get((b, s, d))
        if l is None:
            c4.missing.append(f"{b} W12 ({s}) {d}")
        elif windows(l) is None:
            c4.fails.append(f"{t}: a window's exact sum is 0, the mean refused")
        if b in ("default", "tfdrip") and l is not None:
            rf = REF12.get((b, s, d))
            if rf is None:
                c4.missing.append(f"lab/w12 {b} ({s}) {d}")
            else:
                diff = [k for k in rf if INT.match(rf[k]) and l.get(k) != rf[k]]
                if diff:
                    c4.fails.append(f"{t}: W12 fields differ from lab/w12's: {short(diff, 6)}")
        if r is None:
            c4.missing.append(f"{b} W15 run ({s}) {d}")
            continue
        for k in ("lastbad", "modelmism", "clsmism", "qmoved"):
            if r[k] != "0":
                c4.fails.append(f"{t}: {k}={r[k]}")
        if I(r, "recs") != RECS:
            c4.fails.append(f"{t}: recs={r['recs']}")
        cant = {"default": ("q_dead", "q_grow", "q_clean", "q_off", "hotdead"), "tfdrip": ("q_nolog", "q_grow"),
                "tfregrow": ("q_nolog",)}[b]
        if any(r[k] != "0" for k in cant):
            c4.fails.append(f"{t}: a class the build cannot give: " + ", ".join(f"{k}={r[k]}" for k in cant if r[k] != "0"))
        if l is not None:
            same = I(r, "q_none") == I(l, "q_none") and I(r, "q_nolog") == I(l, "q_nolog") and \
                I(r, "q_dead") + I(r, "q_grow") == I(l, "q_dead") and I(r, "q_clean") + I(r, "q_off") == I(l, "q_valid")
            if not same:
                c4.fails.append(f"{t}: the W15 run's classes differ from its W12 line's")

# the join: 45 triples, none refused, each tied to the W12 and run lines
if join is None:
    c4.missing.append("join.txt")
else:
    c4.read += 1
    if refusals or join_failed:
        c4.fails += [f"the join refused: {m}" for m in refusals] or ["the join failed: --- FAIL: TestShortWindowRegrowJoin"]
    if JDONE != [str(len(WIN))]:
        c4.fails.append(f"join done lines {JDONE}, {len(WIN)} win lines")
heads = {sp["head"] for sp in SPLIT.values()}
if len(heads) > 1 or (base_head and heads and heads != {base_head}):
    c4.fails.append(f"the split lines name heads {sorted(heads)}, the base {base_head}")


def col(sp, gs, i, j):
    return sum(sp["c"][g][i][j] for g in gs)


def tot(cs, g, j):
    return sum(cs[g][i][j] for i in range(5))


for s, d in POINTS:
    t = f"({s}) {d}"
    ln = {(b, dd): A12.get((b, s, dd)) for b in BUILDS for dd in (d, "none")}
    sps = {b: SPLIT.get((b, s, d)) for b in DRIP}
    wn = WIN.get((s, d))
    if None in sps.values() or wn is None:
        runs_there = all(A15.get((b, s, dd)) for b in BUILDS for dd in (d, "none"))
        if join is not None and runs_there:
            c4.fails.append(f"{t}: no split or win line though the three builds' runs at it and at none are there: the join refused it")
        else:
            c4.missing.append(f"split {t}")
        continue
    if None in ln.values():
        c4.missing.append(f"split {t}: W12 lines to compare")
        continue
    for b, sp in sps.items():
        tb = f"{t} {b}"
        for k in ("keymism", "winmism", "exactmism", "keymism0", "winmism0", "growmism", "badcls") + (("deadmism",) if b == "tfdrip" else ()):
            if sp[k] != 0:
                c4.fails.append(f"{tb}: {k}={sp[k]}")
        if sp["recs"] != RECS:
            c4.fails.append(f"{tb}: recs={sp['recs']}")
        l, l0, dl, dl0, rn = ln[b, d], ln[b, "none"], ln["default", d], ln["default", "none"], A15.get((b, s, d))
        for i, w in enumerate(WINS):
            if sp["X"][i] != I(l, f"xs{w}") or sp["X"][i] != I(dl, f"xs{w}") or sp["X0"][i] != I(l0, f"xs{w}"):
                c4.fails.append(f"{tb}: X or X0 differs from the W12 lines' xs{w}")
            for j, name, ref in ((1, "x", sp["X"][i]), (2, "ed", I(dl, f"es{w}")), (3, "et", I(l, f"es{w}")),
                                 (4, "ed0", I(dl0, f"es{w}")), (5, "et0", I(l0, f"es{w}"))):
                if col(sp, CLASSES, i, j) != ref:
                    c4.fails.append(f"{tb}: the classes' {name} cells in window {w} sum to {col(sp, CLASSES, i, j)}, the lines give {ref}")
            for j in range(6):
                v = sp["c"]["dead"][i][j]
                if col(sp, ("deadhot", "deadreg"), i, j) != v or col(sp, AGES, i, j) != v:
                    c4.fails.append(f"{tb}: the dead cells' hot and regular parts, or their age bins, do not sum to them in window {w}")
                    break
            if sp["growmism"] == 0 and any(sp["c"][g][i][2] != sp["c"][g][i][3] for g in ("dead", "grow")):
                c4.fails.append(f"{tb}: a dead or grow cell's error is not the default build's in window {w}, though growmism is 0")
            if d == "none" and (sp["X"] != sp["X0"] or any(sp["c"][g][i][2:4] != sp["c"][g][i][4:6] for g in CLASSES)):
                c4.fails.append(f"{tb}: at none the cells at the delay and at none differ in window {w}")
        if rn is not None:
            for g, f in (("none", "q_none"), ("dead", "q_dead"), ("grow", "q_grow"), ("clean", "q_clean"),
                         ("off", "q_off"), ("deadhot", "hotdead")):
                if tot(sp["c"], g, 0) != I(rn, f):
                    c4.fails.append(f"{tb}: c_{g}'s queries {tot(sp['c'], g, 0)}, the run line's {f} {rn[f]}")
        for j, p in ((0, "q"), (1, "x"), (3, "e")):
            for gs, cl in ((("none",), "none"), (("dead", "grow"), "dead"), (("clean", "off"), "valid")):
                v = sum(tot(sp["c"], g, j) for g in gs)
                if v != I(l, f"{p}_{cl}"):
                    c4.fails.append(f"{tb}: c_{'+'.join(gs)} {p} summed over the windows is {v}, the W12 line's {p}_{cl} {l[p + '_' + cl]}")
    td = sps["tfdrip"]
    for i, w in enumerate(WINS):
        for g in WIN_GROUPS:
            if wn[g][i][:4] != [td["c"][g][i][j] for j in range(4)]:
                c4.fails.append(f"{t}: the win line's c_{g} in window {w} is not the tfdrip split line's")
                break
        er = sum(wn[g][i][4] for g in WIN_CLASSES)
        if er != I(ln["tfregrow", d], f"es{w}"):
            c4.fails.append(f"{t}: the win line's tfregrow errors in window {w} sum to {er}, its W12 line's es{w} is {ln['tfregrow', d][f'es{w}']}")
        for j in range(5):
            v = wn["dead"][i][j]
            if sum(wn[g][i][j] for g in ("deadhot", "deadreg")) != v or sum(wn[g][i][j] for g in AGES) != v:
                c4.fails.append(f"{t}: the win line's dead parts do not sum to its dead cells in window {w}")
                break
    c4.read += 1
c4.notes.append(f"{len(A12)} W12 and {len(A15)} W15 run lines, {len(SPLIT)} split and {len(WIN)} win lines, "
                f"{len(code)} code lines")

# --- clause 6 ----------------------------------------------------------------------------------------------------
c6 = Clause(6, "no harm: at each seed and delay tfregrow's mean at most tfdrip's, no window over 1.01 times tfdrip's, "
               "as exact fractions")
ties, worst = 0, None
for s, d in POINTS:
    rd, rr = A12.get(("tfdrip", s, d)), A12.get(("tfregrow", s, d))
    if rd is None or rr is None:
        c6.missing.append(f"({s}) {d}")
        continue
    wd, wr = windows(rd), windows(rr)
    if wd is None or wr is None:
        c6.missing.append(f"({s}) {d}: a window's exact sum is 0")
        continue
    c6.read += 1
    if [I(rd, f"xs{w}") for w in WINS] != [I(rr, f"xs{w}") for w in WINS]:
        c6.fails.append(f"({s}) {d}: the exact sums differ between the builds")
    md, mr = sum(wd) / 5, sum(wr) / 5
    if mr > md:
        c6.fails.append(f"({s}) {d}: mean {float(mr):.10f} over tfdrip's {float(md):.10f} by {float(mr - md):.3g}")
    ties += mr == md
    for i, w in enumerate(WINS):
        if 100 * wr[i] > 101 * wd[i]:
            times = f"{float(wr[i] / wd[i]):.5f} times" if wd[i] else "above 0, over"  # tfdrip's error 0: no ratio
            c6.fails.append(f"({s}) {d}: window {w} s error {float(wr[i]):.6f}, {times} tfdrip's {float(wd[i]):.6f}")
        elif wd[i] and (worst is None or wr[i] / wd[i] > worst[0]):
            worst = (wr[i] / wd[i], s, d, w)
c6.notes.append(f"{c6.read} points, {ties} means equal"
                + (f"; the highest window ratio {float(worst[0]):.5f} at ({worst[1]}) {worst[2]} {worst[3]} s" if worst else ""))

# --- clause 5 ----------------------------------------------------------------------------------------------------
c5 = Clause(5, "judged: with tfregrow target 7's metric at stall:1000 at most 0.050 on each of the five seeds")
got5 = []
for s in SEEDS:
    r = A12.get(("tfregrow", s, STALL))
    if r is None:
        c5.missing.append(f"({s}) {STALL}")
        continue
    m = mean(r)
    if m is None:
        c5.missing.append(f"({s}) {STALL}: a window's exact sum is 0")
        continue
    c5.read += 1
    got5.append(f"({s}) {float(m):.4f}")
    if m > BAR:
        c5.fails.append(f"({s}) {STALL}: mean {float(m):.6f} over 0.050")
if got5:
    c5.notes.append("means " + ", ".join(got5))
gate = [c.n for c in (c1, c2, c3, c4, c6) if c.status() != "holds"]

# --- tables ------------------------------------------------------------------------------------------------------
print("W15, the mend that regrows a dead drip log, and its readings")
if missing_files:
    print(f"files not found: {short(missing_files, 12)}")


def fw(f):
    return f"{float(f):.4f}"


print("\nEach build's five windows (1 5 15 30 60 s) and mean, beside target 7's bar of 0.050:")
for s in SEEDS:
    for d in DELAYS:
        for b in BUILDS:
            r = A12.get((b, s, d))
            if r is None or windows(r) is None:
                continue
            ws, m = windows(r), mean(r)
            print(f"  ({s:7}) {d:11} {b:8} " + " ".join(fw(w) for w in ws) + f" mean {fw(m)} {'<=' if m <= BAR else '> '} 0.050")


def part(sp, g, i):
    q, x, ed, et, ed0, et0 = sp["c"][g][i]
    return Fraction(ed0 - et0, 5 * sp["X0"][i]) - Fraction(ed - et, 5 * sp["X"][i])


print("\nW12b's split on tfregrow (each class's part of the loss against the default build, per window, then the sum):")
for s in SEEDS:
    for d in DELAYS:
        sp = SPLIT.get(("tfregrow", s, d))
        if sp is None or 0 in sp["X"] + sp["X0"]:
            continue
        for g in CLASSES:
            p = [part(sp, g, i) for i in range(5)]
            if any(p):
                print(f"  ({s:7}) {d:11} {g:5} " + " ".join(f"{float(v):+.6f}" for v in p) + f" | {float(sum(p)):+.6f}")

print("\nWhat tfregrow wins back on tfdrip's classes (tfdrip's error less tfregrow's, a share of the mean, per window):")
for s in SEEDS:
    for d in DELAYS:
        wn, rd = WIN.get((s, d)), A12.get(("tfdrip", s, d))
        if wn is None or rd is None or windows(rd) is None:
            continue
        xs = [I(rd, f"xs{w}") for w in WINS]
        rows = []
        for g in WIN_GROUPS:
            p = [Fraction(wn[g][i][3] - wn[g][i][4], 5 * xs[i]) for i in range(5)]
            if any(p):
                rows.append(f"    {g:7} " + " ".join(f"{float(v):+.6f}" for v in p) + f" | {float(sum(p)):+.6f}")
        if rows:
            print(f"  ({s:7}) {d}:")
            print("\n".join(rows))

print("\nDead and grow queries (tfdrip's dead; tfregrow's dead and grow):")
for s in SEEDS:
    cells = []
    for d in DELAYS:
        rd, rr = A15.get(("tfdrip", s, d)), A15.get(("tfregrow", s, d))
        cells.append(f"{d} {rd['q_dead'] if rd else '?'}/{rr['q_dead'] if rr else '?'}+{rr['q_grow'] if rr else '?'}")
    print(f"  ({s:7}) " + "  ".join(cells))

print("\nLeg B's shared keys against lab/w12/b-drip.txt (the mean of the shared runs' means at each delay) and the audits:")
for kind, what in B_KINDS.items():
    for b in DRIP:
        if (kind, b) not in BLINES:
            continue
        print(f"  {kind}-{b} ({what}):")
        for d in DELAYS:
            ks = [(dd, m, r) for dd, m, r in shared_keys(kind) if dd == d]
            if not ks:
                continue
            ours = [mean(x) for k in ks for x in [B12.get((kind, b, B_SEED, d, k[1], "shared", k[2]))] if x and windows(x)]
            ref = [mean(x) for k in ks for x in [REFB.get((d, k[1], "shared", k[2]))] if x and windows(x)]
            au = [AUD.get((kind, b, B_SEED, d, k[1], k[2])) for k in ks]
            au = [a for a in au if a]
            ov = [I(x, "ovlu") for k in ks for x in [B12.get((kind, b, B_SEED, d, k[1], "shared", k[2]))] if x]
            print(f"    {d:11} mean {fw(sum(ours) / len(ours)) if ours else '?':6} (W12's {fw(sum(ref) / len(ref)) if ref else '?':6}); "
                  f"ovlu {min(ov) if ov else '?'}-{max(ov) if ov else '?'}; audit bad {sum(I(a, 'bad') for a in au)} of "
                  f"{sum(I(a, 'audited') for a in au)} audited at {sum(I(a, 'gates') for a in au)} gates, {len(au)} runs")
for x in first_failed:
    print(f"  first failed audit, {x}")

print("\nW13's counts on the head (tfdrip,tfpush,tfregrow) beside W13's reading:")
for n, f in W13_FUZZ.items():
    ref = read(f, W13R, quiet=True)
    rf = parse_fuzz(ref)[0] if ref else None
    ours = w13fuzz.get(n, (None, None))[0]
    for md in W13_MODES:
        row = []
        for k in ("calls", "once", "none", "silent", "fresh", "twice", "bare"):
            a = ours['modes'][md].get(k, 0) if ours else '?'
            bb = rf['modes'][md].get(k, 0) if rf else '?'
            row.append(f"{k} {a} ({bb})")
        print(f"  fuzzer {n}, {md}: " + ", ".join(row))
for r, (f, _) in W13_RACES.items():
    ref = read(f, W13R, quiet=True)
    rr = parse_race(ref) if ref else ({}, None, None)
    ours = w13race.get(r, ({}, None, None))
    print(f"  race {r}: " + "; ".join(f"{n} log {lg}, push {pu}" for (lg, pu), n in sorted(ours[0].items()))
          + f" of {ours[1]}, looked again {ours[2]} (W13: " + "; ".join(f"{n} log {lg}, push {pu}" for (lg, pu), n in sorted(rr[0].items()))
          + f" of {rr[1]}, looked again {rr[2]})")
for m in w7c:
    print(f"  W7 mode {m.group(2)}, shape {m.group(3)}: {m.group(4)}")

print("\nThe fuzzer's logs checked at rest (keys' logs checked, of them saying nothing or absent):")
for n, (fz, rest) in w13fuzz.items():
    print(f"  {n}: {', '.join(f'{a} ({b})' for a, b in rest) or 'no line'}")
ls = read("cfuzz-race.txt", quiet=True)
if ls:
    print(f"  under -race, tfdrip,tfregrow: {', '.join(f'{a} ({b})' for a, b in parse_fuzz(ls)[3]) or 'no line'}")

print("\nThe compiled code:")
for label, g in code.items():
    print(f"  {label}: m2={g['m2']} S={g['S']} m2_differ={short(g['m2_differ'], 12)} S_differ={short(g['S_differ'], 12)} "
          f"added={g['added']} added_text={short(g['added_text'], 6)} calls_to_added={g['calls']} exit={g['exit']}")

print("\nRun times (leg A's secs, the mean over the seeds) and the runner's steps:")
for b in BUILDS:
    row = []
    for d in DELAYS:
        v = [float(A15[b, s, d]["secs"]) for s in SEEDS if (b, s, d) in A15 and re.match(r"^\d+(\.\d+)?$", A15[b, s, d].get("secs", ""))]
        row.append(f"{d} {sum(v) / len(v):.1f}" if v else f"{d} ?")
    print(f"  {b:8} " + " ".join(row))
for x in progress:
    if re.search(r"\] (\d+: done|W15: exit)", x):
        print(f"  {x.strip()}")

# --- the clauses -------------------------------------------------------------------------------------------------
print()
for c in (c1, c2, c3, c4):
    print(c.line())
if gate:
    print(f"W15 clause 5 ({c5.what}): NOT READ: clauses {gate} do not hold; the failing clause is read against the code "
          f"first; as read: {c5.status()}: {c5.detail()}")
else:
    print(c5.line())
print(c6.line())
sys.exit(0 if not gate and c5.status() == "holds" else 1)
