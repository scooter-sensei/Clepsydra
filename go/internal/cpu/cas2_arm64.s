//go:build linux || (darwin && !ios)

#include "textflag.h"

// func CAS2(p *uint64, old0, old1, new0, new1 uint64) bool
//
// CASPAL compares R2, R3 with the 16 bytes at R0, stores R4, R5 there if they
// are equal, and loads what it found into R2, R3. The assembler's CASPD is
// CASP, which orders nothing, so the instruction is written out.
TEXT ·CAS2(SB), NOSPLIT, $0-41
	MOVD p+0(FP), R0
	LDP old0+8(FP), (R2, R3)
	LDP new0+24(FP), (R4, R5)
	MOVD R2, R6
	MOVD R3, R7
	WORD $0x4862FC04 // CASPAL X2, X3, X4, X5, [X0]
	CMP R2, R6
	CCMP EQ, R3, R7, $0
	CSET EQ, R0
	MOVB R0, ret+40(FP)
	RET
