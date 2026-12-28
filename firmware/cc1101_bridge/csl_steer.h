// Where the sample of a device falls between two wake-up frames of an anchored train.
//
// A device misses the train about half of the time when its sample falls in a zone of about 700 us
// of the wake frame step. The logs of a plant with 9 devices put that zone 1700 to 2400 us after a
// multiple of the step, counted from the start instant of the train. The train starts up to one
// step earlier, so that the predicted sample lands half a step away from the middle of the zone.
// The method comes from github.com/aavdiere/tado-bridge-firmware (MIT), src/csl_steer.h.
//
// No Arduino header here: firmware/test/csl_steer_test.cpp compiles this file on the host.
#pragma once

#include <stdint.h>

namespace steer {

// From one wake frame to the next on a CC1101, measured from the number of frames in a train.
static const int64_t STEP_US = 4005;
static const int64_t ZONE_LO_US = 1700;
static const int64_t ZONE_HI_US = 2400;
static const int64_t TARGET_US = 35;
// An error of the prediction that puts the first attempt in the zone keeps the retry out of it.
static const int64_t RETRY_TARGET_US = TARGET_US + 1100;

// A younger anchor says little: one CSL phase unit of 320 us is 16 ppm of 20 s.
static const uint32_t DRIFT_MIN_AGE_S = 20;
// A larger error is a late stamp or a device that moved its samples, and no clock drift.
static const int64_t DRIFT_MAX_PPM = 30;
static const int64_t DRIFT_NOISE_US = 640;
static const int64_t DRIFT_MAX_AGE_S = 3600;

// The clock of one device against the clock of the bridge: the mean of the recent errors,
// weighted by the age of the anchor.
struct Drift {
  int32_t errUs;
  int32_t ageS;
};

// errUs is the new sample less the one that the old anchor predicts.
static inline void driftAdd(Drift *d, int64_t errUs, uint32_t ageS) {
  if (ageS < DRIFT_MIN_AGE_S || (int64_t)ageS > DRIFT_MAX_AGE_S) return;
  int64_t limit = DRIFT_NOISE_US + DRIFT_MAX_PPM * (int64_t)ageS;
  if (errUs > limit || errUs < -limit) return;
  d->errUs = d->errUs * 3 / 4 + (int32_t)errUs;
  d->ageS = d->ageS * 3 / 4 + (int32_t)ageS;
}

// How much later than the grid of the anchor the device samples, ageS after the anchor.
static inline int64_t driftOffsetUs(const Drift *d, uint32_t ageS) {
  if (d->ageS == 0) return 0;
  int64_t limit = DRIFT_MAX_PPM * (int64_t)ageS;
  int64_t offset = (int64_t)d->errUs * (int64_t)ageS / d->ageS;
  if (offset > limit) return limit;
  return offset < -limit ? -limit : offset;
}

// How much earlier a train starts, 0 to STEP_US - 1. leadUs runs from the start without the shift
// to the predicted sample.
static inline uint32_t shiftUs(int64_t leadUs, bool retry) {
  int64_t shift = ((retry ? RETRY_TARGET_US : TARGET_US) - leadUs) % STEP_US;
  return (uint32_t)(shift < 0 ? shift + STEP_US : shift);
}

}  // namespace steer
