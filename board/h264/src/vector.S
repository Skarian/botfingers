// The board's version of what vector.rs describes and also has in plain Rust.
//
// q0 to q7 are registers of sixteen bytes. Pixels are 0 to 255, but most of these instructions know only
// signed numbers and stop at the limits of those. So 128 is taken from every pixel first and added again
// at the end, both with an exclusive or. All the filters are weighted averages, so they do not notice.
//
// Sums go to the accumulator "qacc", which has room for sixteen numbers of twenty bits; ee.srcmb takes
// them out again, divided and limited to a byte. `n` points to the numbers a function multiplies with, in
// the order in which it needs them.

// \to = the number at \n, sixteen times
.macro number to, n
    ee.vldbc.8.ip \to, \n, 1
.endm
// The place \at on the stack
.macro keep q, at
    addi    a15, a1, \at
    ee.vst.128.ip \q, a15, 0
.endm
.macro back q, at
    addi    a15, a1, \at
    ee.vld.128.ip \q, a15, 0
.endm
.macro limit q, l, at
    addi    a15, \l, \at
    ee.vld.128.ip \q, a15, 0
.endm
// \to = 0 only if all of \q is
.macro any to, q
    ee.movi.32.a \q, \to, 0
    ee.movi.32.a \q, a15, 1
    or      \to, \to, a15
    ee.movi.32.a \q, a15, 2
    or      \to, \to, a15
    ee.movi.32.a \q, a15, 3
    or      \to, \to, a15
.endm
// \out = 255 where \b is further from \a than \d. Uses \t.
.macro far out, t, a, b, d
    ee.vadds.s8 \out, \a, \d
    ee.vsubs.s8 \t, \a, \d
    ee.vcmp.lt.s8 \out, \out, \b
    ee.vcmp.gt.s8 \t, \t, \b
    ee.orq  \out, \out, \t
.endm

// The places to smooth: q5 = 255 for them. p1, p0, q0, q1 are in q0 to q3. Goes to \none if there are none.
.macro places l, none
    limit   q4, \l, 0
    far     q5, q6, q1, q0, q4
    far     q6, q7, q2, q3, q4
    ee.orq  q5, q5, q6
    limit   q4, \l, 16
    ee.vadds.s8 q6, q1, q4
    ee.vsubs.s8 q7, q1, q4
    limit   q4, \l, 32
    ee.vadds.s8 q6, q6, q4
    ee.vsubs.s8 q7, q7, q4
    ee.vcmp.lt.s8 q6, q6, q2
    ee.vcmp.gt.s8 q7, q7, q2
    ee.orq  q5, q5, q6
    ee.orq  q5, q5, q7
    limit   q4, \l, 48
    ee.orq  q5, q5, q4
    ee.notq q5, q5
    any     a14, q5
    beqz    a14, \none
.endm

// q4 = (4 * (q0 - p0) + p1 - q1 + 4) / 8, uses q6 and q7
.macro step_across n
    ee.zero.qacc
    number  q6, \n                  // 4
    ee.vmulas.s8.qacc q2, q6
    number  q7, \n                  // -4
    ee.vmulas.s8.qacc q1, q7
    number  q7, \n                  // 1
    ee.vmulas.s8.qacc q0, q7
    ee.vmulas.s8.qacc q6, q7
    number  q7, \n                  // -1
    ee.vmulas.s8.qacc q3, q7
    movi    a15, 3
    ee.srcmb.s8.qacc q4, a15, 0
.endm

// ---- void v_turn(a, b, step, c, d, step_to)

// Eight of the rows, every other one from \a and \b on. Leaves the pixels of two columns in each of q0 to q7.
.macro half_turn a, b, twice
    ee.vld.128.xp q0, \a, \twice
    ee.vld.128.xp q1, \a, \twice
    ee.vld.128.xp q2, \a, \twice
    ee.vld.128.xp q3, \a, \twice
    ee.vld.128.xp q4, \b, \twice
    ee.vld.128.xp q5, \b, \twice
    ee.vld.128.xp q6, \b, \twice
    ee.vld.128.xp q7, \b, \twice
    ee.vzip.8 q0, q4
    ee.vzip.8 q1, q5
    ee.vzip.8 q2, q6
    ee.vzip.8 q3, q7
    ee.vzip.8 q0, q2
    ee.vzip.8 q1, q3
    ee.vzip.8 q4, q6
    ee.vzip.8 q5, q7
    ee.vzip.8 q0, q1
    ee.vzip.8 q2, q3
    ee.vzip.8 q4, q5
    ee.vzip.8 q6, q7
.endm

    .text
    .align 4
    .global v_turn
    .type v_turn, @function
v_turn:
    entry   a1, 240
    add     a8, a2, a4
    add     a9, a3, a4
    slli    a4, a4, 1
    half_turn a2, a3, a4
    mov     a10, a1
    ee.vst.128.ip q0, a10, 16
    ee.vst.128.ip q1, a10, 16
    ee.vst.128.ip q2, a10, 16
    ee.vst.128.ip q3, a10, 16
    ee.vst.128.ip q4, a10, 16
    ee.vst.128.ip q5, a10, 16
    ee.vst.128.ip q6, a10, 16
    ee.vst.128.ip q7, a10, 16
    half_turn a8, a9, a4
    ee.vst.128.ip q4, a10, 16
    ee.vst.128.ip q5, a10, 16
    ee.vst.128.ip q6, a10, 16
    ee.vst.128.ip q7, a10, 16
    mov     a10, a1
    .irp q, q0, q1, q2, q3
    ee.vld.128.ip q4, a10, 16
    ee.vzip.8 q4, \q
    ee.vst.128.xp q4, a5, a7
    ee.vst.128.xp \q, a5, a7
    .endr
    addi    a11, a1, 127
    addi    a11, a11, 1
    .rept 4
    ee.vld.128.ip q0, a10, 16
    ee.vld.128.ip q1, a11, 16
    ee.vzip.8 q0, q1
    ee.vst.128.xp q0, a6, a7
    ee.vst.128.xp q1, a6, a7
    .endr
    retw
    .size v_turn, . - v_turn

// ---- uint32_t v_edge(at, step, limits, numbers)

// The second pixel from the edge, \p1, on the side of \p0. \p2 is on the stack, and q5 says where to smooth.
// Puts the places where \p2 is near \p0 at \near, and leaves what was added in q6.
.macro second p1, p0, q0, p2, near
    back    q6, \p2
    limit   q7, a4, 0
    ee.vadds.s8 q4, \p0, q7
    ee.vsubs.s8 q7, \p0, q7
    ee.vcmp.lt.s8 q4, q4, q6
    ee.vcmp.gt.s8 q7, q7, q6
    ee.orq  q4, q4, q7
    ee.notq q4, q4
    ee.andq q4, q4, q5
    keep    q4, \near
    ee.zero.qacc
    number  q7, a5                  // 2
    ee.vmulas.s8.qacc q6, q7
    number  q7, a5                  // -4
    ee.vmulas.s8.qacc \p1, q7
    number  q7, a5                  // 1
    ee.vmulas.s8.qacc \p0, q7
    ee.vmulas.s8.qacc \q0, q7
    ee.vmulas.s8.qacc q7, q7
    movi    a15, 2
    ee.srcmb.s8.qacc q6, a15, 0
    limit   q7, a4, 64
    ee.vmin.s8 q6, q6, q7
    limit   q7, a4, 80
    ee.vmax.s8 q6, q6, q7
    ee.andq q6, q6, q4
    ee.vadds.s8 \p1, \p1, q6
.endm

    .align 4
    .global v_edge
    .type v_edge, @function
v_edge:
    entry   a1, 144
    addx2   a6, a3, a3
    sub     a2, a2, a6
    add     a12, a2, a3             // where p1 is
    number  q7, a5                  // -128
    ee.vld.128.xp q6, a2, a3
    ee.vld.128.xp q0, a2, a3
    ee.vld.128.xp q1, a2, a3
    ee.vld.128.xp q2, a2, a3
    ee.vld.128.xp q3, a2, a3
    ee.vld.128.ip q5, a2, 0
    ee.xorq q6, q6, q7
    ee.xorq q0, q0, q7
    ee.xorq q1, q1, q7
    ee.xorq q2, q2, q7
    ee.xorq q3, q3, q7
    ee.xorq q5, q5, q7
    keep    q6, 0
    keep    q5, 16
    places  a4, 1f
    step_across a5
    keep    q4, 32
    mov     a6, a5
    second  q0, q1, q2, 0, 48
    any     a7, q6
    mov     a5, a6
    second  q3, q2, q1, 16, 64
    back    q4, 48
    back    q6, 64
    ee.vadds.s8 q6, q6, q4          // -1 for each side that is even: there it may change by one more
    limit   q4, a4, 80
    ee.vadds.s8 q4, q4, q6
    limit   q7, a4, 64
    ee.vsubs.s8 q7, q7, q6
    back    q6, 32
    ee.vmin.s8 q6, q6, q7
    ee.vmax.s8 q6, q6, q4
    ee.andq q6, q6, q5
    any     a14, q6
    or      a7, a7, a14
    ee.vadds.s8 q1, q1, q6
    ee.vsubs.s8 q2, q2, q6
    number  q7, a5                  // -128
    ee.xorq q0, q0, q7
    ee.xorq q1, q1, q7
    ee.xorq q2, q2, q7
    ee.xorq q3, q3, q7
    ee.vst.128.xp q0, a12, a3
    ee.vst.128.xp q1, a12, a3
    ee.vst.128.xp q2, a12, a3
    ee.vst.128.xp q3, a12, a3
    mov     a2, a7
    retw
1:  movi    a2, 0
    retw
    .size v_edge, . - v_edge

// ---- uint32_t v_edge_strong(at, step, limits, numbers)

// q7 becomes \old where the mask on the stack at \where is 0. Leaves the difference to \old in \t.
.macro choose old, where, t
    ee.xorq q7, q7, \old
    back    \t, \where
    ee.andq \t, \t, q7
    ee.xorq q7, \old, \t
.endm

// One side of the edge, whose pixels are on the stack from \p3 to \q1. a13 is where \p2 belongs, a14 leads
// from there to the edge. Leaves what has changed in q0.
.macro strong p3, p2, p1, p0, q0, q1
    back    q0, \p3
    back    q1, \p2
    back    q2, \p1
    back    q3, \p0
    back    q4, \q0
    back    q5, \q1
    limit   q6, a4, 0
    ee.vadds.s8 q7, q3, q6
    ee.vsubs.s8 q6, q3, q6
    ee.vcmp.lt.s8 q7, q7, q1
    ee.vcmp.gt.s8 q6, q6, q1
    ee.orq  q7, q7, q6
    ee.notq q7, q7
    back    q6, 144
    ee.andq q7, q7, q6
    keep    q7, 160                 // where three pixels change

    ee.zero.qacc
    number  q6, a5                  // 2
    ee.vmulas.s8.qacc q0, q6
    number  q6, a5                  // 3
    ee.vmulas.s8.qacc q1, q6
    number  q6, a5                  // 1
    ee.vmulas.s8.qacc q2, q6
    ee.vmulas.s8.qacc q3, q6
    ee.vmulas.s8.qacc q4, q6
    number  q7, a5                  // 4
    ee.vmulas.s8.qacc q6, q7
    movi    a15, 3
    ee.srcmb.s8.qacc q7, a15, 0
    choose  q1, 160, q0
    number  q6, a5                  // -128
    ee.xorq q7, q7, q6
    ee.vst.128.xp q7, a13, a14

    ee.zero.qacc
    number  q6, a5                  // 1
    ee.vmulas.s8.qacc q1, q6
    ee.vmulas.s8.qacc q2, q6
    ee.vmulas.s8.qacc q3, q6
    ee.vmulas.s8.qacc q4, q6
    number  q7, a5                  // 2
    ee.vmulas.s8.qacc q6, q7
    movi    a15, 2
    ee.srcmb.s8.qacc q7, a15, 0
    choose  q2, 160, q6
    ee.orq  q0, q0, q6
    number  q6, a5                  // -128
    ee.xorq q7, q7, q6
    ee.vst.128.xp q7, a13, a14

    ee.zero.qacc
    number  q6, a5                  // 1
    ee.vmulas.s8.qacc q1, q6
    ee.vmulas.s8.qacc q5, q6
    number  q6, a5                  // 2
    ee.vmulas.s8.qacc q2, q6
    ee.vmulas.s8.qacc q3, q6
    ee.vmulas.s8.qacc q4, q6
    ee.vmulas.s8.qacc q6, q6
    movi    a15, 3
    ee.srcmb.s8.qacc q1, a15, 0     // for three pixels
    ee.zero.qacc
    number  q7, a5                  // 2
    ee.vmulas.s8.qacc q2, q7
    number  q6, a5                  // 1
    ee.vmulas.s8.qacc q3, q6
    ee.vmulas.s8.qacc q5, q6
    ee.vmulas.s8.qacc q6, q7
    movi    a15, 2
    ee.srcmb.s8.qacc q7, a15, 0     // for one
    choose  q3, 128, q6
    ee.xorq q1, q1, q7
    back    q6, 160
    ee.andq q1, q1, q6
    ee.xorq q7, q7, q1
    ee.xorq q1, q7, q3
    ee.orq  q0, q0, q1
    number  q6, a5                  // -128
    ee.xorq q7, q7, q6
    ee.vst.128.xp q7, a13, a14
.endm

    .align 4
    .global v_edge_strong
    .type v_edge_strong, @function
v_edge_strong:
    entry   a1, 224
    slli    a6, a3, 2
    sub     a2, a2, a6
    add     a12, a2, a3             // where p2 is
    addi    a13, a1, 0
    number  q7, a5                  // -128
    .rept 8
    ee.vld.128.xp q6, a2, a3
    ee.xorq q6, q6, q7
    ee.vst.128.ip q6, a13, 16
    .endr
    back    q0, 32
    back    q1, 48
    back    q2, 64
    back    q3, 80
    places  a4, 1f
    keep    q5, 128
    limit   q4, a4, 64
    far     q6, q7, q1, q2, q4
    ee.notq q6, q6
    ee.andq q6, q6, q5
    keep    q6, 144
    mov     a6, a5
    mov     a13, a12
    mov     a14, a3
    strong  0, 16, 32, 48, 64, 80
    any     a7, q0
    mov     a5, a6
    addx4   a13, a3, a12            // where q2 is
    add     a13, a13, a3
    neg     a14, a3
    strong  112, 96, 80, 64, 48, 32
    mov     a2, a7
    retw
1:  movi    a2, 0
    retw
    .size v_edge_strong, . - v_edge_strong

// ---- uint32_t v_edge_colour(u, v, step, limits, numbers), and the strong one

.macro colour_rows
    slli    a15, a4, 1
    sub     a2, a2, a15
    sub     a3, a3, a15
    add     a12, a2, a4             // where p0 is
    add     a13, a3, a4
    number  q7, a6                  // -128
    .irp q, q0, q1, q2, q3
    ee.vld.l.64.xp \q, a2, a4
    ee.vld.h.64.xp \q, a3, a4
    ee.xorq \q, \q, q7
    .endr
    places  a5, 1f
.endm
.macro colour_done
    any     a2, q4
    number  q7, a6                  // -128
    ee.xorq q1, q1, q7
    ee.xorq q2, q2, q7
    ee.vst.l.64.xp q1, a12, a4
    ee.vst.h.64.xp q1, a13, a4
    ee.vst.l.64.xp q2, a12, a4
    ee.vst.h.64.xp q2, a13, a4
    retw
1:  movi    a2, 0
    retw
.endm

    .align 4
    .global v_edge_colour
    .type v_edge_colour, @function
v_edge_colour:
    entry   a1, 48
    colour_rows
    step_across a6
    limit   q7, a5, 64
    ee.vmin.s8 q4, q4, q7
    limit   q7, a5, 80
    ee.vmax.s8 q4, q4, q7
    ee.andq q4, q4, q5
    ee.vadds.s8 q1, q1, q4
    ee.vsubs.s8 q2, q2, q4
    colour_done
    .size v_edge_colour, . - v_edge_colour

    .align 4
    .global v_edge_colour_strong
    .type v_edge_colour_strong, @function
v_edge_colour_strong:
    entry   a1, 48
    colour_rows
    number  q6, a6                  // 1
    number  q7, a6                  // 2
    movi    a15, 2
    ee.zero.qacc
    ee.vmulas.s8.qacc q0, q7
    ee.vmulas.s8.qacc q1, q6
    ee.vmulas.s8.qacc q3, q6
    ee.vmulas.s8.qacc q6, q7
    ee.srcmb.s8.qacc q4, a15, 0
    ee.zero.qacc
    ee.vmulas.s8.qacc q3, q7
    ee.vmulas.s8.qacc q2, q6
    ee.vmulas.s8.qacc q0, q6
    ee.vmulas.s8.qacc q6, q7
    ee.srcmb.s8.qacc q6, a15, 0
    ee.xorq q4, q4, q1
    ee.andq q4, q4, q5
    ee.xorq q1, q1, q4
    ee.xorq q6, q6, q2
    ee.andq q6, q6, q5
    ee.xorq q2, q2, q6
    colour_done
    .size v_edge_colour_strong, . - v_edge_colour_strong

// ---- void v_half_h(from, to, rows, numbers)

.macro half_numbers n
    number  q4, \n                  // 1
    number  q5, \n                  // -5
    number  q6, \n                  // 20
    number  q7, \n                  // 16
    number  q3, \n                  // -128
.endm

    .align 4
    .global v_half_h
    .type v_half_h, @function
v_half_h:
    entry   a1, 32
    half_numbers a5
    movi    a6, 5
    movi    a7, 32
1:  ee.ld.128.usar.ip q0, a2, 16
    ee.vld.128.ip q1, a2, 16
    ee.src.q q0, q0, q1
    ee.src.q q1, q1, q1
    ee.xorq q0, q0, q3
    ee.xorq q1, q1, q3
    ee.zero.qacc
    ee.vmulas.s8.qacc q0, q4
    ee.srci.2q q1, q0, 0            // the next pixel becomes the first
    ee.vmulas.s8.qacc q0, q5
    ee.srci.2q q1, q0, 0
    ee.vmulas.s8.qacc q0, q6
    ee.srci.2q q1, q0, 0
    ee.vmulas.s8.qacc q0, q6
    ee.srci.2q q1, q0, 0
    ee.vmulas.s8.qacc q0, q5
    ee.srci.2q q1, q0, 0
    ee.vmulas.s8.qacc q0, q4
    ee.vmulas.s8.qacc q7, q4
    ee.srcmb.s8.qacc q2, a6, 0
    ee.xorq q2, q2, q3
    ee.vst.128.xp q2, a3, a7
    addi    a4, a4, -1
    bnez    a4, 1b
    retw
    .size v_half_h, . - v_half_h

// ---- void v_half_v(from, to, rows, numbers)

    .align 4
    .global v_half_v
    .type v_half_v, @function
v_half_v:
    entry   a1, 384
    half_numbers a5
    mov     a8, a1
    addi    a9, a4, 5
1:  ee.ld.128.usar.ip q0, a2, 16
    ee.vld.128.ip q1, a2, 16
    ee.src.q q0, q0, q1
    ee.xorq q0, q0, q3
    ee.vst.128.ip q0, a8, 16
    addi    a9, a9, -1
    bnez    a9, 1b
    mov     a8, a1
    movi    a6, 5
    movi    a7, 32
2:  ee.vld.128.ip q0, a8, 16
    ee.zero.qacc
    ee.vmulas.s8.qacc.ld.ip q1, a8, 16, q0, q4
    ee.vmulas.s8.qacc.ld.ip q0, a8, 16, q1, q5
    ee.vmulas.s8.qacc.ld.ip q1, a8, 16, q0, q6
    ee.vmulas.s8.qacc.ld.ip q0, a8, 16, q1, q6
    ee.vmulas.s8.qacc.ld.ip q1, a8, -64, q0, q5
    ee.vmulas.s8.qacc q1, q4
    ee.vmulas.s8.qacc q7, q4
    ee.srcmb.s8.qacc q2, a6, 0
    ee.xorq q2, q2, q3
    ee.vst.128.xp q2, a3, a7
    addi    a4, a4, -1
    bnez    a4, 2b
    retw
    .size v_half_v, . - v_half_v

// ---- void v_half_hv(from, to, rows, numbers), with sixteen bits for each pixel between the two filters

    .align 4
    .global v_half_hv
    .type v_half_hv, @function
v_half_hv:
    entry   a1, 1056
    mov     a8, a1
    addi    a9, a4, 5
1:  ee.ld.128.usar.ip q0, a2, 16
    ee.vld.128.ip q1, a2, 16
    ee.src.q q0, q0, q1
    ee.src.q q1, q1, q1
    ee.zero.q q2
    ee.zero.q q3
    ee.vzip.8 q0, q2
    ee.vzip.8 q1, q3
    ee.vst.128.ip q0, a8, 16
    ee.vst.128.ip q2, a8, 16
    ee.vst.128.ip q1, a8, 16
    addi    a9, a9, -1
    bnez    a9, 1b

    ee.vldbc.16.ip q4, a5, 2        // 1
    ee.vldbc.16.ip q5, a5, 2        // -5
    ee.vldbc.16.ip q6, a5, 2        // 20
    ee.vldbc.16.ip q7, a5, 2        // 16, which later rounds
    movi    a6, 0
    movi    a7, 48
    movi    a13, 3
    mov     a12, a1
2:  mov     a8, a12                 // down, eight columns at once; the results replace what is used up
    mov     a10, a12
    mov     a9, a4
3:  ee.vld.128.xp q0, a8, a7
    ee.zero.qacc
    ee.vmulas.s16.qacc.ld.ip q1, a8, 48, q0, q4
    ee.vmulas.s16.qacc.ld.ip q0, a8, 48, q1, q5
    ee.vmulas.s16.qacc.ld.ip q1, a8, 48, q0, q6
    ee.vmulas.s16.qacc.ld.ip q0, a8, 48, q1, q6
    ee.vmulas.s16.qacc.ld.ip q1, a8, -192, q0, q5
    ee.vmulas.s16.qacc q1, q4
    ee.srcmb.s16.qacc q2, a6, 0
    ee.vadds.s16 q2, q2, q7
    ee.vst.128.xp q2, a10, a7
    addi    a9, a9, -1
    bnez    a9, 3b
    addi    a12, a12, 16
    addi    a13, a13, -1
    bnez    a13, 2b

    ee.vldbc.16 q7, a5              // 255
    mov     a8, a1
    movi    a6, 10
    movi    a7, 32
4:                                  // and to the right
    .irp q, q2, q3
    ee.vld.128.ip q0, a8, 16
    ee.vld.128.ip q1, a8, 0
    ee.zero.qacc
    ee.vmulas.s16.qacc q0, q4
    ee.srci.2q q1, q0, 1
    ee.vmulas.s16.qacc q0, q5
    ee.srci.2q q1, q0, 1
    ee.vmulas.s16.qacc q0, q6
    ee.srci.2q q1, q0, 1
    ee.vmulas.s16.qacc q0, q6
    ee.srci.2q q1, q0, 1
    ee.vmulas.s16.qacc q0, q5
    ee.srci.2q q1, q0, 1
    ee.vmulas.s16.qacc q0, q4
    ee.srcmb.s16.qacc \q, a6, 0
    .endr
    addi    a8, a8, 16
    ee.zero.q q0
    ee.vmax.s16 q2, q2, q0
    ee.vmax.s16 q3, q3, q0
    ee.vmin.s16 q2, q2, q7
    ee.vmin.s16 q3, q3, q7
    ee.vunzip.8 q2, q3
    ee.vst.128.xp q2, a3, a7
    addi    a4, a4, -1
    bnez    a4, 4b
    retw
    .size v_half_hv, . - v_half_hv

// ---- void v_average(to, from, rows): (a + b + 1) / 2 = (a | b) - (a ^ b) / 2

    .align 4
    .global v_average
    .type v_average, @function
v_average:
    entry   a1, 48
    movi    a5, 1
    s8i     a5, a1, 0
    movi    a5, -128
    s8i     a5, a1, 1
    mov     a6, a1
    number  q6, a6                  // 1
    number  q7, a6                  // -128
    ssai    1
    movi    a7, 32
1:  ee.ld.128.usar.ip q1, a3, 16
    ee.vld.128.ip q2, a3, 16
    ee.src.q q1, q1, q2
    ee.vld.128.ip q0, a2, 0
    ee.xorq q1, q1, q7
    ee.xorq q0, q0, q7
    ee.orq  q2, q0, q1
    ee.xorq q0, q0, q1
    ee.vmul.s8 q0, q0, q6
    ee.vsubs.s8 q2, q2, q0
    ee.xorq q2, q2, q7
    ee.vst.128.xp q2, a2, a7
    addi    a4, a4, -1
    bnez    a4, 1b
    retw
    .size v_average, . - v_average

// ---- void v_blend(from, to, rows, numbers)

.macro blend_row a, b
    ee.ld.128.usar.xp \a, a2, a7
    ee.src.q \a, \a, \a
    ee.ld.128.usar.xp \b, a8, a7
    ee.src.q \b, \b, \b
    ee.xorq \a, \a, q6
    ee.xorq \b, \b, q6
.endm
.macro blended a, b, c, d
    mov     a9, a5
    number  q4, a9
    ee.zero.qacc
    ee.vmulas.s8.qacc.ldbc.incp q4, a9, \a, q4
    ee.vmulas.s8.qacc.ldbc.incp q4, a9, \b, q4
    ee.vmulas.s8.qacc.ldbc.incp q4, a9, \c, q4
    ee.vmulas.s8.qacc.ldbc.incp q4, a9, \d, q4
    ee.vmulas.s8.qacc q5, q4
    ee.srcmb.s8.qacc q7, a6, 0
    ee.xorq q7, q7, q6
    ee.vst.128.xp q7, a3, a7
.endm

    .align 4
    .global v_blend
    .type v_blend, @function
v_blend:
    entry   a1, 32
    number  q5, a5                  // 32
    number  q6, a5                  // -128
    addi    a8, a2, 1
    movi    a6, 6
    movi    a7, 32
    blend_row q0, q1
1:  blend_row q2, q3
    blended q0, q1, q2, q3
    blend_row q0, q1
    blended q2, q3, q0, q1
    addi    a4, a4, -2
    bnez    a4, 1b
    retw
    .size v_blend, . - v_blend
