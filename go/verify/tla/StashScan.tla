------------------------------ MODULE StashScan ------------------------------
(***************************************************************************)
(* A recall's pass over one stash set without the set's lock (go/stash.go: *)
(* tableGet outside ConstantTime; lab/tp S2, M2). W ways; key K and other  *)
(* keys Others; a clock. Each way holds an identity and a last touch, as    *)
(* two words, logical (what the set holds, which the writer decides at the *)
(* first step of a store, under the set's lock) and raw (what a reader     *)
(* loads: each word is stored in a step of its own, either word first).     *)
(* The writer puts a key into any way (a free, expired or its own way, or  *)
(* a spill's: the spilled history went to the overflow table before the    *)
(* store began, so it left the set at the store's first step), takes a key *)
(* out, or moves the clock. The reader, with its clock rnow, loads each    *)
(* way's identity, then its last touch if the identity is K's, in steps of *)
(* their own: a live K is "found" (the caller then takes the lock and      *)
(* looks again); none, "absent". noneSeen is TRUE once the set held no     *)
(* live entry of K at rnow at some state since the pass began.             *)
(*                                                                         *)
(* Variant "scan": the writer never puts K (K's own puts hold K's claim    *)
(* stripe, as the recall does). "foreign": it may (a put of K's history    *)
(* without K's stripe: one guard undone). "move": it may also move an      *)
(* entry from one way to another (no writer does: the other guard undone). *)
(* Invariant AbsentWasTrue: an absent answer held at some state of the     *)
(* pass: the pass answers as the set did at a moment inside it. "scan"     *)
(* keeps it; "foreign" breaks it (K put into a way the pass has read, a    *)
(* second entry, then the first spilled from a way it has not), and so     *)
(* does "move".                                                            *)
(***************************************************************************)
EXTENDS Integers, FiniteSets, TLC

CONSTANTS W, H, Tmax, Others, Variant

None == [id |-> "none", t |-> 0]
Entries == {None} \cup [id : {"K"} \cup Others, t : {0}]
KLive(l, t) == \E k \in 1..W : l[k].id = "K" /\ t - l[k].t <= H
PutKeys == IF Variant = "scan" THEN Others ELSE Others \cup {"K"}

(* --algorithm StashScan
variables
  logical \in {l \in [1..W -> Entries] : Cardinality({k \in 1..W : l[k].id = "K"}) <= 1},
  raw = logical,
  now = 0,
  rnow = 0,
  reading = FALSE,
  noneSeen = FALSE,
  result = "none";

define
  AbsentWasTrue == result = "absent" => noneSeen
end define;

process w = "w"
variables i = 1, j = 1, nv = None, op = "none";
begin
W0: while TRUE do
      either
        await now < Tmax;
        now := now + 1;
        op := "tick";
      or
        with o \in PutKeys, k \in 1..W, first \in {"id", "t"} do
          i := k;
          nv := [id |-> o, t |-> now];
          op := first;
          logical[k] := [id |-> o, t |-> now];
        end with;
      or
        with k \in {x \in 1..W : logical[x].id \in Others}, first \in {"id", "t"} do
          i := k;
          nv := None;
          op := first;
          logical[k] := None;
        end with;
      or
        await Variant = "move";
        with a \in {x \in 1..W : logical[x].id # "none"}, b \in {x \in 1..W : logical[x].id = "none"} do
          j := a;
          i := b;
          nv := logical[a];
          op := "move";
          logical := [logical EXCEPT ![b] = logical[a], ![a] = None];
        end with;
      end either;
      noneSeen := noneSeen \/ (reading /\ ~KLive(logical, rnow));
W1:   if op = "id" then
        raw[i].id := nv.id;
      elsif op = "t" then
        raw[i].t := nv.t;
      elsif op = "move" then
        raw[i] := nv;
      end if;
W2:   if op \in {"id", "t"} then
        raw[i] := nv;
      elsif op = "move" then
        raw[j] := None;
      end if;
    end while;
end process;

process r = "r"
variables way = 1, tid = "none";
begin
R0: rnow := now;
    reading := TRUE;
    noneSeen := ~KLive(logical, now);
R1: while way <= W do
R2:   tid := raw[way].id;
R3:   if tid = "K" /\ rnow - raw[way].t <= H then
        result := "found";
        reading := FALSE;
        goto Done;
      end if;
R5:   way := way + 1;
    end while;
R4: result := "absent";
    reading := FALSE;
end process;

end algorithm; *)
=============================================================================
