// Host test of the listen before talk counts: the level buckets and the bytes on the wire.
#include <cstdio>

#include "../cc1101_bridge/lbt_count.h"

static int failures = 0;

static void check(bool ok, const char *what) {
  if (ok) return;
  failures++;
  std::printf("FAIL: %s\n", what);
}

int main() {
  using namespace lbtcount;
  const int offset = 74;
  auto at = [&](double dbm) { return bucket((int8_t)(2 * (dbm + offset)), offset); };
  check(at(-120) == 0, "a level under every edge is in the first bucket");
  check(at(-100.5) == 0 && at(-100) == 1, "a level on an edge is in the bucket above it");
  check(at(-88.5) == 3 && at(-88) == 4, "half a dB decides at -88 dBm");
  check(at(-80) == 6 && at(-70) == 7 && at(-20) == 7, "the last bucket has no upper edge");

  Counts c = {};
  c.cause[CLEAR] = 0x01020304;
  c.cause[WINDOW] = 7;
  c.level[REFUSAL][BUCKETS - 1] = 9;
  uint8_t out[WIRE_LEN];
  wire(c, out);
  check(WIRE_LEN == 92, "the reply has 92 bytes");
  check(out[0] == 1 && out[1] == 2 && out[2] == 3 && out[3] == 4, "values are big endian");
  check(out[4 * WINDOW + 3] == 7, "the causes come first");
  check(out[WIRE_LEN - 1] == 9, "the refusal histogram comes last");

  if (failures == 0) std::printf("ok\n");
  return failures != 0;
}
