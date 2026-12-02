/* o_make and o_make_packed store add1 in the union's function pointer;
   o_call calls it. */
#include "o.h"

static int add1(int x) { return x + 1; }

union U o_make(void) {
  union U u;
  u.i = 0;
  u.cb = add1;
  return u;
}

union P o_make_packed(void) {
  union P p;
  p.c[8] = 0;
  p.cb = add1;
  return p;
}

int o_call(union U u, int x) { return u.cb(x); }
