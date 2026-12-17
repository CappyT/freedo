// Firmware update over the link in use (CMD_FLASH). The new image goes to the application
// partition that does not run, so a broken transfer changes nothing.
//
// The bootloader starts a new image on trial. It stays only when a host loads the radio
// configuration (CMD_CONFIGURED) within TRIAL_MS. Otherwise the bridge starts the previous
// image again, and so does any reset before that.
//
// The radio task owns all of it.
#pragma once

#include <esp_ota_ops.h>

#include "mbedtls/sha256.h"

// The Arduino start would accept a new image at once.
extern "C" bool verifyRollbackLater() { return true; }

namespace ota {

static const uint8_t OP_BEGIN = 1;  // [size:4][sha256:32]
static const uint8_t OP_DATA = 2;   // [offset:4][bytes]
static const uint8_t OP_END = 3;
static const uint32_t TRIAL_MS = 180000;
static const uint32_t RESTART_MS = 500;  // the reply to OP_END leaves first

static const esp_partition_t *part;
static esp_ota_handle_t handle;
static mbedtls_sha256_context sha;
static uint8_t want[32];
static uint32_t size, got;
static bool writing;
static bool trial;
static uint32_t restartAtMs;

static uint32_t be32(const uint8_t *p) {
  return ((uint32_t)p[0] << 24) | ((uint32_t)p[1] << 16) | ((uint32_t)p[2] << 8) | p[3];
}

static void abandon() {
  if (writing) esp_ota_abort(handle);
  writing = false;
}

static void begin() {
  mbedtls_sha256_init(&sha);
  esp_ota_img_states_t state;
  trial = esp_ota_get_state_partition(esp_ota_get_running_partition(), &state) == ESP_OK &&
          state == ESP_OTA_IMG_PENDING_VERIFY;
}

// The host configured the radio, so this image can stay.
static void accept() {
  if (trial && esp_ota_mark_app_valid_cancel_rollback() == ESP_OK) trial = false;
}

static void poll() {
  if (restartAtMs != 0 && (int32_t)(millis() - restartAtMs) >= 0) esp_restart();
  if (trial && millis() > TRIAL_MS) esp_ota_mark_app_invalid_rollback_and_reboot();
}

// Runs one request. The reply of a good one is the number of bytes written so far. A repeated
// OP_DATA, whose reply was lost, gets the same reply and writes nothing.
static bool run(const uint8_t *p, uint16_t len) {
  esp_task_wdt_reset();
  if (len == 37 && p[0] == OP_BEGIN) {
    abandon();
    size = be32(p + 1);
    got = 0;
    part = esp_ota_get_next_update_partition(nullptr);
    if (part == nullptr || size == 0 || size > part->size) return false;
    // Sequential writes erase sector by sector. Erasing all of it here outlasts the watchdog.
    if (esp_ota_begin(part, OTA_WITH_SEQUENTIAL_WRITES, &handle) != ESP_OK) return false;
    memcpy(want, p + 5, sizeof(want));
    mbedtls_sha256_starts(&sha, 0);
    writing = true;
    return true;
  }
  if (!writing) return false;
  if (len > 5 && p[0] == OP_DATA) {
    uint32_t offset = be32(p + 1), n = len - 5;
    if (offset + n == got) return true;
    if (offset != got || n > size - got) return false;
    if (esp_ota_write(handle, p + 5, n) != ESP_OK) {
      abandon();
      return false;
    }
    mbedtls_sha256_update(&sha, p + 5, n);
    got += n;
    return true;
  }
  if (len == 1 && p[0] == OP_END) {
    uint8_t have[32];
    if (got != size) return false;
    mbedtls_sha256_finish(&sha, have);
    if (memcmp(have, want, sizeof(have)) != 0) {
      abandon();
      return false;
    }
    writing = false;
    // Both calls check the whole image, its chip type included.
    if (esp_ota_end(handle) != ESP_OK) return false;
    esp_task_wdt_reset();
    if (esp_ota_set_boot_partition(part) != ESP_OK) return false;
    esp_task_wdt_reset();
    restartAtMs = millis() + RESTART_MS;
    if (restartAtMs == 0) restartAtMs = 1;
    return true;
  }
  return false;
}

}  // namespace ota
