---------------------------- MODULE MorphGhost ----------------------------
(***************************************************************************)
(* Concurrency protocol for MorphGhost (go/ghost.go):                      *)
(*   - Two buckets b0 (home of K) and b1 (alt of K, holding K with disp=1) *)
(*   - morph: bumps morphSeq odd, morphs b1 into Bloom, re-homes K to b0,  *)
(*     decrements exactBuckets, bumps morphSeq even.                       *)
(*   - bloomAdd (on b0 once Bloom): checks resetting=0, bloomIn++,         *)
(*     checks ghHdrReset=0, updates header maxCnt (word 0) FIRST, then     *)
(*     sets Bloom bit, bloomIn--.                                          *)
(*   - advance (resetting b0 once expired): morphSeq odd, marks ghHdrReset,*)
(*     sets resetting=1, waits bloomIn=0, zeros b0, exactBuckets++,        *)
(*     resetting=0, morphSeq even.                                         *)
(*   - reader: checks morphSeq even, reads exactBuckets (skipping b1 if 0),*)
(*     loads bits then reloads word 0 (Bloom fast path), rechecks morphSeq.*)
(*                                                                         *)
(* Variant:                                                                *)
(*   "ok"          - committed protocol                                    *)
(*   "noMorphSeq"  - reader skips morphSeq validation                      *)
(*   "noReloadW0"  - Bloom fast path trusts word 0 loaded before bits      *)
(*   "noBloomIn"   - advance does not wait for bloomIn = 0                 *)
(*                                                                         *)
(* Invariant: UpperNotLow (a live K never reads Upper < its live count).   *)
(***************************************************************************)
EXTENDS Integers, TLC

CONSTANT Variant

VARIABLES
  mode,        \* [b \in {0,1} -> {"exact", "bloom"}]
  resetBit,    \* [b \in {0,1} -> BOOLEAN] (ghHdrReset)
  kInB1,       \* BOOLEAN: K sits exact (disp=1) in b1
  kInB0Exact,  \* BOOLEAN: K sits exact (disp=0) in b0
  kBloomBit,   \* BOOLEAN: K's Bloom bit is set in b0
  b0Max,       \* Nat: b0's Bloom maxCnt (0, 5, or 20)
  k2Bit,       \* BOOLEAN: second key K2's Bloom bit (set by AddBit after AddHdr raises b0Max to 20)
  kLiveCnt,    \* Nat: K's true live count (5 initially, 20 after AddHdr)
  exactBuckets,\* 0..2
  morphSeq,    \* Nat: even=quiescent, odd=morph/advance
  resetting,   \* BOOLEAN
  bloomIn,     \* Nat: in-flight bloomAdds
  mPc,         \* morpher program counter
  aPc,         \* bloomAdder program counter
  vPc,         \* advancer program counter
  rPc,         \* reader program counter
  rMs, rEx, rW0, rBit, rSeen, rRes, rBad

vars == <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
          exactBuckets, morphSeq, resetting, bloomIn,
          mPc, aPc, vPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

Init ==
  /\ mode = [b \in {0, 1} |-> "exact"]
  /\ resetBit = [b \in {0, 1} |-> FALSE]
  /\ kInB1 = TRUE
  /\ kInB0Exact = FALSE
  /\ kBloomBit = FALSE
  /\ b0Max = 0
  /\ k2Bit = FALSE
  /\ kLiveCnt = 5
  /\ exactBuckets = 2
  /\ morphSeq = 0
  /\ resetting = FALSE
  /\ bloomIn = 0
  /\ mPc = "m_start"
  /\ aPc = "a_idle"
  /\ vPc = "v_idle"
  /\ rPc = "r_start"
  /\ rMs = 0 /\ rEx = 2 /\ rW0 = 0 /\ rBit = FALSE /\ rSeen = 0
  /\ rRes = 0 /\ rBad = FALSE

(* Morpher: morphs b1, re-homes K to b0 (as Bloom), then morphs b0 so exactBuckets = 0 *)
MorphStep1 ==
  /\ mPc = "m_start"
  /\ morphSeq' = morphSeq + 1
  /\ mPc' = "m_b1"
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 exactBuckets, resetting, bloomIn, aPc, vPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

MorphStep2 ==
  /\ mPc = "m_b1"
  /\ kInB1' = FALSE
  /\ mode' = [mode EXCEPT ![1] = "bloom"]
  /\ kInB0Exact' = TRUE
  /\ mPc' = "m_b0"
  /\ UNCHANGED <<resetBit, kBloomBit, b0Max, k2Bit, kLiveCnt, exactBuckets, morphSeq,
                 resetting, bloomIn, aPc, vPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

MorphStep3 ==
  /\ mPc = "m_b0"
  /\ kInB0Exact' = FALSE
  /\ mode' = [mode EXCEPT ![0] = "bloom"]
  /\ b0Max' = 5
  /\ kBloomBit' = TRUE
  /\ mPc' = "m_ex"
  /\ UNCHANGED <<resetBit, kInB1, k2Bit, kLiveCnt, exactBuckets, morphSeq,
                 resetting, bloomIn, aPc, vPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

MorphStep4 ==
  /\ mPc = "m_ex"
  /\ exactBuckets' = 0
  /\ morphSeq' = morphSeq + 1
  /\ mPc' = "m_done"
  /\ aPc' = "a_check"
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 resetting, bloomIn, vPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

(* Bloom adder: adds K2 with count 20 once b0 is Bloom (word 0 first, bit second) *)
AddCheck ==
  /\ aPc = "a_check"
  /\ IF mode[0] = "bloom" /\ ~resetting
     THEN /\ bloomIn' = bloomIn + 1
          /\ aPc' = "a_hdr"
     ELSE /\ aPc' = "a_done"
          /\ UNCHANGED bloomIn
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 exactBuckets, morphSeq, resetting, mPc, vPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

AddHdr ==
  /\ aPc = "a_hdr"
  /\ IF mode[0] = "bloom" /\ ~resetBit[0]
     THEN /\ b0Max' = 20
          /\ aPc' = "a_bit"
          /\ UNCHANGED bloomIn
     ELSE /\ bloomIn' = bloomIn - 1
          /\ aPc' = "a_done"
          /\ UNCHANGED b0Max
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, k2Bit, kLiveCnt, exactBuckets, morphSeq,
                 resetting, mPc, vPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

AddBit ==
  /\ aPc = "a_bit"
  /\ k2Bit' = TRUE
  /\ bloomIn' = bloomIn - 1
  /\ aPc' = "a_done"
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, kLiveCnt, exactBuckets, morphSeq,
                 resetting, mPc, vPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

(* Advancer: starts after morph finishes (models next slice reset of expired b0) *)
AdvStart ==
  /\ vPc = "v_idle"
  /\ mPc = "m_done"
  /\ morphSeq' = morphSeq + 1
  /\ resetBit' = [resetBit EXCEPT ![0] = TRUE]
  /\ resetting' = TRUE
  /\ vPc' = "v_wait"
  /\ UNCHANGED <<mode, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt, exactBuckets,
                 bloomIn, mPc, aPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

AdvZero ==
  /\ vPc = "v_wait"
  /\ (Variant = "noBloomIn" \/ bloomIn = 0)
  /\ mode' = [mode EXCEPT ![0] = "exact"]
  /\ resetBit' = [resetBit EXCEPT ![0] = FALSE]
  /\ kBloomBit' = FALSE
  /\ k2Bit' = FALSE
  /\ b0Max' = 0
  /\ kLiveCnt' = 0
  /\ exactBuckets' = 1
  /\ resetting' = FALSE
  /\ morphSeq' = morphSeq + 1
  /\ vPc' = "v_done"
  /\ UNCHANGED <<kInB1, kInB0Exact, bloomIn, mPc, aPc, rPc, rMs, rEx, rW0, rBit, rSeen, rRes, rBad>>

(* Reader: reads K in exact/morphing state, or K2 in Bloom fast path *)
ReadStart ==
  /\ rPc = "r_start"
  /\ (Variant = "noMorphSeq" \/ morphSeq % 2 = 0)
  /\ rMs' = morphSeq
  /\ rEx' = exactBuckets
  /\ rSeen' = kLiveCnt
  /\ rW0' = 0
  /\ rBit' = FALSE
  /\ rRes' = 0
  /\ rPc' = "r_load"
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 exactBuckets, morphSeq, resetting, bloomIn, mPc, aPc, vPc, rBad>>

ReadLoad ==
  /\ rPc = "r_load"
  /\ IF rEx = 0 /\ mode[0] = "bloom"
     THEN /\ rW0' = b0Max
          /\ rPc' = "r_bit"
          /\ UNCHANGED rRes
     ELSE /\ rRes' = (IF kInB0Exact THEN 5 ELSE IF mode[0] = "bloom" /\ kBloomBit THEN b0Max ELSE 0)
          /\ rPc' = "r_b1"
          /\ UNCHANGED rW0
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 exactBuckets, morphSeq, resetting, bloomIn, mPc, aPc, vPc, rMs, rEx, rBit, rSeen, rBad>>

ReadB1 ==
  /\ rPc = "r_b1"
  /\ rRes' = (IF kInB1 /\ 5 > rRes THEN 5 ELSE rRes)
  /\ rPc' = "r_check"
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 exactBuckets, morphSeq, resetting, bloomIn, mPc, aPc, vPc, rMs, rEx, rW0, rBit, rSeen, rBad>>

ReadBit ==
  /\ rPc = "r_bit"
  /\ rBit' = k2Bit
  /\ rSeen' = (IF k2Bit THEN 20 ELSE rSeen)
  /\ rPc' = "r_reload"
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 exactBuckets, morphSeq, resetting, bloomIn, mPc, aPc, vPc, rMs, rEx, rW0, rRes, rBad>>

ReadReload ==
  /\ rPc = "r_reload"
  /\ rRes' = (IF rBit THEN (IF Variant = "noReloadW0" THEN rW0 ELSE b0Max) ELSE 0)
  /\ rPc' = "r_check"
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 exactBuckets, morphSeq, resetting, bloomIn, mPc, aPc, vPc, rMs, rEx, rW0, rBit, rSeen, rBad>>

ReadCheck ==
  /\ rPc = "r_check"
  /\ IF Variant /= "noMorphSeq" /\ morphSeq /= rMs
     THEN /\ rPc' = "r_start"
          /\ UNCHANGED rBad
     ELSE /\ rBad' = (IF rBit THEN rRes < 20
                      ELSE (rEx > 0 /\ rSeen > 0 /\ rRes < rSeen /\ (mode[0] = "bloom" \/ kInB1 \/ kInB0Exact)))
          /\ rPc' = "r_done"
  /\ UNCHANGED <<mode, resetBit, kInB1, kInB0Exact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 exactBuckets, morphSeq, resetting, bloomIn, mPc, aPc, vPc, rMs, rEx, rW0, rBit, rSeen, rRes>>

Next ==
  \/ MorphStep1 \/ MorphStep2 \/ MorphStep3 \/ MorphStep4
  \/ AddCheck \/ AddHdr \/ AddBit
  \/ AdvStart \/ AdvZero
  \/ ReadStart \/ ReadLoad \/ ReadB1 \/ ReadBit \/ ReadReload \/ ReadCheck
  \/ (mPc = "m_done" /\ vPc = "v_done" /\ rPc = "r_done" /\ aPc \in {"a_idle", "a_done"} /\ UNCHANGED vars)

Spec == Init /\ [][Next]_vars

(* Reader must never return Upper below the observed live key's count. *)
UpperNotLow == ~rBad

(* Late bloomAdd must never leave a Bloom bit set after advance zeroed b0. *)
NoZombieBit == (vPc = "v_done" /\ mode[0] = "exact") => (~kBloomBit /\ ~k2Bit)

=============================================================================
