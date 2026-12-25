---------------------------- MODULE MorphGhost ----------------------------
(***************************************************************************)
(* Concurrency protocol for 1-choice aligned 32-bit MorphGhost             *)
(* (go/ghost.go):                                                          *)
(*   - Every key maps to one home bucket b0 (no alternate bucket, no disp, *)
(*     no cross-word entries, no ver seqlock, no morphSeq cascade).        *)
(*   - Exact -> Bloom morph (under bMu):                                   *)
(*       1. Set ghHdrReset in word 0 (marks bucket transitioning).         *)
(*       2. Write Bloom words 1..31 (mode=0 still; readers retry on reset).*)
(*       3. Publish bloom[0] (mode=1, reset=0) last.                       *)
(*   - bloomAdd (once Bloom): checks resetting=0, bloomIn++, checks        *)
(*     resetBit=0, raises maxCnt in word 0 FIRST, then sets Bloom bit,     *)
(*     bloomIn--.                                                          *)
(*   - advance (resetting expired Bloom b0): advSeq odd, sets resetBit,    *)
(*     resetting=1, waits bloomIn=0, zeros words 1..31 then word 0,        *)
(*     resetting=0, advSeq even.                                           *)
(*   - reader: checks advSeq even, loads word 0; rejects resetBit; scans   *)
(*     exact words or Bloom bits; reloads word 0 last and rechecks advSeq. *)
(*                                                                         *)
(* Variant:                                                                *)
(*   "ok"             - committed protocol                                 *)
(*   "noMorphBracket" - morph omits setting resetBit before writing words  *)
(*   "noReloadW0"     - Bloom reader trusts word 0 loaded before bits      *)
(*   "noBloomIn"      - advance does not wait for bloomIn = 0              *)
(*                                                                         *)
(* Invariants: UpperNotLow, NoZombieBit.                                   *)
(***************************************************************************)
EXTENDS Integers, TLC

CONSTANT Variant

VARIABLES
  mode,       \* "exact" | "bloom"
  resetBit,   \* BOOLEAN (ghHdrReset)
  kExact,     \* BOOLEAN: K sits exact in words[1..31]
  kBloomBit,  \* BOOLEAN: K's Bloom bit is written in words[1..31]
  b0Max,      \* Nat: b0's Bloom maxCnt (0, 5, or 20)
  k2Bit,      \* BOOLEAN: K2's Bloom bit (set after b0Max raised to 20)
  kLiveCnt,   \* Nat: K's live count (5 initially, 0 after advance expires)
  advSeq,     \* Nat: even=quiescent, odd=advance running
  resetting,  \* BOOLEAN
  bloomIn,    \* Nat: in-flight bloomAdds
  mPc,        \* morpher PC
  aPc,        \* bloomAdder PC
  vPc,        \* advancer PC
  rPc,        \* reader PC
  rAs, rMode, rW0, rVal, rBit, rSeen, rBad

vars == <<mode, resetBit, kExact, kBloomBit, b0Max, k2Bit, kLiveCnt,
          advSeq, resetting, bloomIn, mPc, aPc, vPc, rPc,
          rAs, rMode, rW0, rVal, rBit, rSeen, rBad>>

Init ==
  /\ mode = "exact"
  /\ resetBit = FALSE
  /\ kExact = TRUE
  /\ kBloomBit = FALSE
  /\ b0Max = 0
  /\ k2Bit = FALSE
  /\ kLiveCnt = 5
  /\ advSeq = 0
  /\ resetting = FALSE
  /\ bloomIn = 0
  /\ mPc = "m_start"
  /\ aPc = "a_idle"
  /\ vPc = "v_idle"
  /\ rPc = "r_start"
  /\ rAs = 0 /\ rMode = "exact" /\ rW0 = 0 /\ rVal = 0
  /\ rBit = FALSE /\ rSeen = 0 /\ rBad = FALSE

(* Morpher: exact -> Bloom transition on b0 alone *)
MorphBracket ==
  /\ mPc = "m_start"
  /\ IF Variant = "noMorphBracket"
     THEN UNCHANGED resetBit
     ELSE resetBit' = TRUE
  /\ mPc' = "m_words"
  /\ UNCHANGED <<mode, kExact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 advSeq, resetting, bloomIn, aPc, vPc, rPc,
                 rAs, rMode, rW0, rVal, rBit, rSeen, rBad>>

MorphWords ==
  /\ mPc = "m_words"
  /\ kExact' = FALSE
  /\ kBloomBit' = TRUE
  /\ mPc' = "m_pub"
  /\ UNCHANGED <<mode, resetBit, b0Max, k2Bit, kLiveCnt,
                 advSeq, resetting, bloomIn, aPc, vPc, rPc,
                 rAs, rMode, rW0, rVal, rBit, rSeen, rBad>>

MorphPublish ==
  /\ mPc = "m_pub"
  /\ mode' = "bloom"
  /\ b0Max' = 5
  /\ resetBit' = FALSE
  /\ mPc' = "m_done"
  /\ aPc' = "a_check"
  /\ UNCHANGED <<kExact, kBloomBit, k2Bit, kLiveCnt,
                 advSeq, resetting, bloomIn, vPc, rPc,
                 rAs, rMode, rW0, rVal, rBit, rSeen, rBad>>

(* Bloom adder: adds K2 with count 20 once b0 is Bloom (word 0 first, bit second) *)
AddCheck ==
  /\ aPc = "a_check"
  /\ IF mode = "bloom" /\ ~resetting
     THEN /\ bloomIn' = bloomIn + 1
          /\ aPc' = "a_hdr"
     ELSE /\ aPc' = "a_done"
          /\ UNCHANGED bloomIn
  /\ UNCHANGED <<mode, resetBit, kExact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 advSeq, resetting, mPc, vPc, rPc,
                 rAs, rMode, rW0, rVal, rBit, rSeen, rBad>>

AddHdr ==
  /\ aPc = "a_hdr"
  /\ IF mode = "bloom" /\ ~resetBit
     THEN /\ b0Max' = 20
          /\ aPc' = "a_bit"
          /\ UNCHANGED bloomIn
     ELSE /\ bloomIn' = bloomIn - 1
          /\ aPc' = "a_done"
          /\ UNCHANGED b0Max
  /\ UNCHANGED <<mode, resetBit, kExact, kBloomBit, k2Bit, kLiveCnt,
                 advSeq, resetting, mPc, vPc, rPc,
                 rAs, rMode, rW0, rVal, rBit, rSeen, rBad>>

AddBit ==
  /\ aPc = "a_bit"
  /\ k2Bit' = TRUE
  /\ bloomIn' = bloomIn - 1
  /\ aPc' = "a_done"
  /\ UNCHANGED <<mode, resetBit, kExact, kBloomBit, b0Max, kLiveCnt,
                 advSeq, resetting, mPc, vPc, rPc,
                 rAs, rMode, rW0, rVal, rBit, rSeen, rBad>>

(* Advancer: resets expired Bloom b0 back to empty exact *)
AdvStart ==
  /\ vPc = "v_idle"
  /\ mPc = "m_done"
  /\ advSeq' = advSeq + 1
  /\ resetBit' = TRUE
  /\ resetting' = TRUE
  /\ vPc' = "v_wait"
  /\ UNCHANGED <<mode, kExact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 bloomIn, mPc, aPc, rPc,
                 rAs, rMode, rW0, rVal, rBit, rSeen, rBad>>

AdvZero ==
  /\ vPc = "v_wait"
  /\ (Variant = "noBloomIn" \/ bloomIn = 0)
  /\ mode' = "exact"
  /\ resetBit' = FALSE
  /\ kExact' = FALSE
  /\ kBloomBit' = FALSE
  /\ k2Bit' = FALSE
  /\ b0Max' = 0
  /\ kLiveCnt' = 0
  /\ resetting' = FALSE
  /\ advSeq' = advSeq + 1
  /\ vPc' = "v_done"
  /\ UNCHANGED <<bloomIn, mPc, aPc, rPc,
                 rAs, rMode, rW0, rVal, rBit, rSeen, rBad>>

(* Reader: reads K in exact mode or K2 in Bloom mode *)
ReadStart ==
  /\ rPc = "r_start"
  /\ advSeq % 2 = 0
  /\ ~resetBit
  /\ rAs' = advSeq
  /\ rMode' = mode
  /\ rW0' = b0Max
  /\ rSeen' = kLiveCnt
  /\ rVal' = 0
  /\ rBit' = FALSE
  /\ rPc' = (IF mode = "bloom" THEN "r_bloom" ELSE "r_exact")
  /\ UNCHANGED <<mode, resetBit, kExact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 advSeq, resetting, bloomIn, mPc, aPc, vPc, rBad>>

ReadExact ==
  /\ rPc = "r_exact"
  /\ rVal' = (IF kExact THEN 5 ELSE 0)
  /\ rPc' = "r_check"
  /\ UNCHANGED <<mode, resetBit, kExact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 advSeq, resetting, bloomIn, mPc, aPc, vPc,
                 rAs, rMode, rW0, rBit, rSeen, rBad>>

ReadBloom ==
  /\ rPc = "r_bloom"
  /\ rBit' = k2Bit
  /\ rSeen' = (IF k2Bit THEN 20 ELSE rSeen)
  /\ rPc' = "r_check"
  /\ UNCHANGED <<mode, resetBit, kExact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 advSeq, resetting, bloomIn, mPc, aPc, vPc,
                 rAs, rMode, rW0, rVal, rBad>>

ReadCheck ==
  /\ rPc = "r_check"
  /\ IF advSeq /= rAs \/ mode /= rMode \/ resetBit
     THEN /\ rPc' = "r_start"
          /\ UNCHANGED rBad
     ELSE IF rMode = "bloom"
          THEN /\ LET res == (IF rBit THEN (IF Variant = "noReloadW0" THEN rW0 ELSE b0Max) ELSE 0)
                  IN rBad' = (rBit /\ res < 20)
               /\ rPc' = "r_done"
          ELSE /\ rBad' = (rSeen > 0 /\ rVal < rSeen)
               /\ rPc' = "r_done"
  /\ UNCHANGED <<mode, resetBit, kExact, kBloomBit, b0Max, k2Bit, kLiveCnt,
                 advSeq, resetting, bloomIn, mPc, aPc, vPc,
                 rAs, rMode, rW0, rVal, rBit, rSeen>>

Next ==
  \/ MorphBracket \/ MorphWords \/ MorphPublish
  \/ AddCheck \/ AddHdr \/ AddBit
  \/ AdvStart \/ AdvZero
  \/ ReadStart \/ ReadExact \/ ReadBloom \/ ReadCheck
  \/ (mPc = "m_done" /\ vPc = "v_done" /\ rPc = "r_done" /\ aPc \in {"a_idle", "a_done"} /\ UNCHANGED vars)

Spec == Init /\ [][Next]_vars

UpperNotLow == ~rBad
NoZombieBit == (vPc = "v_done" /\ mode = "exact") => (~kBloomBit /\ ~k2Bit)

=============================================================================
