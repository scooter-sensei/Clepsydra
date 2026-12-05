---------------------------- MODULE EarlyRelease ----------------------------
(***************************************************************************)
(* A first touch's own claim stripe released early (go/cuckoo.go: evict;   *)
(* lab/tp S2, M5). K's first touch holds K's stripe sK, finds K absent and *)
(* evicts V, whose stripe sV is another: it takes sV, counts V's move      *)
(* begun, installs K in V's slot, stashes V's history, counts the move     *)
(* done, and releases sV. Variant "late" releases sK after all that (as    *)
(* before); "early" right after K's install, before V's history goes to    *)
(* the stash (M5); "ownfirst" before K's install (the guard undone).       *)
(* Alongside run: a second first touch of K (under sK: K found, a hit; or  *)
(* absent, K's history recalled from the stash or a fresh K installed); a  *)
(* first touch of V (under sV, the same for V); a reader of V (the read   *)
(* path: under sV, the table, then the stash, an absent answer trusted     *)
(* only if no move of V's stripe began or ended around it);                *)
(* and a first touch of another key G on K's stripe that may evict K once *)
(* sK is free, stashing K's history under sK.                              *)
(* Invariants: NoDup (K in the table at most once), VKept (V's first touch *)
(* never finds V's history in neither the table nor the stash),            *)
(* ReadNotLow (the reader never answers V absent).                         *)
(***************************************************************************)
EXTENDS Integers, TLC

CONSTANTS Variant

(* --algorithm EarlyRelease
variables
  sK = "", sV = "",                 \* the two claim stripes' holders
  kCount = 0, vIn = TRUE,           \* K's entries in the table; V in it
  stash = {},                       \* histories in the stash
  begunV = 0, doneV = 0,            \* V's stripe's move counts
  vLost = FALSE, absentV = FALSE;

define
  NoDup == kCount <= 1
  VKept == ~vLost
  ReadNotLow == ~absentV
end define;

process tK = "tK"
begin
K1: await sK = ""; sK := "tK";
K2: if kCount > 0 then
      sK := "";
      goto Done;
    end if;
K3: await sV = ""; sV := "tK";
    if Variant = "ownfirst" then sK := ""; end if;
K4: begunV := begunV + 1;
K5: vIn := FALSE; kCount := kCount + 1;
    if Variant = "early" then sK := ""; end if;
K6: stash := stash \cup {"V"};
K7: doneV := doneV + 1;
K8: sV := "";
    if Variant = "late" then sK := ""; end if;
end process;

process tK2 = "tK2"
begin
A1: await sK = ""; sK := "tK2";
A2: if kCount = 0 then
      stash := stash \ {"K"};
      kCount := kCount + 1;
    end if;
A3: sK := "";
end process;

process tV = "tV"
begin
B1: await sV = ""; sV := "tV";
B2: if ~vIn then
      if "V" \in stash then
        stash := stash \ {"V"};
      else
        vLost := TRUE;
      end if;
      vIn := TRUE;
    end if;
B3: sV := "";
end process;

process rV = "rV"
variables b = 0, d = 0, t = FALSE, s = FALSE;
begin
R0: await sV = ""; sV := "rV";
R1: b := begunV; d := doneV;
R2: t := vIn;
R3: s := "V" \in stash;
R4: if ~t /\ ~s then
      if b = d /\ begunV = b then
        absentV := TRUE;
      else
        goto R1;
      end if;
    end if;
R5: sV := "";
end process;

process tG = "tG"
begin
G1: await sK = ""; sK := "tG";
G2: if kCount > 0 then
      kCount := kCount - 1;
      stash := stash \cup {"K"};
    end if;
G3: sK := "";
end process;

end algorithm; *)
=============================================================================
