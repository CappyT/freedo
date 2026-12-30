// Counts of the listen before talk: why it held a transmission back, and at which level. Every
// cause answers the host with the same status 1B, so only these counts tell them apart.
#pragma once
#include <stddef.h>
#include <stdint.h>
#include <string.h>

namespace lbtcount {

enum Cause : uint8_t {
  CLEAR = 0,     // a listen that found the channel clear
  LEVEL,         // a listen with a sample at or above the threshold
  SYNC,          // a listen with a sync word in PKTSTATUS
  FIFO,          // a first frame held back by bytes in the RX FIFO
  REFUSED,       // a first frame whose STX the chip refused (CCA_MODE=3)
  CARRIER,       // the part of REFUSED with the carrier sense bit of the chip set
  WINDOW,        // a job whose wake window ended before a clear listen
  CAUSES
};

enum Histogram : uint8_t { LISTEN = 0, REFUSAL = 1, HISTOGRAMS };

// The upper edges of the level buckets in dBm. The last bucket has no upper edge.
static const int8_t EDGE_DBM[] = {-100, -96, -92, -88, -84, -80, -70};
static const uint8_t BUCKETS = sizeof(EDGE_DBM) + 1;
static const size_t WIRE_LEN = 4 * (CAUSES + HISTOGRAMS * BUCKETS);

struct Counts {
  uint32_t cause[CAUSES];
  uint32_t level[HISTOGRAMS][BUCKETS];
};

// The bucket of a RSSI register value: signed half dB steps above -offsetDbm.
inline uint8_t bucket(int8_t rssiRaw, int offsetDbm) {
  uint8_t i = 0;
  while (i < BUCKETS - 1 && (int)rssiRaw >= 2 * ((int)EDGE_DBM[i] + offsetDbm)) i++;
  return i;
}

// The causes, then the two histograms, each value as uint32 big endian.
inline void wire(const Counts &c, uint8_t out[WIRE_LEN]) {
  static_assert(sizeof(Counts) == WIRE_LEN, "Counts holds uint32 values only");
  uint32_t v[WIRE_LEN / 4];
  memcpy(v, &c, sizeof(v));
  for (size_t i = 0; i < WIRE_LEN / 4; i++) {
    for (uint8_t b = 0; b < 4; b++) out[4 * i + b] = (uint8_t)(v[i] >> (24 - 8 * b));
  }
}

}  // namespace lbtcount
