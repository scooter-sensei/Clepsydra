#include "textflag.h"

// Lane masks for the overflow table's words: three 21-bit lanes at bits 0,
// 21 and 42, each an entry whose fingerprint is its bits 7-20.
DATA ghscanFM<>+0(SB)/8, $0x7ffe03fff01fff80 // each lane's fingerprint bits
DATA ghscanFM<>+8(SB)/8, $0x7ffe03fff01fff80
GLOBL ghscanFM<>(SB), RODATA|NOPTR, $16
DATA ghscanL<>+0(SB)/8, $0x0002000010000080 // each lane's bit 7
DATA ghscanL<>+8(SB)/8, $0x0002000010000080
GLOBL ghscanL<>(SB), RODATA|NOPTR, $16
DATA ghscanH<>+0(SB)/8, $0x4000020000100000 // each lane's bit 20
DATA ghscanH<>+8(SB)/8, $0x4000020000100000
GLOBL ghscanH<>(SB), RODATA|NOPTR, $16
DATA ghscanH0<>+0(SB)/8, $0x4000020000000000 // lanes 1 and 2: lane 0 of word 0 holds the floors
DATA ghscanH0<>+8(SB)/8, $0x4000020000000000
GLOBL ghscanH0<>(SB), RODATA|NOPTR, $16

// MATCH leaves in x each lane's bit 20 set if the lane's fingerprint may
// equal the pattern's (X0), for the lanes h selects: y = (x^pat)&FM, then
// (y-L) &^ y & h. A lane of y that is zero always sets its bit; one that
// isn't sets it only when a zero lane below it borrowed.
#define MATCH(x, h) \
	PXOR  X0, x; \
	PAND  X8, x; \
	MOVO  x, X14; \
	PSUBQ X9, X14; \
	PANDN X14, x; \
	PAND  h, x

// func GhScan(a, b *uint64, pat uint64) (hit bool, wa, wb uint64)
TEXT ·GhScan(SB), NOSPLIT, $0-48
	MOVQ a+0(FP), AX
	MOVQ b+8(FP), BX
	MOVQ pat+16(FP), CX
	MOVQ CX, X0
	PUNPCKLQDQ X0, X0
	MOVOU ghscanFM<>(SB), X8
	MOVOU ghscanL<>(SB), X9
	MOVOU ghscanH<>(SB), X10
	MOVOU ghscanH0<>(SB), X11

	// Each bucket's entries: words 2-7 (aligned 16-byte loads), then word 1.
	MOVO 16(AX), X1
	MOVO 32(AX), X2
	MOVO 48(AX), X3
	MOVQ 8(AX), X7
	MOVO 16(BX), X4
	MOVO 32(BX), X5
	MOVO 48(BX), X6
	MOVQ 8(BX), X12
	PUNPCKLQDQ X12, X7

	// The floors' words last: an add that pushes a history out raises the
	// floor before it overwrites the entry, so a read that loads the entry
	// first finds the history in one or the other. Loads are not reordered
	// with other loads on amd64.
	MOVQ 0(AX), R8
	MOVQ 0(BX), R9
	MOVQ R8, X12
	MOVQ R9, X13
	PUNPCKLQDQ X13, X12

	MATCH(X1, X10)
	MATCH(X2, X10)
	MATCH(X3, X10)
	MATCH(X4, X10)
	MATCH(X5, X10)
	MATCH(X6, X10)
	MATCH(X7, X10)
	MATCH(X12, X11)
	POR X2, X1
	POR X3, X1
	POR X4, X1
	POR X5, X1
	POR X6, X1
	POR X7, X1
	POR X12, X1
	PSHUFD $0x4e, X1, X2
	POR X2, X1
	MOVQ X1, R10
	TESTQ R10, R10
	SETNE hit+24(FP)
	MOVQ R8, wa+32(FP)
	MOVQ R9, wb+40(FP)
	RET
