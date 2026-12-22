// The crystal of the board. The bootloader and the core of Arduino take every ESP32 for one with a
// 40 MHz crystal, but some boards have 26 MHz. All clocks of such a board run at 26/40 of their
// rate, so its serial port answers at no rate that the host tries.
#pragma once

#include "esp_private/esp_clk.h"
#include "soc/rtc.h"

namespace crystal {

// Only the ESP32 comes with a 26 MHz crystal.
#if CONFIG_IDF_TARGET_ESP32

// The internal RC oscillator, about 8.5 MHz, divided by 256. It is only good to some percent, and
// that tells 26 MHz from 40 MHz.
static const uint32_t RC_HZ = 8500000 / 256;
static const uint32_t RC_CYCLES = 100;

// Measures the crystal against the RC oscillator, in MHz.
static uint32_t measure() {
  const bool rc = rtc_clk_8m_enabled(), divided = rtc_clk_8md256_enabled();
  if (!rc || !divided) {
    rtc_clk_8m_enable(true, true);
    delayMicroseconds(100);
  }
  // The period in microseconds with 19 fraction bits, counted in cycles of a crystal of the
  // frequency that is set now.
  const uint64_t period = rtc_clk_cal(RTC_CAL_8MD256, RC_CYCLES);
  if (!rc || !divided) rtc_clk_8m_enable(rc, divided);
  return (uint32_t)((period * rtc_clk_xtal_freq_get() * RC_HZ / 1000000) >> 19);
}

#endif

// Sets the clocks for a 26 MHz crystal when the board has one. It runs before the sketch starts
// anything that needs a clock. A board with 40 MHz keeps its clocks as they are.
static void begin() {
#if CONFIG_IDF_TARGET_ESP32
  if (rtc_clk_xtal_freq_get() != SOC_XTAL_FREQ_40M) return;
  const uint32_t mhz = measure();
  if (mhz < 21 || mhz > 32) return;
  rtc_cpu_freq_config_t cpu;
  rtc_clk_cpu_freq_get_config(&cpu);
  rtc_clk_xtal_freq_update(SOC_XTAL_FREQ_26M);
  // This goes over the crystal and starts the PLL again, now with the factors for 26 MHz.
  rtc_clk_cpu_freq_set_config(&cpu);
  esp_clk_slowclk_cal_set(rtc_clk_cal(RTC_CAL_RTC_MUX, 1024));
#endif
}

}  // namespace crystal
