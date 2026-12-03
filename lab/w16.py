#!/usr/bin/env python3
# lab/sw W16 (SW-RESULTS.md, W16): reads the launches lab/w16.sh leaves in its directory, prints the map of each guard
# against each check, each check's reach and time, and judges W16's clauses 1 to 4. Usage: w16.py <w16 dir> <lab dir>.
# The w16 dir holds a directory a launch: code (vet.txt, code-gate-*.txt, code-control-*.txt), control-drip,
# control-regrow and the ten switches (progress.txt, sight.txt, each check's file, reach/<check>.txt); the lab dir is
# the clone's lab/, whose w15/*-<build>.txt, w4e/exact-drip.txt and w12/a-drip.txt are the controls' references. W15's
# parsers and criteria are copied from lab/w15.py, not imported. A check is read only once its keyed line is in
# progress.txt: a check without one is not run (running, or its launch died), never read from a file mid-run. A
# check's reach is the sum over the processes of its reach file of each one's end line, or its last line where it died
# (a pid seen again after its end line, or whose counts fall, is another process), with the end lines its output
# carries where the reach file lacks them; a reach file with no process line is no reach, never reach 0. A failure's
# reach is its own process's, named by the W16 start line of its output; in the bgc loop a run that died is never given
# a process with an end line, and its reach is lab/w16.sh's read where the runner logged one. Leg A's W12 lines that are
# unreadable, twice, outside the fixed lists or of another leg leave its point not read, never failed. A switch's
# check catches its guard where it fails by W15's
# criterion with its failing process's reach above 0 and the same check holds in the control; tfbench -exact, which
# has no reach file, catches by differing from the control's. A failure with reach 0 is no catch, and is named to be
# read against the code. A run cut by its cap or by go test's -timeout, a check with no reach line, a failure whose
# process left no reach line, and a run without its own lines (where it is no catch) make that point NOT READ, never a
# catch: clause 3 names it, NOTHING READ (in part), and clause 4 reads the other points. A guard caught by a read point
# holds; one caught by none, with a point not read, is NOTHING READ (in part); unreached and blind are read only where
# every point of the guard was. Clause 4 is barred, NOT READ, for a switch whose sight (clause 1) does not hold, whose
# control fails a check (clause 2), or which a defect of the harness touches (clause 3 FAILS: a gate's code not equal,
# gofmt not clean, go vet not clean in a set, a refusal without its one message, a control's differ set other than the
# rule's, two heads, an own name in a counted run, W16 lines of another switch, a trial launch: overrides other than
# W16_LAB naming the real clone, or progress naming a scratch clone). A switch's sight that crashes with reach above 0 is
# live; its own tests after the crash, and a sight's reach not read, are clause 1's soft misses: NOTHING READ (in
# part), barring nothing.
# A clause with nothing to read is NOTHING READ, and one read on part of its list NOTHING READ (in part): never a pass;
# a launch not present makes its clauses NOTHING READ (in part). Exits 0 if all four clauses hold, 1 if one does not, 2
# on a usage error or a fixed list that contradicts the own-test patterns.
import os
import re
import sys
from collections import defaultdict

if len(sys.argv) != 3 or not os.path.isdir(sys.argv[1]) or not os.path.isdir(sys.argv[2]):
    print("usage: w16.py <w16 dir> <lab dir>")
    sys.exit(2)
D, LAB = sys.argv[1], sys.argv[2]

# --- the launches, the switches and their own tests ----------------------------------------------------------------
SWITCHES = ["w4c", "w4d", "placed", "forget", "kill", "bump", "unpoint", "promote", "misscut", "snap"]
DRIPSW = ("forget", "kill")
REGROWSW = tuple(s for s in SWITCHES if s not in DRIPSW)
CONTROLS = ("control-drip", "control-regrow")
RUNS = CONTROLS + tuple(SWITCHES)  # the launches that run checks
LAUNCHES = ("code",) + RUNS
CTL = {s: "control-drip" if s in DRIPSW else "control-regrow" for s in SWITCHES}
OF_CTL = {"control-drip": DRIPSW, "control-regrow": REGROWSW}
SW = {L: (L if L in SWITCHES else None) for L in RUNS}
BUILD = {L: "tfdrip" if L in ("control-drip",) + DRIPSW else "tfregrow" for L in RUNS}
STEPS_ALL = "sight equal correct w13 probe"
CODE_BUILD = "default tfdrip tfdrip,tfregrow tfdrip,w16 tfdrip,tfregrow,w16"
GO = "go1.24.7"


def tags(L, push=False):
    # the launch's build tags as lab/w16.sh names them (BT, and T13 with tfpush)
    t = "tfdrip" if BUILD[L] == "tfdrip" else "tfdrip,tfregrow"
    if push:
        t = t.replace("tfdrip", "tfdrip,tfpush", 1)
    return f"{t},w16" + (f",w16{L}" if SW[L] else "")


# lab/w16.sh's own(): a switch's own tests, one pattern, the sight's -run and every counted run's -skip
_RG = "^(TestDripRegrow(Next|Sight|Race|Moved|Recall|Cut|HoldLoop|Read|ReadBound|ReadAbsent)|TestShortWindowRegrowSight)$"
_SL = "^TestSlotUnitRaces$/^(stamp|unpoint)$"
OWN = {"w4c": "^TestDripPushOnce$", "w4d": "^TestDripPushOnce$",
       "placed": "^(TestDripHotRestorePushOnce|TestDripHotRestoreLegs|TestDripHotRestoreRace|TestDripHotRestoreFresh|"
                 "TestDripHotFreshRace)$",
       "forget": "^TestDripRegrowRace$|" + _SL,
       "kill": "^(TestDripRegrowNext|TestDripRegrowSight|TestShortWindowLagClassify|TestShortWindowLagSplitSight|"
               "TestShortWindowRegrowSight)$|" + _SL,
       "bump": _RG + "|" + _SL, "unpoint": _RG + "|" + _SL, "promote": _RG, "misscut": _RG, "snap": _RG}
# the own tests by name: each must have a result in its sight (the design's guard table)
_RGN = [f"TestDripRegrow{x}" for x in ("Next", "Sight", "Race", "Moved", "Recall", "Cut", "HoldLoop", "Read", "ReadBound",
                                        "ReadAbsent")] + ["TestShortWindowRegrowSight"]
_SLN = ["TestSlotUnitRaces/stamp", "TestSlotUnitRaces/unpoint"]
OWN_NAMES = {"w4c": ["TestDripPushOnce"], "w4d": ["TestDripPushOnce"],
             "placed": ["TestDripHotRestorePushOnce", "TestDripHotRestoreLegs", "TestDripHotRestoreRace",
                        "TestDripHotRestoreFresh", "TestDripHotFreshRace"],
             "forget": ["TestDripRegrowRace"] + _SLN,
             "kill": ["TestDripRegrowNext", "TestDripRegrowSight", "TestShortWindowLagClassify",
                      "TestShortWindowLagSplitSight", "TestShortWindowRegrowSight"] + _SLN,
             "bump": _RGN + _SLN, "unpoint": _RGN + _SLN, "promote": list(_RGN), "misscut": list(_RGN), "snap": list(_RGN)}
# the checks whose tests are all their switch's own: not run (lab/w16.sh's isown)
OWN_CHECKS = {"w4c": ("pushonce", "pushonce-race"), "w4d": ("pushonce", "pushonce-race"),
              "placed": ("w13/race", "w13/race-race", "w13/w11")}
CHECK_TESTS = {"pushonce": ["TestDripPushOnce"], "pushonce-race": ["TestDripPushOnce"],
               "w13/race": ["TestDripHotFreshRace"], "w13/race-race": ["TestDripHotFreshRace"],
               "w13/w11": ["TestDripHotRestoreLegs", "TestDripHotRestorePushOnce"],
               "w13/legs": ["TestDripHotRestoreFresh", "TestPushPaths", "TestPushNames"]}


def ctl_pattern(ctl):
    # a control's sight: every switch's pattern of its build, as lab/w16.sh joins them (sort -u, then |)
    return "|".join(sorted({OWN[s] for s in OF_CTL[ctl]}))


# --- the checks: lab/w16.sh's files, the design's kinds ------------------------------------------------------------
CHECKS = [("exact", "recorded"), ("digest", "recorded"), ("robust", "recorded"), ("conf", "recorded"),
          ("unit-plain", "property"), ("unit-TF_CT=1", "property"), ("unit-TF_BG=1", "property"),
          ("unit-TF_NOCAS2=1", "property"), ("races", "fixed"), ("races-race", "fixed"), ("pushonce", "sampling"),
          ("pushonce-race", "sampling"), ("bgc", "sampling"), ("bgc-race", "sampling"), ("soak-race", "sampling"),
          ("cfuzz-race", "sampling"), ("w13/legs", "fixed"), ("w13/legs-race", "fixed"), ("w13/race", "sampling"),
          ("w13/race-race", "sampling"), ("w13/w11", "fixed"), ("w13/w7", "sampling"), ("w13/cfuzz", "sampling"),
          ("w13/cfuzz-straggle", "sampling"), ("w13/cfuzz-tags", "sampling"), ("a", "recorded"), ("b", "sampling"),
          ("brace", "sampling"), ("bnocas2", "sampling")]
KIND = dict(CHECKS)
NAMES = [c for c, _ in CHECKS]
FUZZ_LEGS = ["w13/cfuzz", "w13/cfuzz-straggle", "w13/cfuzz-tags"]
BGC = ("bgc", "bgc-race")
# not -v: the suites print a test's lines only where its package fails
NOT_V = ("exact", "digest", "unit-plain", "unit-TF_CT=1", "unit-TF_BG=1", "unit-TF_NOCAS2=1")

# the code launch: the gates (fe3dced's build against the head's) and the controls' differ sets (the head's build
# against its w16 build), in w15-code.py's naming. The control's sets are the functions that hold a counter, read from
# the code before the rule and confirmed by the code launch before it: under tfdrip the touch's and miss's counters
# (next0 holds kill's switch alone, which folds in the control); under tfdrip,tfregrow also bump's, unpoint's,
# promote's and the snapshot's.
GATE_LABELS = [f"gate-{a}-{b}" for a in ("amd64", "arm64") for b in ("default", "tfdrip", "tfregrow")]
CONTROL_LABELS = [f"control-{a}-{b}" for a in ("amd64", "arm64") for b in ("tfdrip", "tfregrow")]
_DIFF = {"tfdrip": [("touch.go", "touch"), ("cuckoo.go", "miss")],
         "tfregrow": [("touch.go", "touch"), ("cuckoo.go", "miss"), ("register.go", "bump"), ("register.go", "unpoint"),
                      ("hot.go", "promote"), ("slots.go", "slotWordsSnap")]}
CONTROL_DIFFER = {b: {f"{f}:(*Filter).{n}" for f, n in fs} | {f"(*Filter).{n}" for f, n in fs} for b, fs in _DIFF.items()}
VET_SETS = [""] + "tfpush tfdrip tfdrip,tfregrow tfdrip,tfpush tfdrip,tfpush,tfregrow".split()
for _t in ("tfdrip", "tfdrip,tfregrow"):
    VET_SETS += [f"{_t},w16", f"{_t},tfpush,w16"]
for _s in REGROWSW:
    VET_SETS += [f"tfdrip,tfregrow,w16,w16{_s}", f"tfdrip,tfpush,tfregrow,w16,w16{_s}"]
for _s in DRIPSW:
    VET_SETS += [f"tfdrip,w16,w16{_s}", f"tfdrip,tfpush,w16,w16{_s}"]
REFUSALS = {"tfregrow": "undefined: tfregrow_needs_tfdrip",
            "tfdrip,tfregrow,w16,w16bump,w16snap": "w16Off redeclared in this block",
            "tfdrip,tfregrow,w16bump": "undefined: w16_switch_needs_w16",
            "w16,w16w4c": "undefined: w16_switch_needs_tfdrip",
            "tfdrip,w16,w16bump": "undefined: w16_switch_needs_tfregrow",
            "tfdrip,tfregrow,w16,w16kill": "undefined: w16_switch_runs_under_tfdrip_alone"}

# the design's predictions, reported beside the reading, never judged
PREDICT = {"w4c": "W7 and W13's push count (twice), there and in the fuzzer; not TestBackgroundConcurrentCounts",
           "w4d": "W7 and W13's push count (twice)",
           "placed": "the fuzzer's straggler leg, by the push count (about 7 in 8); W7 never reaches it",
           "forget": "leg B's shared keys and the audit (ovlu 96 and 403 at jitter:100 and :1000)",
           "kill": "masked in a register's touch; leg A's W12 lines through hot keys: a recorded output only",
           "bump": "leg B's audit at jitter:1000, its power partial", "unpoint": "rarely or never reached: unreached or blind",
           "promote": "rarely or never reached: unreached or blind", "misscut": "rarely or never reached: unreached or blind",
           "snap": "reached in the fuzzer's shared keys, caught by none: blind"}

# --- W15's fixed lists and criteria (lab/w15.py, copied) ------------------------------------------------------------
WINS = [1, 5, 15, 30, 60]
SEEDS = ["9,9", "2026,41", "2026,42", "2026,43", "2026,44"]
DELAYS = ["none"] + [f"{m}:{j}" for m in ("jitter", "stall") for j in (1, 10, 100, 1000)]
POINTS = [(s, d) for s in SEEDS for d in DELAYS]
B_SEED = "9,9"
B_MODES = ("plain", "bg", "ct")
NOCAS2_MODES = ("plain", "bg")
REPS = 3
CONF_OPS = [11, 162]
UNIT_MODES = ("plain", "TF_CT=1", "TF_BG=1", "TF_NOCAS2=1")
W4E_FAIL = {m: {"TestConformance", "TestUnitOfMatchesDivision", "TestCountsLastTouchWhole"}
            | ({"TestMerge"} if m in ("plain", "TF_NOCAS2=1") else set()) for m in UNIT_MODES}
MERGE_BAR = (1, 50202, 16537)  # window 1 s: the merged filter's count error against the single filter's
MAIN_PKG = "github.com/scooter-sensei/clepsydra/go"
RACE_TESTS = ["TestSlotUnitRaces", "TestDripRegrowRace", "TestDripRegrowMoved", "TestDripRegrowRecall", "TestDripRegrowRead"]
PUSHONCE_ROUNDS = {"pushonce": 5000, "pushonce-race": 500}
BGC_RUNS = {"bgc": 200, "bgc-race": 20}
LEGS = ['c1', '1', 'c2', '2', 'c3', '3', 'c4', '4', 'c5', '5', 'c6', '6', '7', '8', '9']
PLACED = ['1', '2', '4', '5']  # the history goes in, then its entry is reclaimed
WAITED = ['3', '6']            # the history waits, then its entry is reclaimed
AGREE = {('once', 'once'), ('fresh', 'fresh'), ('fresh', 'once afresh')}
PATHS = {'realign': 'once: stores 1 [realign into last 10000, flag false]',
         'stamp': 'once: stores 1 [stamp into last 10000, flag false]',
         'silent': 'none: stores 0 [], skips table 0 miss 0, silent 1,'}
PATH_COUNTS = {'calls': 48, 'once': 27, 'none': 21, 'silent': 21, 'first fresh': 3, 'stores claim': 3,
               'stores table': 22, 'stores realign': 1, 'stores stamp': 1}
W13_RACE_ROUNDS = {"w13/race": 200_000, "w13/race-race": 20_000}
W13_MODES = ['plain', 'ConstantTime', 'Background']
W7_ROUNDS = 20_000
W12_INTS = [f"{p}{w}" for p in ("es", "xs") for w in WINS] + \
    [f"{p}_{c}" for p in ("q", "x", "e") for c in ("none", "nolog", "dead", "valid")] + ["lagged", "ovl", "ovlu", "mism", "rep"]
AUDIT_INTS = ["rep", "gates", "audited", "bad"]
INT = re.compile(r"^-?\d+$")
RESULT = re.compile(r"--- (PASS|FAIL|SKIP): (\S+) \(")
RUNLINE = re.compile(r"^\s*=== (RUN|PAUSE|CONT|NAME)\s+(\S+)")
CODE = re.compile(r"W15 code: (\S+) m2=(\S+) S=(\S+) m2_differ=\[(.*)\] S_differ=\[(.*)\] added=\[(.*)\] "
                  r"added_text=\[(.*)\] added_data=\[(.*)\] calls_to_added=(\d+)\s*$")
EXIT = re.compile(r"^exit=(\d+)\s*$")
RACE_WARN = "WARNING: DATA RACE"
CRASH = re.compile(r"^(panic:|fatal error:|exit status |signal: )|\[(build|setup) failed\]")
# a test binary that died while running (go 1.24 prints no exit status for one that wrote output and exited)
DIED = re.compile(r"^(panic: |fatal error: |signal: |\*\*\* Test killed)")
TIMEOUT = "panic: test timed out after"
FAIL_KINDS = re.compile(r"failing answers and logs by kind: ([^;]*)")


# --- go test's matcher (testing/match.go) ------------------------------------------------------------------------
def split_go(p):
    # splitRegexp: alternatives at a top-level |, each split into levels at a top-level /, brackets and parentheses
    # counted, a backslash's next character skipped
    alts, levels, cs, cp, i = [], [], 0, 0, 0
    while i < len(p):
        ch = p[i]
        if ch == "[":
            cs += 1
        elif ch == "]":
            cs = max(cs - 1, 0)
        elif ch == "(" and cs == 0:
            cp += 1
        elif ch == ")" and cs == 0:
            cp -= 1
        elif ch == "\\":
            i += 1
        elif ch in "/|" and cs == 0 and cp == 0:
            levels.append(p[:i])
            p, i = p[i + 1:], 0
            if ch == "|":
                alts.append(levels)
                levels = []
            continue
        i += 1
    levels.append(p)
    alts.append(levels)
    return alts


def go_match(p, name):
    # (ok, partial) as -run p takes a test's name: each level's regexp searched in the name's element at that depth,
    # deeper elements free; partial where the name has fewer elements than the pattern levels (the first matching
    # alternative decides)
    elem = name.split("/")
    for levels in split_go(p):
        if all(re.search(lv, e) for lv, e in zip(levels, elem)):
            return True, len(elem) < len(levels)
    return False, False


def is_own(sw, name):
    # the name is one -skip P leaves out: a full match (a partial one, a parent of own leaves, still runs)
    if not sw:
        return False
    ok, partial = go_match(OWN[sw], name)
    return ok and not partial


_bad_lists = [f"{s}: {n} is not own" for s, ns in OWN_NAMES.items() for n in ns if not is_own(s, n)]
_bad_lists += [f"{s}: {n} is own" for s in SWITCHES for n in ("TestSlotUnitRaces", "TestSlotUnitRaces/demote", "TestPushPaths")
               if is_own(s, n)]
_bad_lists += [f"{s}: {c} is not wholly own" for s, cs in OWN_CHECKS.items() for c in cs
               if not all(is_own(s, t) for t in CHECK_TESTS[c])]
_bad_lists += [f"{s}: {c} is wholly own but run" for s in SWITCHES for c, ts in CHECK_TESTS.items()
               if c not in OWN_CHECKS.get(s, ()) and all(is_own(s, t) for t in ts)]
if _bad_lists:
    print(f"w16.py: the fixed lists contradict the own-test patterns: {_bad_lists}")
    sys.exit(2)


# --- lab/w15.py's helpers (copied) ---------------------------------------------------------------------------------
def kv(s):
    return dict(x.split("=", 1) for x in s.split() if "=" in x)


def after(x, tag):
    return x[x.find(tag) + len(tag):]


def tagged(lines, tag):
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


def short(items, n=8):
    items = list(items)
    return items if len(items) <= n else items[:n] + [f"... {len(items) - n} more"]


def items(s):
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


def results(ls):
    # every --- PASS/FAIL/SKIP line's test (any depth) and its status; a test named twice keeps a FAIL
    out = {}
    for x in ls or ():
        m = RESULT.search(x)
        if m and out.get(m.group(2)) != "FAIL":
            out[m.group(2)] = m.group(1)
    return out


def panicked(ls):
    return any(CRASH.search(x) for x in ls or ())


def ended(ls, pkg=MAIN_PKG):
    # the package's result line preceded by the bare FAIL or PASS that m.Run prints: read on the lines less W16's,
    # since TestMain prints its end line between the two
    ls = strip16(ls)
    i = [j for j, x in enumerate(ls) if re.match(rf"^(ok|FAIL)\s+{re.escape(pkg)}(\s|$)", x)]
    return len(i) == 1 and i[0] > 0 and ls[i[0] - 1].strip() in ("FAIL", "PASS")


def norm_conf(lines):
    out = []
    for s in lines:
        s = re.sub(r'\(\d+(\.\d+)?s\)', '(t)', s)
        s = re.sub(r'\t\d+(\.\d+)?s$', '\tt', s)
        out.append(s)
    return out


def parse_counts(s):
    d = {}
    for item in s.split(', '):
        k, _, v = item.rpartition(' ')
        if k and v.lstrip('-').isdigit():
            d[k] = int(v)
    return d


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


# --- W16's lines ---------------------------------------------------------------------------------------------------
REACH_RE = re.compile(r"^W16 reach: pid=(\d+) end=([01]) off=(\S+) drip=(\S+) regrow=(\S+) push=(\S+) (.*?)\s*$")
START_RE = re.compile(r"^W16 start: pid=(\d+) off=(\S+) drip=(\S+) regrow=(\S+) push=(\S+)\s*$")
STAMP = re.compile(r"^\[(\d\d):(\d\d):(\d\d)\] (.*)$")
KEYED = re.compile(r"^(done|own|NO LINES \(.*\)|CUT \(\d+m\)|skipped: caught by \S+|A PACKAGE DID NOT BUILD|"
                   r"runs=\d+ fails=\d+|stopped at run \d+: reach \d+)$")
HEADLINE = re.compile(r"^W16 (\S+): head (\S+); build (.*?); (\S+); steps \[(.*)\]$")
SIDE = ("runs=", "stopped at run ")  # the bgc loop's keyed lines beside its done or CUT


def strip16(ls):
    return [x for x in ls or () if not x.startswith("W16 ")]


def read(path):
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            return f.read().splitlines()
    except (FileNotFoundError, NotADirectoryError):
        return None


def labref(rel):
    return read(os.path.join(LAB, rel))


def parse_reach(x):
    # a reach line's fields and its ten counts, or None if it is cut or unreadable
    m = REACH_RE.match(x)
    if not m:
        return None
    n = {}
    for tok in m.group(7).split():
        k, _, v = tok.partition("=")
        if not v.isdigit():
            return None
        n[k] = int(v)
    if list(n) != SWITCHES:
        return None
    return {"pid": m.group(1), "end": m.group(2) == "1", "off": m.group(3), "drip": m.group(4), "regrow": m.group(5),
            "push": m.group(6), "n": n}


def processes(lines):
    # the processes of a reach file, in its order: a pid's lines up to its end line; the pid seen again after its end
    # line, or with a count below its last line's, is another process (pids recur over the bgc loop's 200 runs).
    # Returns the processes (each its last line) and the lines that do not parse.
    done, cur, bad = [], {}, []
    for x in lines:
        if not x.strip():
            continue
        r = parse_reach(x)
        if r is None:
            bad.append(x[:90])
            continue
        p = cur.get(r["pid"])
        if p is not None and any(r["n"][k] < p["n"][k] for k in SWITCHES):
            done.append(cur.pop(r["pid"]))
        cur[r["pid"]] = r
        if r["end"]:
            done.append(cur.pop(r["pid"]))
    return done + list(cur.values()), bad


def merge_output(procs, ls):
    # a process's own end line in the check's output counts where the reach file lacks it (no reach file, or one
    # written without that end line): TestMain prints its end line to stdout as well. It replaces that pid's last line
    # where that line is an interim one of the same process (no count above the end line's), else it stands alone
    procs = list(procs)
    for e in (p for p in (parse_reach(x) for x in ls or () if x.startswith("W16 reach: ")) if p and p["end"]):
        if any(p["end"] and p["pid"] == e["pid"] and p["n"] == e["n"] for p in procs):
            continue
        same = [j for j, p in enumerate(procs) if not p["end"] and p["pid"] == e["pid"]
                and all(p["n"][s] <= e["n"][s] for s in SWITCHES)]
        if len(same) == 1:
            procs[same[0]] = e
        else:
            procs.append(e)
    return procs


def want_flags(L, c):
    return {"off": SW[L] or "none", "drip": "true", "regrow": "true" if BUILD[L] == "tfregrow" else "false",
            "push": "true" if c.startswith("w13/") else "false"}


def flag_issues(L, c, procs, ls):
    # the reach and start lines that do not name the launch's build: (those naming another switch, a defect of the
    # harness; those naming another drip, regrow or push build, which leave the point not read)
    w = want_flags(L, c)
    got = [{k: p[k] for k in w} for p in procs]
    got += [dict(zip(("off", "drip", "regrow", "push"), m.groups()[1:])) for x in ls or () for m in [START_RE.match(x)] if m]
    want = " ".join(f"{k}={v}" for k, v in w.items())
    off = sorted({g["off"] for g in got if g["off"] != w["off"]})
    other = sorted({" ".join(f"{k}={v}" for k, v in g.items()) for g in got if g["off"] == w["off"] and g != w})
    return ([f"W16 lines of another switch: off={short(off, 3)}, want off={w['off']}"] if off else [],
            [f"W16 lines of another build: {short(other, 2)}, want {want}"] if other else [])


def own_reach(ls, procs):
    # the counts of the process that wrote ls: its end line there, else the last line its pid (on its W16 start line)
    # left in the reach file; an output with no start line (the digest keeps its cell lines alone) is read from a reach
    # file of one process
    ends = [p for p in (parse_reach(x) for x in ls or () if x.startswith("W16 reach: ")) if p and p["end"]]
    if ends:
        return ends[-1]["n"]
    st = [m.group(1) for x in ls or () for m in [START_RE.match(x)] if m]
    if procs is None:
        return None
    if not st:
        return procs[0]["n"] if len(procs) == 1 else None
    cand = [p for p in procs if p["pid"] == st[0]]
    return cand[0]["n"] if len(cand) == 1 else None


def died(ls):
    return next((x.strip() for x in ls or () if DIED.match(x)), None)


class Progress:
    # a launch's progress.txt: its timestamped lines, and each check's keyed lines with their index among them
    def __init__(self, lines, names):
        self.lines = lines or []
        self.st, self.raw = [], []  # the timestamped lines (seconds, text), and each one's index among all lines
        for i, x in enumerate(self.lines):
            m = STAMP.match(x)
            if m:
                self.st.append((int(m.group(1)) * 3600 + int(m.group(2)) * 60 + int(m.group(3)), m.group(4)))
                self.raw.append(i)
        self.keyed = defaultdict(list)
        bounds = {0}
        for i, (_, x) in enumerate(self.st):
            for c in names:
                if x.startswith(c + ": ") and KEYED.match(x[len(c) + 2:]):
                    self.keyed[c].append((i, x[len(c) + 2:]))
                    if not x[len(c) + 2:].startswith(SIDE):
                        bounds.add(i)
            if re.match(r"^\S+: step (done|NOT DONE|not run)", x):
                bounds.add(i)
        self.bounds = sorted(bounds)

    def main(self, c):
        return [k for _, k in self.keyed.get(c, []) if not k.startswith(SIDE)]

    def side(self, c):
        return [k for _, k in self.keyed.get(c, []) if k.startswith(SIDE)]

    def time(self, c):
        # seconds from the last keyed or step line before the check's first keyed line to its last
        ks = self.keyed.get(c)
        if not ks:
            return None
        first, last = ks[0][0], ks[-1][0]
        j = max((b for b in self.bounds if b < first), default=first)
        return (self.st[last][0] - self.st[j][0]) % 86400

    def copied(self, c):
        # the run's status lines the runner copied into progress.txt (not timestamped) before the check's keyed line
        ks = self.keyed.get(c)
        if not ks:
            return []
        first = ks[0][0]
        j = max((b for b in self.bounds if b < first), default=first)
        return [x for x in self.lines[self.raw[j] + 1:self.raw[first]] if not STAMP.match(x)]

    def head(self):
        m = HEADLINE.match(self.st[0][1]) if self.st else None
        return m.groups() if m else None

    def info(self, rx):
        return [m for _, x in self.st for m in [re.match(rx, x)] if m]


# --- the launches present ------------------------------------------------------------------------------------------
present = [L for L in LAUNCHES if os.path.isdir(os.path.join(D, L))]
stray = sorted(x for x in os.listdir(D) if x not in LAUNCHES)
PROG = {L: Progress(read(os.path.join(D, L, "progress.txt")),
                    ["vet"] + [f"code-{x}" for x in GATE_LABELS + CONTROL_LABELS] if L == "code" else ["sight"] + NAMES)
        for L in present}


# --- the checks' criteria: W15's, for one launch ---------------------------------------------------------------------
def refs_of(L, c):
    # a recorded check's references: for a switch, its control's file; for a control, W15's (W4e's and W12's too
    # under tfdrip). Each is (name, lines, what is compared: all fields, or W12's integer fields as lab/w15.py has it)
    if SW[L]:
        ctl = CTL[SW[L]]
        return [(f"{ctl}'s {c}.txt", read(os.path.join(D, ctl, c + ".txt")), "all")]
    b = BUILD[L]
    if c == "exact":
        out = [(f"lab/w15/exact-{b}.txt", labref(f"w15/exact-{b}.txt"), "all")]
        return ([("lab/w4e/exact-drip.txt", labref("w4e/exact-drip.txt"), "all")] if b == "tfdrip" else []) + out
    out = [(f"lab/w15/{c}-{b}.txt", labref(f"w15/{c}-{b}.txt"), "all")]
    if c == "a" and b == "tfdrip":
        out.append(("lab/w12/a-drip.txt", labref("w12/a-drip.txt"), "int"))
    return out


def first_diff(a, b):
    a, b = [x.rstrip() for x in a], [x.rstrip() for x in b]
    for i, (x, y) in enumerate(zip(a, b)):
        if x != y:
            return f"line {i + 1}: {x[:70]!r} against {y[:70]!r}"
    return f"{len(a)} lines against {len(b)}"


def workloads(ls):
    got = defaultdict(list)
    for x in ls or ():
        m = re.search(r"workload (periodic|sustained): (filter .*)$", x)
        if m:
            got[m.group(1)].append(m.group(2).strip())
    return got


def mask_skips(s):
    # under w4c and w4d the tally follows the switch: a skips table or skips miss note cannot appear whatever is
    # stored, so it is not judged; the legs are judged by their log and push classes
    return re.sub(r"skips table \d+ miss \d+", "skips table _ miss _", s)


def judge_legs(c, ls, sw, F):
    legs, paths = parse_legs(ls)
    res = results(ls)
    mask = sw in ("w4c", "w4d")
    if not is_own(sw, "TestDripHotRestoreFresh"):  # its leg lines are TestDripHotRestoreFresh's
        for i in LEGS:
            d = legs.get(i)
            if not d:
                F.append(f"leg {i}: no line")
                continue
            if d['n'] != 1 or d['push'] != expect_head(i) or (d['log'], d['push']) not in AGREE:
                F.append(f"leg {i}: {d['n']} notes, log {d['log']}, push {d['push']}, read on the head {expect_head(i)}")
            if i in PLACED and not ((mask or 'skips table 1' in d['touch']) and 'missPlaced 1' in d['touch']):
                F.append(f"leg {i}: not missPlaced then the table's skip: {d['touch']}")
            if i in WAITED and not ('missPlaced 1' in d['touch'] and 'behind false' in d['touch']):
                F.append(f"leg {i}: not missPlaced, or behind: {d['touch']}")
    for p, want in PATHS.items():
        got = paths.get(p, "")
        if mask:
            got, want = mask_skips(got), mask_skips(want)
        if not got.startswith(want):
            F.append(f"path {p}: {paths.get(p)}, read on the head {want}...")
    got = parse_counts(paths.get('counts', ''))
    pc = dict(PATH_COUNTS)
    if mask:
        got = {k: v for k, v in got.items() if k not in ('skips table', 'skips miss')}
    off = {k: v for k, v in got.items() if v != pc.get(k, 0)}
    if not got or off or set(pc) - set(got):
        F.append(f"path counts: {off or 'no line'}, read on the head {pc} and 0 elsewhere")
    fl = sorted(t for t, v in res.items() if v == "FAIL" and not is_own(sw, t))
    notp = [t for t in CHECK_TESTS["w13/legs"] if not is_own(sw, t) and res.get(t) != "PASS"]
    if fl or notp:
        F.append(f"failing {short(fl, 4)}, not passed {notp}")


def shared_keys(kind):
    if kind == "b":
        return [(d, m, str(r)) for d in DELAYS for m in B_MODES for r in range(REPS)]
    if kind == "brace":
        return [("jitter:1000", "plain", "0")]
    return [(d, m, str(r)) for d in DELAYS for m in NOCAS2_MODES for r in range(REPS)]


def judge_legb(kind, ls, b, F, U):
    # lab/w15.py's leg B reading for one file: each shared run's W12 line and, on the line after it, its audit line.
    # W12 lines cut or unreadable, of another build, twice or outside the fixed lists, an audit line missing,
    # unreadable, naming another run or alone, and done lines that do not count the runs are the harness's (W15 read
    # them so): the point is not read where they are, never failed by them. The owned keys' mism, the audits' bad and
    # brace's result fail
    B12, AUD, n12, used = {}, {}, 0, set()
    for i, x in enumerate(ls):
        if "W12 run: " in x:
            r = kv(after(x, "W12 run: "))
            if not fine(r, W12_INTS, ("build", "seed", "delay", "mode", "keys")):
                U.append("a W12 line cut or unreadable")
                continue
            n12 += 1
            if r["build"] != b:
                U.append(f"a W12 line of build {r['build']}")
            k = (r["seed"], r["delay"], r["mode"], r["keys"], r["rep"])
            if k in B12:
                U.append(f"the W12 line {k} twice")
            B12[k] = r
            if r["keys"] != "shared":
                continue
            nxt = ls[i + 1] if i + 1 < len(ls) else ""
            if "W15 audit: " not in nxt:
                U.append(f"the shared run {k} has no audit line after it")
                continue
            used.add(i + 1)
            a = kv(after(nxt, "W15 audit: "))
            if not fine(a, AUDIT_INTS, ("build", "seed", "delay", "mode", "nocas2")):
                U.append(f"the audit line of {k} cut or unreadable")
            elif any(a[f] != r[f] for f in ("build", "seed", "delay", "mode", "rep")):
                U.append(f"the audit line after {k} names another run")
            else:
                AUD[(a["seed"], a["delay"], a["mode"], a["rep"])] = a
        elif "W15 audit: " in x and i not in used:
            U.append("an audit line with no shared run's W12 line before it")
    done = [(r.get("leg"), r.get("runs")) for r in tagged(ls, "W15 done: ")]
    leg = "b" if kind == "b" else "bshared"
    if done != [(leg, str(n12))]:
        U.append(f"done lines {done}, {n12} W12 lines (leg {leg})")
    want12 = {(B_SEED, d, m, "shared", rep) for d, m, rep in shared_keys(kind)}
    if kind == "b":
        want12 |= {(B_SEED, d, "plain", "-", "0") for d in DELAYS} | {(B_SEED, d, m, "owned", "0") for d in DELAYS for m in B_MODES}
    U += [f"W12 line {k} is outside the fixed lists" for k in sorted(set(B12) - want12)]
    if kind == "b":
        for d in DELAYS:
            for m in B_MODES:
                r = B12.get((B_SEED, d, m, "owned", "0"))
                if r is None:
                    U.append(f"owned {d} {m}")
                elif r["mism"] != "0":
                    F.append(f"owned {d} {m}: mism={r['mism']} against leg A")
    hold_read, hold_gap = False, []
    for d, m, rep in shared_keys(kind):
        a = AUD.get((B_SEED, d, m, rep))
        if a is None:
            U.append(f"audit {d} {m} rep {rep}")
            continue
        if int(a["bad"]) != 0:
            F.append(f"{d} {m} rep {rep}: the audit finds bad={a['bad']} of {a['audited']}")
        if int(a["audited"]) == 0:
            U.append(f"{d} {m} rep {rep}: nothing audited")
        if kind == "bnocas2":
            if a["nocas2"] != "true":
                hold_gap.append(f"{d} {m} rep {rep} ran with CAS2")
            r = B12.get((B_SEED, d, m, "shared", rep))
            if d != "none" and r is not None and int(r["ovlu"]) > 0:
                hold_read = True
        elif a["nocas2"] != "false":
            U.append(f"{d} {m} rep {rep}: nocas2={a['nocas2']}, the CAS2 path not read")
    if kind == "bnocas2":
        if hold_gap:
            U.append(f"the hold under TF_NOCAS2: {short(hold_gap, 3)}")
        if not hold_read:
            U.append("the hold under TF_NOCAS2: ovlu 0 at every delayed run, the hold not reached")
    if kind == "brace" and results(ls).get("TestShortWindowRegrow") == "FAIL":
        F.append("TestShortWindowRegrow FAIL")


def judge(L, c, ls):
    # (fails, unread): W15's criterion for check c in launch L, the switch's own tests and the criteria tied to them
    # left out; the recorded checks against refs_of
    sw, b = SW[L], BUILD[L]
    F, U = [], []
    res = results(ls)
    if RACE_WARN in "\n".join(ls):
        F.append("a data race")
    if c in ("exact", "digest", "robust", "conf", "a"):
        refs = refs_of(L, c)
        for name, ref, _ in refs:
            if ref is None:
                U.append(f"{name} not found")
    if c == "exact":
        for name, ref, _ in refs:
            if ref is not None and [x.rstrip() for x in ls] != [x.rstrip() for x in ref]:
                F.append(f"differs from {name}: {first_diff(ls, ref)}")
    elif c == "digest":
        cells = [x for x in ls if x.startswith("cell ")]
        if not cells:
            F.append("no cell lines")
        for name, ref, _ in refs:
            if ref is not None and cells != [x for x in ref if x.startswith("cell ")]:
                F.append(f"differs from {name}: {first_diff(cells, [x for x in ref if x.startswith('cell ')])}")
    elif c == "robust":
        got = workloads(ls)
        for w in ("periodic", "sustained"):
            if len(got[w]) != 1:
                F.append(f"{len(got[w])} {w} lines, want one")
        for name, ref, _ in refs:
            if ref is None:
                continue
            rg = workloads(ref)
            if any(len(rg[w]) != 1 for w in ("periodic", "sustained")):
                U.append(f"{name}: not one line a workload")
            elif any(got[w] != rg[w] for w in ("periodic", "sustained")):
                F.append(f"the periodic or sustained line differs from {name}'s")
    elif c == "conf":
        ops = [int(m.group(1)) for x in ls for m in [re.search(r"\.\.\. (\d+) ops differ in all", x)] if m]
        if ops != CONF_OPS or res.get("TestConformance") != "FAIL":
            F.append(f"ops differing {ops}, want {CONF_OPS}, the test {res.get('TestConformance')}")
        for name, ref, _ in refs:
            if ref is not None and norm_conf(strip16(ls)) != norm_conf(strip16(ref)):
                F.append(f"prints other lines than {name}")
    elif c.startswith("unit-"):
        m = c[5:]
        tops = {mm.group(1) for x in ls for mm in [re.match(r"^--- FAIL: (\S+)", x)] if mm and not is_own(sw, mm.group(1))}
        pk = [(mm.group(1), mm.group(2)) for x in ls for mm in [re.match(r"^(ok|FAIL|\?)\s+(github\.com/\S+)", x)] if mm]
        if tops != W4E_FAIL[m]:
            F.append(f"failing {sorted(tops)}, W4e's {sorted(W4E_FAIL[m])}")
        badpk = [p for st, p in pk if st == "FAIL" and p != MAIN_PKG]
        if badpk or not pk or panicked(ls) or not ended(ls):
            F.append(f"packages failing {badpk}, {len(pk)} package lines, a crash or failed build {panicked(ls)}, the "
                     f"main package's binary ran to its end {ended(ls)}")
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
                F.append(f"TestMerge's bars {bars}, want the 1 s bar alone {MERGE_BAR}; other errors {other}")
    elif c in ("races", "races-race"):
        tests = [t for t in RACE_TESTS if (b == "tfregrow" or t != "TestDripRegrowRead") and not is_own(sw, t)]
        notp = [t for t in tests if res.get(t) != "PASS"]
        fl = sorted(t for t, v in res.items() if v == "FAIL" and not is_own(sw, t))
        if notp or fl or panicked(ls):
            F.append(f"not passed {notp}, failing {short(fl, 6)}, a crash {panicked(ls)}")
    elif c in PUSHONCE_ROUNDS:
        got = [tuple(int(v) for v in mm.groups()) for x in ls
               for mm in [re.search(r"(\d+) of (\d+) keys' logs hold more events than their registers \(rounds (\d+)\)", x)] if mm]
        if len(got) != 1 or got[0][0] != 0 or got[0][2] != PUSHONCE_ROUNDS[c] or res.get("TestDripPushOnce") != "PASS":
            F.append(f"{got} (keys, of, rounds), want 0 keys in {PUSHONCE_ROUNDS[c]} rounds and a pass")
    elif c in ("soak-race", "cfuzz-race"):
        test = "TestStressSoak" if c == "soak-race" else "TestFuzzConcurrent"
        kinds = {k: v for x in ls for mm in [FAIL_KINDS.search(x)] if mm for k, v in parse_counts(mm.group(1)).items()}
        if res.get(test) != "PASS" or panicked(ls) or any(kinds.values()) or (c == "cfuzz-race" and not kinds):
            F.append(f"{test} {res.get(test)}, a crash {panicked(ls)}, failing kinds "
                     f"{({k: v for k, v in kinds.items() if v}) if kinds else 'no line'}")
    elif c in ("w13/legs", "w13/legs-race"):
        judge_legs(c, ls, sw, F)
    elif c in W13_RACE_ROUNDS:
        rounds, total, _ = parse_race(ls)
        want = W13_RACE_ROUNDS[c]
        if not rounds:
            F.append("no W13 race lines")
        else:
            if total != want or sum(rounds.values()) != total:
                F.append(f"{sum(rounds.values())} rounds classed of {total}, want {want}")
            for (lg, pu), n in rounds.items():
                if (lg, pu) not in AGREE:
                    F.append(f"{n} rounds log {lg} beside push {pu}")
        if res.get("TestDripHotFreshRace") != "PASS":
            F.append(f"TestDripHotFreshRace {res.get('TestDripHotFreshRace')}")
    elif c == "w13/w11":
        notp = [t for t in CHECK_TESTS[c] if not is_own(sw, t) and res.get(t) != "PASS"]
        if notp or any(v == "FAIL" and not is_own(sw, t) for t, v in res.items()):
            F.append(f"W11's and W4e's tests: not passed {notp}")
    elif c == "w13/w7":
        w7c = [m for s in ls for m in [re.search(r'W13 (\S+) build, mode (\S+), shape (\S+): push counts: (.*)$', s)] if m]
        w7r = [int(m.group(1)) for s in ls for m in [re.search(r'build, mode \S+, shape \S+: (\d+) rounds', s)] if m]
        if not w7c:
            F.append("no push count line")
        for m in w7c:
            cnt = parse_counts(m.group(4))
            if cnt.get('calls', 0) == 0 or cnt.get('twice', 0):
                F.append(f"{m.group(2)} {m.group(3)}: calls {cnt.get('calls', 0)}, twice {cnt.get('twice', 0)}")
        if w7r != [W7_ROUNDS] or res.get('TestDripConcurrentCounts') != "PASS":
            F.append(f"rounds {w7r}, want {W7_ROUNDS}; TestDripConcurrentCounts {res.get('TestDripConcurrentCounts')}")
    elif c in FUZZ_LEGS:
        fz, failing, kinds, _ = parse_fuzz(ls)
        if not fz:
            F.append("no summary with push counts")
        else:
            if fz['twice cases']:
                F.append(f"{fz['twice cases']} cases with a touch twice")
            for md in W13_MODES:
                cnt = fz['modes'][md]
                if cnt.get('calls', 0) == 0:
                    U.append(f"{md}: no calls")
                elif cnt.get('twice', 0):
                    F.append(f"{md}: {cnt['twice']} touches twice")
        if failing or not kinds or any(kinds.values()) or panicked(ls) or res.get('TestFuzzConcurrent') != "PASS":
            F.append(f"failing case lines {len(failing)}, failing kinds {({k: v for k, v in kinds.items() if v}) or kinds or 'no line'}, "
                     f"TestFuzzConcurrent {res.get('TestFuzzConcurrent')}")
    elif c == "a":
        # a W12 line of another leg or build, cut, unreadable, outside the fixed lists or twice, and done lines that do
        # not count the runs, are the harness's (W15 read them so, lab/w15.py:364-374, 1060-1063): the point is not
        # read where they are, never failed by them
        A12 = {}
        for r in tagged(ls, "W12 run: "):
            if r.get("leg") != "A":
                U.append(f"a W12 line of leg {r.get('leg')}")
                continue
            if not fine(r, W12_INTS):
                U.append(f"a W12 line ({r.get('seed', '?')}) {r.get('delay', '?')} cut or unreadable")
                continue
            k = (r["seed"], r["delay"])
            if r["build"] != b or k not in POINTS:
                U.append(f"a W12 line of {r['build']} ({k[0]}) {k[1]} outside the fixed lists")
            elif k in A12:
                U.append(f"the W12 line ({k[0]}) {k[1]} twice")
            else:
                A12[k] = r
        n15 = len(tagged(ls, "W15 run: "))
        done = [r.get("runs") for r in tagged(ls, "W15 done: ") if r.get("leg") == "a"]
        if done != [str(n15)] or len(A12) != n15:
            U.append(f"done lines {done}, {n15} W15 run lines, {len(A12)} W12 lines")
        U += [f"no W12 line at ({s}) {d}" for s, d in POINTS if (s, d) not in A12]
        F += [f"({s}) none: mism={A12[s, 'none']['mism']} against swRecord" for s in SEEDS
              if (s, "none") in A12 and A12[s, "none"]["mism"] != "0"]
        for name, ref, what in refs:
            if ref is None:
                continue
            rm = {(r.get("seed"), r.get("delay")): r for r in tagged(ref, "W12 run: ") if r.get("leg", "A") == "A"}
            diff = []
            for k, r in sorted(A12.items()):
                rf = rm.get(k)
                if rf is None:
                    U.append(f"{name} has no line at ({k[0]}) {k[1]}")
                    continue
                if what == "int":
                    d = [f for f in rf if INT.match(rf[f]) and r.get(f) != rf[f]]
                else:
                    d = [f for f in set(r) | set(rf) if f != "build" and r.get(f) != rf.get(f)]
                if d:
                    diff.append(f"({k[0]}) {k[1]} {sorted(d)[:3]}")
            if diff:
                F.append(f"W12 lines differ from {name}'s: {short(diff, 3)}")
    elif c in ("b", "brace", "bnocas2"):
        judge_legb(c, ls, b, F, U)
    return F, U


# --- each check of each launch: its keyed line, its file, its reach -------------------------------------------------
class Rec:
    def __init__(self):
        self.state = None     # own, skipped, not run, cut, unread (its lines cannot be read), read
        self.keyed = []
        self.fails, self.unread = [], []  # the criterion's: what fails, and what of it is not read
        self.reach = None     # the reach file's sums, a dict of the ten counters; None without a process line
        self.reach_why = None # why there is no reach: no reach file, or one with no process line
        self.procs = None
        self.freach = None    # the failing process's counts
        self.skipped_by = None
        self.time = None
        self.bar = []         # a defect of the harness in this check (W16 lines of another switch): clause 3 FAILS
        self.nr = []          # why the point is not read, or read only where it catches: clause 3 names it
        self.nolines = None   # the keyed NO LINES line: the run lacks its own lines
        self.crash = None
        self.files = []       # the outputs read, for the own-name check
        self.cutruns = []


def reach_of(L, c, r, ls):
    # the reach file's processes and sums, with the end lines its output carries (merge_output); with no process line
    # at all (no reach file, or one holding none) r.reach stays None and the point is not read, never reach 0. Returns
    # the lines that name another drip, regrow or push build
    rl = read(os.path.join(D, L, "reach", c.replace("/", "-") + ".txt"))
    procs, bad = processes(rl) if rl is not None else ([], [])
    if bad:
        r.nr.append(f"reach lines cut or unreadable: {short(bad, 2)}")
    procs = merge_output(procs, ls)
    off, other = flag_issues(L, c, procs, ls)
    r.bar += off
    if not procs:
        r.reach_why = "no reach file" if rl is None else "a reach file with no process line"
        return other
    r.procs = procs
    r.reach = {s: sum(p["n"][s] for p in procs) for s in SWITCHES}
    return other


def read_bgc(L, c, r, ls):
    # the bgc loop: W15's line, and where the loop stopped W16's; its failing runs' outputs; the runs cut (the runner's
    # lines, or a -test.timeout panic in a run's output). A failing run not cut, with its own reach above 0, is the catch
    sw = SW[L]
    got = [(x.get("runs", ""), x.get("fails", "")) for x in tagged(ls, "W15 bgc: ")]
    stops = [(int(m.group(1)), int(m.group(2))) for x in ls for m in [re.match(r"^W16 bgc: stopped at run (\d+): reach (\d+)\s*$", x)] if m]
    if len(got) != 1 or not all(v.isdigit() for v in got[0]):
        r.nr.append(f"the W15 bgc line: {got}")
        r.state = "unread"
        return
    runs, fails = int(got[0][0]), int(got[0][1])
    side = PROG[L].side(c)
    if f"runs={runs} fails={fails}" not in side or (stops and f"stopped at run {stops[0][0]}: reach {stops[0][1]}" not in side):
        r.nr.append(f"progress.txt's lines {side} are not {c}.txt's")
    cut = {int(m.group(1)) for m in PROG[L].info(rf"^correct: {re.escape(c)}: run (\d+): (the backstop ended it|its -test\.timeout panicked)")}
    fl = {}
    for f in os.listdir(os.path.join(D, L)):
        m = re.match(rf"^{re.escape(c)}-fail-(\d+)\.txt$", f)
        if m:
            fl[int(m.group(1))] = read(os.path.join(D, L, f)) or []
    cut |= {i for i, x in fl.items() if any(TIMEOUT in y for y in x)}
    r.files += [f"{c}-fail-{i}.txt" for i in fl]
    for x in fl.values():
        off, other = flag_issues(L, c, [], x)
        r.bar += [h for h in off if h not in r.bar]
        if other:
            r.nr.append(f"a failing run's {other[0]}")
            r.state = "unread"
            return
    if len(fl) != fails:
        r.nr.append(f"fails={fails} but {len(fl)} failing runs' outputs")
    failing = sorted(i for i in fl if i not in cut)
    r.cutruns = sorted(cut)
    # the runner's read of each failing run not cut (a switch's launch): the reach where the loop stopped, 0 where it
    # logged so; lab/w16.sh reads the run's own end line, or its pid's last line written after the run began
    runner0 = {int(m.group(1)) for m in PROG[L].info(rf"^correct: {re.escape(c)}: run (\d+) failed with reach 0$")}
    reaches = {}
    for i in failing:
        n = own_reach(fl[i], None)  # its end line in its own output
        if n is None and sw:
            # a run that died wrote no end line: its pid's last line that is not one (a process with an end line and
            # that pid is another run's, pids recurring over the loop)
            st = [m.group(1) for x in fl[i] for m in [START_RE.match(x)] if m]
            cand = [p for p in r.procs or () if st and p["pid"] == st[0] and not p["end"]]
            n = cand[0]["n"] if len(cand) == 1 else None
        if sw:
            rn = stops[0][1] if stops and stops[0][0] == i else (0 if i in runner0 else None)
            if rn is not None:
                if n is None:
                    n = {sw: rn}
                elif n[sw] != rn:
                    r.nr.append(f"run {i}: the runner read reach {rn}, its output and reach file {n[sw]}")
                    n = None
        reaches[i] = n
    if sw is None:
        if stops:
            r.fails.append(f"stopped at run {stops[0][0]} in a control")
        if cut:
            r.nr.append(f"runs {short(sorted(cut), 4)} cut")
            r.state = "cut"
            return
        if (runs, fails) != (BGC_RUNS[c], 0):
            r.fails.append(f"TestBackgroundConcurrentCounts ({runs}, {fails}) (runs, fails), want {BGC_RUNS[c]} runs and 0 fails")
        r.state = "read"
        return
    if stops:
        i = stops[0][0]
        if runs != i or i not in failing:
            r.nr.append(f"stopped at run {i}, though its output shows no failing run not cut there (runs={runs})")
    elif runs != BGC_RUNS[c] and not cut:
        r.unread.append(f"the loop ran {runs} of {BGC_RUNS[c]} runs")
    if failing:
        r.fails.append(f"runs {short(failing, 4)} of {runs} failed")
        known = [n[sw] for n in reaches.values() if n is not None]
        r.freach = {sw: max(known)} if known and (max(known) > 0 or len(known) == len(reaches)) else None
    if cut and not (r.freach and r.freach[sw] > 0):
        r.nr.append(f"runs {short(sorted(cut), 4)} cut")
        r.state = "cut"
        return
    r.state = "read"


def read_check(L, c):
    r = Rec()
    P = PROG[L]
    sw = SW[L]
    r.keyed = [k for _, k in P.keyed.get(c, [])]
    r.time = P.time(c)
    main = P.main(c)
    k = main[-1] if main else None
    if sw and c in OWN_CHECKS.get(sw, ()):
        if k != "own":
            r.nr.append(f"its tests are all {sw}'s own, but its keyed line is {k or 'none'}")
        r.state = "own"
        return r
    if len(main) > 1:
        r.nr.append(f"{len(main)} keyed lines: {main}")
        r.state = "unread"
        return r
    if k == "own":
        r.nr.append("keyed own, though not all its tests are the switch's own")
        r.state = "unread"
        return r
    if k and k.startswith("skipped: caught by "):
        r.skipped_by = k[len("skipped: caught by "):]
        if not (sw and c in FUZZ_LEGS[1:] and r.skipped_by in FUZZ_LEGS[:FUZZ_LEGS.index(c)]):
            r.nr.append(f"skipped after {r.skipped_by}, which cannot stop it")
            r.state = "unread"
            return r
        r.state = "skipped"
        return r
    ls = read(os.path.join(D, L, c + ".txt"))
    if k is None:
        r.nr.append("not run" if ls is None else "an output but no keyed line: running, or its launch died")
        r.state = "not run"
        return r
    if ls is None:
        r.nr.append(f"keyed {k}, but {c}.txt is not there")
        r.state = "unread"
        return r
    r.files.append(c + ".txt")
    if k == "A PACKAGE DID NOT BUILD":
        r.nr.append(k)
        r.state = "unread"
        return r
    if c != "exact":
        other = reach_of(L, c, r, ls)
        if other:
            r.nr += other
            r.state = "unread"
            return r
    if c in BGC:
        read_bgc(L, c, r, ls)
        if r.state == "read" and r.reach is None:
            r.nr.append(r.reach_why or "no reach file")
            r.state = "unread"
        return r
    if k.startswith("CUT") or any(TIMEOUT in x for x in ls):
        r.nr.append(f"cut ({k if k.startswith('CUT') else 'a -timeout panic'}), not read")
        r.state = "cut"
        return r
    if c != "exact" and r.reach is None:
        r.nr.append(r.reach_why or "no reach file")
        r.state = "unread"
        return r
    if k.startswith("NO LINES"):
        r.nolines = k
    # digest.txt keeps the cell lines alone: a crash of the digest's run is read in the lines the runner copied
    r.crash = died(ls) or (c == "digest" and died(P.copied(c)))
    r.fails, r.unread = judge(L, c, ls)
    if r.crash:
        r.fails.insert(0, f"a crash: {r.crash[:80]}")
    if r.fails and c != "exact":
        r.freach = own_reach(ls, r.procs)
    r.state = "read"
    return r


SCRATCH = re.compile(r"/lab-sw-out/(dry|try)[\w.-]*")  # a scratch clone, its query or dump directory
REAL_LAB = re.compile(r"^W16_LAB=(/home/[^/\s]+|~)/lab-sw/?$")  # W16_LAB naming the real clone: allowed alone


def trial_of(L):
    # a launch that is a trial, not the reading: its overrides (lab/w16.sh refuses them but on a scratch clone; W16_LAB
    # naming the real clone it allows, and logs), or a line of its progress naming a scratch clone. A defect of the
    # harness: clause 3 FAILS
    P = PROG[L]
    out = [f"overrides (a trial): {o.group(1)}" for o in P.info(r"^override: (\S+)") if not REAL_LAB.match(o.group(1))]
    out += [f"its progress names a scratch clone: {p}"
            for p in sorted({m.group(0) for _, x in P.st for m in [SCRATCH.search(x)] if m})]
    return out


def launch_issues(L):
    # why a launch's runs are not the reading's: a trial (trial_of); no head line, or another build, go or steps; its
    # launch lines naming other W13 tags, another sight pattern or another -skip than the runner's for it
    P, sw = PROG[L], SW[L]
    h = P.head()
    if not h or h[0] != L or not re.match(r"^[0-9a-f]{40}$", h[1]):
        return [f"no head line ({h})"] + trial_of(L)
    out = trial_of(L)
    if h[2] != tags(L) or h[3] != GO or h[4] != STEPS_ALL:
        out.append(f"build {h[2]}, {h[3]}, steps [{h[4]}]; want {tags(L)}, {GO}, [{STEPS_ALL}]")
    ln = P.info(r"^launch: W13's tags (\S+); the sight's -run (.*)$")
    if [(m.group(1), m.group(2)) for m in ln] != [(tags(L, push=True), OWN[sw] if sw else ctl_pattern(L))]:
        out.append("the launch line names other W13 tags or another sight pattern")
    sk = [m.group(1) for m in P.info(r"^launch: every counted run's -skip (.*)$")]
    if sk != ([OWN[sw]] if sw else []):
        out.append(f"the counted runs' -skip {sk}, want {[OWN[sw]] if sw else 'none'}")
    return out


NOTREADING = {L: launch_issues(L) for L in RUNS if L in present}
REC = {L: {c: read_check(L, c) for c in NAMES} for L in RUNS if L in present}
for L, why in NOTREADING.items():
    if why:  # the launch is not the reading's: none of its points is read
        for r in REC[L].values():
            if r.state != "own":
                r.state, r.nr = "unread", [f"the launch is not the reading's: {why[0]}"]


def holds(L, c):
    r = REC.get(L, {}).get(c)
    return r is not None and r.state == "read" and not r.fails and not r.unread and not r.nolines and not r.nr


# --- the map: each guard against each check --------------------------------------------------------------------------
def cell(s, c):
    # (status, switched reach, control's reach, why). A point is read where its run is: a failure with its own
    # process's reach above 0 is a catch where the control's check holds, even in a run that lacks its own lines or
    # left some of its reach lines unreadable; otherwise such a run, a cut, a run with no reach line and a failure
    # whose process left no reach line are NOT READ, never a catch
    ctl = CTL[s]
    cr = REC.get(ctl, {}).get(c)
    creach = "-" if c == "exact" else (cr.reach[s] if cr and cr.reach else "?")
    if s not in REC:
        return "not run", "-", creach, None
    r = REC[s][c]
    reach = "-" if c == "exact" or r.state in ("own", "skipped", "not run") else (r.reach[s] if r.reach else "?")
    part = r.nolines or r.unread or r.nr  # read in part: a catch counts, nothing else does
    if r.state == "own":
        return "own", reach, creach, None
    if r.state in ("skipped", "not run"):
        return "not run", reach, creach, f"skipped: caught by {r.skipped_by}" if r.skipped_by else "; ".join(r.nr)
    if r.state == "cut":
        return "cut", reach, creach, "; ".join(r.nr)
    if r.state == "unread":
        return "NOT READ", reach, creach, "; ".join(short(r.nr, 2))
    ctlnote = f"the control's {c} does not hold or is not read"
    if r.fails:
        if c == "exact":
            # tfbench's output has no reach line: the difference is its reach, a crash among differences; without its
            # own lines and with no crash (it did not build) it is not read
            if r.nolines and not r.crash:
                return "NOT READ", reach, creach, f"{r.nolines}, with no crash"
            return ("caught" if holds(ctl, c) else "NOT READ"), reach, creach, r.fails[0] if holds(ctl, c) else ctlnote
        fr = r.freach.get(s) if r.freach else None
        if fr is None:
            return "NOT READ", reach, creach, "its failing process left no reach line"
        if fr > 0:
            return (("caught", reach, creach, f"failing process's reach {fr}: {r.fails[0]}") if holds(ctl, c)
                    else ("NOT READ", reach, creach, ctlnote))
        if part:
            return "NOT READ", reach, creach, f"failed with reach 0, read in part: {short(([r.nolines] if r.nolines else []) + r.unread + r.nr, 2)}"
        return ("blind" if isinstance(reach, int) and reach > 0 else "unreached"), reach, creach, \
            f"failed with reach 0 (read against the code): {r.fails[0]}"
    if part:
        return "NOT READ", reach, creach, f"not read: {short(([r.nolines] if r.nolines else []) + r.unread + r.nr, 2)}"
    return ("blind" if isinstance(reach, int) and reach > 0 else "unreached"), reach, creach, None


MAP = {s: {c: cell(s, c) for c in NAMES} for s in SWITCHES}


# --- the clauses -----------------------------------------------------------------------------------------------------
class Clause:
    # fails, missing and read are kept by scope: None (the whole reading), a control, or a switch
    def __init__(self, n, what):
        self.n, self.what = n, what
        self.fails, self.missing, self.notes, self.read = [], [], [], set()
        self.softs = []  # the misses that bar nothing (soft_miss)

    def fail(self, scope, text):
        self.fails.append((scope, text))

    def miss(self, scope, text):
        self.missing.append((scope, text))

    def soft_miss(self, scope, text):
        # not read, and barring nothing: the clause reads NOTHING READ (in part) all the same
        self.missing.append((scope, text))
        self.softs.append((scope, text))

    def bars(self, scopes):
        # whether the clause bars clause 4 for these scopes: it does not hold there, its soft misses aside
        if any(s in scopes for s, _ in self.fails) or not any(s in scopes for s in self.read):
            return True
        return any(s in scopes and (s, t) not in self.softs for s, t in self.missing)

    def status(self, scopes=None):
        inn = (lambda x: True) if scopes is None else (lambda x: x in scopes)
        if any(inn(s) for s, _ in self.fails):
            return "FAILS"
        if not any(inn(s) for s in self.read):
            return "NOTHING READ"
        if any(inn(s) for s, _ in self.missing):
            return "NOTHING READ (in part)"
        return "holds"

    def detail(self):
        if self.fails:
            return "; ".join(short(t for _, t in self.fails))
        d = "; ".join(self.notes)
        if self.missing:
            d += ("; " if d else "") + f"not read: {short(t for _, t in self.missing)}"
        return d

    def line(self):
        return f"W16 clause {self.n} ({self.what}): {self.status()}: {self.detail()}"


# clause 1: the sights
c1 = Clause(1, "sight: each switch fails an own test with reach above 0, each control passes every own test, each "
               "sight ran every own name and nothing else")
for L in RUNS:
    if L not in present:
        c1.miss(L, f"{L}: not run")
        continue
    if NOTREADING[L]:
        c1.miss(L, f"{L}: not the reading's: {NOTREADING[L][0]}")
        continue
    sw = SW[L]
    k = PROG[L].main("sight")
    ls = read(os.path.join(D, L, "sight.txt"))
    if not k:
        c1.miss(L, f"{L}: the sight not run")
        continue
    if k[-1].startswith("CUT") or (ls and any(TIMEOUT in x for x in ls)):
        c1.miss(L, f"{L}: the sight cut, not read")
        continue
    if ls is None or k[-1] == "A PACKAGE DID NOT BUILD" or len(k) > 1:
        c1.fail(L, f"{L}: the sight's lines: keyed {k}, sight.txt {'not there' if ls is None else 'there'}")
        continue
    c1.read.add(L)
    pat = OWN[sw] if sw else ctl_pattern(L)
    want = OWN_NAMES[sw] if sw else list(dict.fromkeys(n for s in OF_CTL[L] for n in OWN_NAMES[s]))
    names = {m.group(2) for x in ls for m in [RUNLINE.match(x)] if m} | set(results(ls))
    outside = sorted(n for n in names if not go_match(pat, n)[0])
    res = results(ls)
    dead = died(ls)
    norun = [f"{n} {res.get(n, 'no result')}" for n in want if res.get(n) not in ("PASS", "FAIL")]
    if outside:
        c1.fail(L, f"{L}: ran tests not its own: {short(outside, 4)}")
    if norun:
        if sw and dead:  # a switch's sight that crashed: the own tests after the crash are not read, and bar nothing
            c1.soft_miss(sw, f"{sw}: own tests not run after the sight's crash, not read: {short(norun, 4)}")
        else:
            c1.fail(L, f"{L}: own tests not run: {short(norun, 4)}")
    rl = read(os.path.join(D, L, "reach", "sight.txt"))
    if sw:
        # live: an own test fails, or the sight crashes (a failure), with the switch's reach above 0; a reach not read
        # (no process line in the reach file or the output) bars nothing, a reach of 0 fails
        failed = sorted(n for n, v in res.items() if v == "FAIL" and is_own(sw, n))
        if not failed and not dead:
            c1.fail(sw, f"{sw}: no own test fails")
        procs = merge_output(processes(rl)[0] if rl is not None else [], ls)
        if not procs:
            c1.soft_miss(sw, f"{sw}: the sight's reach not read ({'no reach file' if rl is None else 'a reach file with no process line'})")
        else:
            rs = sum(p["n"][sw] for p in procs)
            if rs == 0:
                c1.fail(sw, f"{sw}: reach 0")
            c1.notes.append(f"{sw} {len(failed)} own failing{', a crash' if dead else ''}, reach {rs}")
    else:
        fl = sorted(n for n, v in res.items() if v == "FAIL")
        if fl or died(ls):
            c1.fail(L, f"{L}: own tests failing {short(fl, 4)}{', a crash' if died(ls) else ''}")
        c1.notes.append(f"{L} {sum(1 for v in res.values() if v == 'PASS')} passing")

# clause 2: the controls
c2 = Clause(2, "control: under each build the w16 control holds every counted check by W15's criterion, its recorded "
               "outputs W15's, under tfdrip also W4e's and W12's")
for ctl in CONTROLS:
    if ctl not in present:
        c2.miss(ctl, f"{ctl}: not run")
        continue
    # a control's check that fails bars clause 4 for its build's switches; one not read leaves that check's points of
    # its switches not read where they fail, and bars nothing
    for c in NAMES:
        r = REC[ctl][c]
        if r.state != "read":
            c2.miss(ctl, f"{ctl} {c}: {r.nr[0] if r.nr else r.state}")
            continue
        if r.nolines and not r.crash:
            c2.miss(ctl, f"{ctl} {c}: {r.nolines}, with no crash: not read")
            continue
        c2.read.add(ctl)
        for x in r.fails:
            c2.fail(ctl, f"{ctl} {c}: {x}")
        for x in r.unread + r.nr:
            c2.miss(ctl, f"{ctl} {c}: {x}")
    c2.notes.append(f"{ctl} {sum(holds(ctl, c) for c in NAMES)} of {len(NAMES)} checks hold")

# clause 3: the harness. It FAILS only for a defect of the harness, and that bars clause 4 for the switches it touches:
# a gate's code not equal, gofmt not clean, go vet not clean in a set, a refusal without its one message, launches on
# two heads, the code launch a trial (every switch); a control's differ set other than the rule's (its build's
# switches); an own name in a counted run (that switch); W16 lines of another switch, or a trial (that launch, and a
# control's its build's switches). Every point not read (a cut, no reach line, a failure whose process left none, a
# run without its own lines, a launch of another build, ...) is named, NOTHING READ (in part), and bars nothing:
# clause 4 reads the other points.
c3 = Clause(3, "harness: the compiled code, every check's lines and reach, one head, no own name in a counted run, cut "
               "runs not read")
if "code" not in present:
    c3.miss(None, "code: not run")
else:
    c3.read.add(None)
    P = PROG["code"]
    h = P.head()
    if not h or h[0] != "code" or h[2] != CODE_BUILD or h[4] != "code" or h[3] != GO:
        c3.miss(None, f"code: head line {h}, not the reading's")
    if not P.info(r"^W16 code: exit (\d+)$"):
        c3.miss(None, "code: no exit line: running, or it died")
    for x in trial_of("code"):
        c3.fail(None, f"code: not the reading's: {x}")
    vet = read(os.path.join(D, "code", "vet.txt"))
    if vet is None or P.main("vet") != ["done"]:
        c3.miss(None, f"code: vet.txt {'not there' if vet is None else 'there'}, keyed {P.main('vet')}: not read")
    else:
        if "W16 gofmt: clean" not in vet:
            c3.fail(None, f"code: gofmt not clean: {[x for x in vet if x.startswith('W16 gofmt')]}")
        vs = {m.group(1): m.group(2) for x in vet for m in [re.match(r"^W16 vet: tags=\[(.*?)\] exit=(\d+)$", x)] if m}
        if any(v != "0" for v in vs.values()):
            c3.fail(None, f"code: go vet not clean in {sorted(t for t, v in vs.items() if v != '0')}")
        if sorted(vs) != sorted(VET_SETS):
            c3.miss(None, f"code: go vet's sets not the runner's, not read: {sorted(set(VET_SETS) ^ set(vs))}")
        rf = {m.group(1): (m.group(2), m.group(3), m.group(5)) for x in vet
              for m in [re.match(r"^W16 refusal: tags=\[(.*?)\] exit=(\d+) messages=\[(.*)\] want=\[(.*)\] (as wanted|NOT AS WANTED)$", x)] if m}
        bad = [t for t, msg in REFUSALS.items() if t in rf and (rf[t][0] == "0" or rf[t][1] != msg or rf[t][2] != "as wanted")]
        if bad:
            c3.fail(None, f"code: refusals without their one message: {[f'{t}: {rf[t][1]}' for t in bad]}")
        if set(rf) != set(REFUSALS):
            c3.miss(None, f"code: refusals not the runner's, not read: {sorted(set(rf) ^ set(REFUSALS))}")
    for label in GATE_LABELS + CONTROL_LABELS:
        ls = read(os.path.join(D, "code", f"code-{label}.txt"))
        k = P.main(f"code-{label}")
        if ls is None and not k:
            c3.miss(None, f"code-{label}: not run")
            continue
        ms = [m for x in ls or () for m in [CODE.search(x)] if m]
        ex = [int(m.group(1)) for x in ls or () for m in [EXIT.match(x)] if m]
        if k != ["done"] or len(ms) != 1 or ms[0].group(1) != label or len(ex) != 1:
            c3.miss(None, f"code-{label}: keyed {k}, {len(ms)} code lines, exit lines {ex}: not read")
            continue
        m = ms[0]
        if label.startswith("gate-"):
            if m.group(2) != "equal" or m.group(3) != "equal" or int(m.group(9)) != 0 or ex[0] != 0:
                c3.fail(None, f"{label}: m2={m.group(2)} S={m.group(3)} calls_to_added={m.group(9)} exit={ex[0]} "
                              f"(m2_differ {short(items(m.group(4)), 4)})")
        else:
            b = label.rsplit("-", 1)[1]
            got, want = set(items(m.group(4))) | set(items(m.group(5))), CONTROL_DIFFER[b]
            if got != want or ex[0] != 1:
                c3.fail("tfdrip" if b == "tfdrip" else "tfregrow",
                        f"{label}: differ beyond the control's set {sorted(got - want)}, not differing "
                        f"{sorted(want - got)}, exit={ex[0]}")
heads = {}
for L in present:
    h = PROG[L].head()
    if h and h[0] == L and re.match(r"^[0-9a-f]{40}$", h[1]):
        heads[L] = h[1]
if len(set(heads.values())) > 1:
    c3.fail(None, f"heads differ across launches: {sorted(f'{L} {v[:7]}' for L, v in heads.items())}")


def ctl_note(c):
    return f"the control's {c} does not hold or is not read"


for L in RUNS:
    if L not in present:
        c3.miss(L, f"{L}: not run")
        continue
    c3.read.add(L)
    P, sw = PROG[L], SW[L]
    if NOTREADING[L]:
        tr = trial_of(L)
        if tr:  # a trial: a defect of the harness, barring the launch (a control's, its build's switches)
            c3.fail(L, f"{L}: not the reading's: {'; '.join(tr)}")
        else:
            c3.miss(L, f"{L}: not the reading's: {'; '.join(NOTREADING[L])}")
        continue
    if not P.info(rf"^W16 {re.escape(L)}: exit (\d+)$"):
        c3.miss(L, f"{L}: no exit line: running, or it died")
    # the sight's reach, a switch's or a control's, read as every check's (merge_output; no process line, no reach), and
    # its start and reach lines checked for another switch or build whether or not its reach file is there
    rl = read(os.path.join(D, L, "reach", "sight.txt"))
    sls = read(os.path.join(D, L, "sight.txt"))
    procs, bad = processes(rl) if rl is not None else ([], [])
    procs = merge_output(procs, sls)
    off, other = flag_issues(L, "sight", procs, sls)
    for x in off:
        c3.fail(L, f"{L} sight: {x}")
    for x in other + ([f"reach lines cut or unreadable: {short(bad, 2)}"] if bad else []):
        c3.miss(L, f"{L} sight: {x}")
    if not procs and sls is not None:
        c3.miss(L, f"{L} sight: {'no reach file' if rl is None else 'a reach file with no process line'}")
    for c in NAMES:
        r = REC[L][c]
        for x in r.bar:
            c3.fail(L, f"{L} {c}: {x}")
        if not sw:
            if r.state in ("cut", "unread", "not run"):
                c3.miss(L, f"{L} {c}: {r.nr[0] if r.nr else r.state}")
            elif r.nolines and not r.crash:
                c3.miss(L, f"{L} {c}: {r.nolines}, with no crash: not read")
            continue
        st, _, _, why = MAP[sw][c]
        if st == "own" and r.nr:
            c3.miss(L, f"{L} {c}: {r.nr[0]}")
        elif st == "not run" and r.skipped_by:
            if MAP[sw].get(r.skipped_by, ("",))[0] != "caught":
                c3.miss(L, f"{L} {c}: skipped, but {r.skipped_by} is not read as a catch")
        elif st in ("cut", "NOT READ", "not run") and why != ctl_note(c):
            c3.miss(L, f"{L} {c}: {why}")
        if c in NOT_V[:2]:
            continue
        own = set()
        for f in r.files:
            fl = read(os.path.join(D, L, f)) or []
            own |= {m.group(2) for x in fl for m in [RUNLINE.match(x)] if m and is_own(sw, m.group(2))}
            own |= {n for n in results(fl) if is_own(sw, n)}
        if own:
            c3.fail(L, f"{L} {c}: own names in a counted run: {short(sorted(own), 4)}")
if stray:
    c3.notes.append(f"not launches, not read: {stray}")
c3.notes.append(f"{len(heads)} launches with a head line, {len(set(heads.values()))} heads")

# clause 4: the gate
c4 = Clause(4, "the gate: every guard caught by a counted check other than its own tests")
notread, caught_by, recorded_only, flakes = [], {}, [], []
for s in SWITCHES:
    for c in NAMES:
        st, rch, _, why = MAP[s][c]
        if why and why.startswith("failed with reach 0"):
            flakes.append((s, c, why))
    if s not in present:
        c4.miss(s, f"{s}: not run")
        continue
    # barred: its sight (clause 1) does not hold, its soft misses aside, its control fails a check (clause 2), or a
    # defect of the harness touches it (clause 3 FAILS); a point not read bars nothing
    bad = (["1"] if c1.bars({None, CTL[s], s}) else []) \
        + (["2"] if any(sc == CTL[s] for sc, _ in c2.fails) else []) \
        + (["3"] if any(sc is None or sc in (s, BUILD[s], CTL[s]) for sc, _ in c3.fails) else [])
    if bad:
        notread.append(f"{s} ({','.join(bad)})")
        continue
    c4.read.add(s)
    caught = [c for c in NAMES if MAP[s][c][0] == "caught"]
    if caught:
        caught_by[s] = caught
        if all(KIND[c] == "recorded" for c in caught):
            recorded_only.append(f"{s} ({', '.join(caught)})")
        continue
    unread = [f"{c} ({MAP[s][c][0]})" for c in NAMES if MAP[s][c][0] in ("cut", "NOT READ", "not run")]
    if unread:  # unreached and blind are read only where every point was
        c4.miss(s, f"{s}: caught by none of its read points; not read: {', '.join(short(unread, 4))}")
        continue
    reached = [c for c in NAMES if isinstance(MAP[s][c][1], int) and MAP[s][c][1] > 0]
    if reached:
        c4.fail(s, f"blind: {s} (reached in {', '.join(short(reached, 4))}, caught by none)")
    else:
        c4.fail(s, f"unreached: {s} (reach 0 in every counted check)")
if caught_by:
    c4.notes.append("caught: " + "; ".join(f"{s} by {', '.join(short(cs, 4))}" for s, cs in caught_by.items()))
if recorded_only:
    c4.notes.append(f"caught by recorded outputs alone: {', '.join(recorded_only)}")

# --- the tables ------------------------------------------------------------------------------------------------------
print("W16, the drip log's guards, each taken out, against the checks that passed it")
print(f"launches present: {present}; not present: {[L for L in LAUNCHES if L not in present]}"
      + (f"; not launches, not read: {stray}" if stray else ""))

print("\nThe map (a guard against each check: its switched reach, and the control's count of it):")
for s in SWITCHES:
    for c in NAMES:
        st, rch, crch, _ = MAP[s][c]
        print(f"W16 map: {s} {c} {st} kind={KIND[c]} reach={rch} control={crch}")
print("\nThe catches, and the failures that are not:")
for s in SWITCHES:
    for c in NAMES:
        st, _, _, why = MAP[s][c]
        if st == "caught":
            print(f"W16 catch: {s} {c}: {why}")
for s, c, why in flakes:
    print(f"W16 flake: {s} {c}: {why}")

print("\nEach check's reach and time (the switch's count; a control's, each switch of its build):")
for L in RUNS:
    if L not in present:
        continue
    for c in ["sight"] + NAMES:
        P = PROG[L]
        if c == "sight":
            rl = read(os.path.join(D, L, "reach", "sight.txt"))
            sp = merge_output(processes(rl)[0] if rl is not None else [], read(os.path.join(D, L, "sight.txt")))
            rr = {s: sum(p["n"][s] for p in sp) for s in SWITCHES} if sp else None
            kd = [k for _, k in P.keyed.get(c, [])]
        else:
            rr, kd = REC[L][c].reach, REC[L][c].keyed
        t = P.time(c)
        if rr is None:
            rs = "-"
        elif SW[L]:
            rs = str(rr[SW[L]])
        else:
            rs = ",".join(f"{s}:{rr[s]}" for s in OF_CTL[L])
        print(f"W16 check: {L} {c} time={'-' if t is None else f'{t}s'} reach={rs} keyed={'; '.join(kd) or 'none'}")

print("\nEach guard: its catchers by kind, where it was reached, and the design's prediction:")
for s in SWITCHES:
    by = defaultdict(list)
    for c in NAMES:
        if MAP[s][c][0] == "caught":
            by[KIND[c]].append(c)
    reached = [c for c in NAMES if isinstance(MAP[s][c][1], int) and MAP[s][c][1] > 0]
    print(f"W16 guard: {s}: caught by " + ("; ".join(f"{k} {v}" for k, v in by.items()) or "none")
          + f"; reached in {short(reached, 6)}; predicted: {PREDICT[s]}")

print()
for cl in (c1, c2, c3):
    print(cl.line())
if notread:
    print(f"W16 clause 4 ({c4.what}): NOT READ: switches {notread} (barred: clause 1 does not hold, or clause 2 or 3 "
          f"FAILS, for them); as read: {c4.status()}: {c4.detail()}")
else:
    print(c4.line())
sys.exit(0 if all(cl.status() == "holds" for cl in (c1, c2, c3)) and not notread and c4.status() == "holds" else 1)
