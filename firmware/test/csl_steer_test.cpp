// Host test of firmware/cc1101_bridge/csl_steer.h:
//   g++ -std=c++17 -Wall -Wextra -Werror firmware/test/csl_steer_test.cpp -o steer_test && ./steer_test
#include <cstdio>
#include <cstdlib>
#include <random>

#include "../cc1101_bridge/csl_steer.h"

static void check(bool ok, const char *what) {
  if (ok) return;
  std::printf("FAIL: %s\n", what);
  std::exit(1);
}

static int64_t mod(int64_t v) {
  v %= steer::STEP_US;
  return v < 0 ? v + steer::STEP_US : v;
}

static bool inZone(int64_t lead) {
  return mod(lead) >= steer::ZONE_LO_US && mod(lead) < steer::ZONE_HI_US;
}

static int64_t guardUs(uint32_t ageS) { return 40000 + 30 * (int64_t)ageS; }

static void testShift() {
  for (int64_t lead = -20000; lead < 520000; lead++) {
    for (bool retry : {false, true}) {
      int64_t shift = steer::shiftUs(lead, retry);
      check(shift >= 0 && shift < steer::STEP_US, "the shift is below one step");
      check(mod(lead + shift) == (retry ? steer::RETRY_TARGET_US : steer::TARGET_US), "the sample is on the target");
    }
  }
}

static void testRetryLeavesTheZone() {
  for (int64_t err = 0; err < steer::STEP_US; err++) {
    check(!(inZone(steer::TARGET_US + err) && inZone(steer::RETRY_TARGET_US + err)),
          "no error puts both attempts in the zone");
  }
  check(!inZone(steer::TARGET_US) && !inZone(steer::RETRY_TARGET_US), "both targets are outside the zone");
}

static void testDriftBounds() {
  steer::Drift d = {};
  check(steer::driftOffsetUs(&d, 600) == 0, "no estimate, no offset");
  steer::driftAdd(&d, 100, 19);
  steer::driftAdd(&d, 18000, 100);
  steer::driftAdd(&d, -400000, 100);
  steer::driftAdd(&d, 100, 4000000);
  check(d.ageS == 0, "a young anchor, a late stamp and a moved grid are left out");
  for (int i = 0; i < 1000; i++) steer::driftAdd(&d, 108640, 3600);
  check(steer::driftOffsetUs(&d, 4000000) == 30LL * 4000000, "the offset stays in 30 ppm");
}

// Devices of -25 to +25 ppm, anchors 1 to 600 s old, an Enhanced ACK phase in units of 320 us.
// latePct of the stamps are up to 20 ms late. Returns the share of trains with the sample in the zone.
static double simulate(bool steered, int latePct) {
  std::mt19937 rng(1);
  int trains = 0, hits = 0;
  for (int ppm = -25; ppm <= 25; ppm++) {
    steer::Drift d = {};
    int64_t noise = 0;
    for (int i = 0; i < 2000; i++) {
      uint32_t age = 1 + rng() % 600;
      int64_t lead = guardUs(age);
      if (steered) lead += steer::shiftUs(lead + steer::driftOffsetUs(&d, age), false);
      if (i >= 10) {
        trains++;
        hits += inZone(lead + (int64_t)ppm * age - noise);
      }
      int64_t next = (int64_t)(rng() % 320) - 160;
      if ((int)(rng() % 100) < latePct) next += rng() % 20000;
      steer::driftAdd(&d, (int64_t)ppm * age - noise + next, age);
      noise = next;
    }
  }
  return 100.0 * hits / trains;
}

int main() {
  testShift();
  testRetryLeavesTheZone();
  testDriftBounds();
  double before = simulate(false, 0), after = simulate(true, 0), late = simulate(true, 30);
  std::printf("samples in the zone: %.1f %% not steered, %.2f %% steered, %.1f %% with 30 %% late stamps\n", before,
              after, late);
  check(before > 10, "the simulation reaches the zone without the shift");
  check(after < 0.5, "a steered train keeps the sample out of the zone");
  check(late < before, "late stamps do not make it worse than no steering");
  std::puts("ok");
}
