/* A union whose members overlap a function pointer, a _Bool and an array of
   _Bool, so writing one member and reading another reinterprets its bytes;
   P is the same under pack(1), so its function pointer is read unaligned. */
typedef int (*cb_t)(int);
union U {
  long long i;
  cb_t cb;
  _Bool b;
  _Bool bs[4];
};
#pragma pack(push, 1)
union P {
  unsigned char c[9];
  cb_t cb;
  _Bool b;
};
#pragma pack(pop)
union U o_make(void);
union P o_make_packed(void);
int o_call(union U u, int x);
