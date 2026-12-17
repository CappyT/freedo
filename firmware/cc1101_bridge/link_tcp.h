// The bridge byte protocol over Wi-Fi, next to USB. Off until the host stores the network
// and a key over USB (CMD_WIFI). The protocol carries the tado network key when a pair
// window opens, so every byte on the network is encrypted and authenticated.
//
// Handshake: the bridge sends "FRB1" and 16 random bytes, the host answers 16 random bytes.
// Each direction has its own key, HMAC-SHA256(key, label | bridge random | host random).
// A record is [len:2 big endian][ciphertext][tag:16], AES-256-GCM with a 96-bit big endian
// record counter as nonce and the length as additional data. There is no forward secrecy.
//
// The serial task owns all of it but the stored settings. The radio task and the setup page write
// those under settingsLock, and the serial task loads them.
#pragma once

#include <Preferences.h>
#include <WiFi.h>
#include <lwip/sockets.h>

#include <mutex>

#include "mbedtls/gcm.h"
#include "mbedtls/md.h"

namespace tcplink {

static const uint16_t PORT = 6638;
static const size_t KEY_LEN = 32;
static const size_t TAG_LEN = 16;
static const size_t RECORD_MAX = 5 + MAX_PAYLOAD;
static const uint32_t HANDSHAKE_MS = 3000;
static const uint32_t SEND_MS = 1000;
static const uint32_t REJOIN_MS = 30000;  // the station gives up by itself after some failures

struct Settings {
  char ssid[33];
  char pass[65];
  uint8_t key[KEY_LEN];
  bool valid;
};

static Settings cfg;
static std::mutex settingsLock;
static std::atomic<bool> reload(false);
static std::atomic<bool> portalOpen(false);  // the access point of wifi_portal.h is on
static std::atomic<uint32_t> usbMs(0);       // the last request over USB, 0 without one
static NetworkServer server(PORT, 1);
static NetworkClient client;
static bool serving;
static bool online;
static bool keyed;   // the host random arrived
static bool authed;  // the first record of the host was genuine
static uint32_t openedMs;
static uint8_t rejoins;  // times the station came back, for CMD_WIFI
static uint32_t joinMs;  // the last start of the station
static uint8_t bridgeRandom[16];
static mbedtls_gcm_context rxGcm, txGcm;
static uint64_t rxCounter, txCounter;

static uint8_t rec[2 + RECORD_MAX + TAG_LEN];
static size_t recGot;
static uint8_t plain[RECORD_MAX];
static size_t plainLen, plainPos;

// The settings for a task other than the serial task.
static Settings current() {
  std::lock_guard<std::mutex> hold(settingsLock);
  return cfg;
}

static void load() {
  std::lock_guard<std::mutex> hold(settingsLock);
  Preferences p;
  memset(&cfg, 0, sizeof(cfg));
  if (!p.begin("freedo", true)) return;
  p.getString("ssid", cfg.ssid, sizeof(cfg.ssid));
  p.getString("pass", cfg.pass, sizeof(cfg.pass));
  cfg.valid = p.getBytes("key", cfg.key, KEY_LEN) == KEY_LEN && cfg.ssid[0] != 0;
  p.end();
}

// Payload [ssidLen][ssid][passLen][pass][key:32]. Empty clears the settings.
static bool store(const uint8_t *p, size_t len) {
  std::lock_guard<std::mutex> hold(settingsLock);
  Preferences prefs;
  if (len == 0) {
    if (!prefs.begin("freedo", false)) return false;
    bool ok = prefs.clear();
    prefs.end();
    reload.store(true);
    return ok;
  }
  size_t ssidLen = p[0];
  if (ssidLen == 0 || ssidLen > 32 || len < 2 + ssidLen) return false;
  size_t passLen = p[1 + ssidLen];
  // WPA2 takes no password of 1 to 7 characters.
  if (passLen > 64 || (passLen > 0 && passLen < 8) || len != 2 + ssidLen + passLen + KEY_LEN) return false;
  char ssid[33] = {0}, pass[65] = {0};
  memcpy(ssid, p + 1, ssidLen);
  memcpy(pass, p + 2 + ssidLen, passLen);
  if (!prefs.begin("freedo", false)) return false;
  bool ok = prefs.putString("ssid", ssid) == ssidLen;
  ok = prefs.putString("pass", pass) == passLen && ok;
  ok = prefs.putBytes("key", p + 2 + ssidLen + passLen, KEY_LEN) == KEY_LEN && ok;
  prefs.end();
  reload.store(true);
  return ok;
}

static void drop() {
  client.stop();
  keyed = authed = false;
  recGot = plainLen = plainPos = 0;
}

static void join() {
  // Scan every channel and take the strongest access point. The default takes the first one.
  WiFi.setScanMethod(WIFI_ALL_CHANNEL_SCAN);
  WiFi.setSortMethod(WIFI_CONNECT_AP_BY_SIGNAL);
  WiFi.setAutoReconnect(true);
  Settings s = current();
  WiFi.begin(s.ssid, s.pass);
  joinMs = millis();
}

static void begin() {
  load();
  mbedtls_gcm_init(&rxGcm);
  mbedtls_gcm_init(&txGcm);
  if (!cfg.valid) return;
  WiFi.persistent(false);
  WiFi.setHostname("freedo-bridge");
  WiFi.mode(portalOpen.load() ? WIFI_AP_STA : WIFI_STA);
  join();
  server.begin();
  server.setNoDelay(true);
  serving = true;
}

static void restart() {
  drop();
  if (serving) server.end();
  serving = online = false;
  WiFi.disconnect(!portalOpen.load());  // the access point of the portal stays on
  begin();
}

// Put n bytes on the wire without blocking past the watchdog. False closes the link.
static bool sendAll(const uint8_t *p, size_t n) {
  uint32_t start = millis();
  while (n > 0) {
    esp_task_wdt_reset();
    int r = ::send(client.fd(), p, n, MSG_DONTWAIT);
    if (r > 0) {
      p += r;
      n -= r;
      continue;
    }
    if ((r < 0 && errno != EAGAIN && errno != EWOULDBLOCK) || millis() - start > SEND_MS) return false;
    vTaskDelay(1);
  }
  return true;
}

static bool deriveKey(mbedtls_gcm_context *gcm, const char *label, const uint8_t *hostRandom) {
  uint8_t msg[64], out[32];
  size_t n = strlen(label);
  memcpy(msg, label, n);
  memcpy(msg + n, bridgeRandom, 16);
  memcpy(msg + n + 16, hostRandom, 16);
  if (mbedtls_md_hmac(mbedtls_md_info_from_type(MBEDTLS_MD_SHA256), cfg.key, KEY_LEN, msg, n + 32, out)) {
    return false;
  }
  mbedtls_gcm_free(gcm);
  mbedtls_gcm_init(gcm);
  return mbedtls_gcm_setkey(gcm, MBEDTLS_CIPHER_ID_AES, out, 256) == 0;
}

static void nonceOf(uint64_t counter, uint8_t *nonce) {
  memset(nonce, 0, 12);
  for (uint8_t i = 0; i < 8; i++) nonce[11 - i] = (uint8_t)(counter >> (8 * i));
}

static void write(const uint8_t *p, size_t n) {
  static uint8_t out[2 + RECORD_MAX + TAG_LEN];
  while (authed && n > 0) {
    size_t chunk = n < RECORD_MAX ? n : RECORD_MAX;
    out[0] = (uint8_t)(chunk >> 8);
    out[1] = (uint8_t)chunk;
    uint8_t nonce[12];
    nonceOf(txCounter++, nonce);
    if (mbedtls_gcm_crypt_and_tag(&txGcm, MBEDTLS_GCM_ENCRYPT, chunk, nonce, 12, out, 2, p, out + 2,
                                  TAG_LEN, out + 2 + chunk) ||
        !sendAll(out, 2 + chunk + TAG_LEN)) {
      drop();
      return;
    }
    p += chunk;
    n -= chunk;
  }
}

static void accept() {
  NetworkClient next = server.accept();
  if (!next) return;
  client = next;
  client.setNoDelay(true);
  // Find a host that vanished without a close in 25 s.
  int on = 1, idleS = 10, everyS = 5, probes = 3;
  setsockopt(client.fd(), SOL_SOCKET, SO_KEEPALIVE, &on, sizeof(on));
  setsockopt(client.fd(), IPPROTO_TCP, TCP_KEEPIDLE, &idleS, sizeof(idleS));
  setsockopt(client.fd(), IPPROTO_TCP, TCP_KEEPINTVL, &everyS, sizeof(everyS));
  setsockopt(client.fd(), IPPROTO_TCP, TCP_KEEPCNT, &probes, sizeof(probes));
  keyed = authed = false;
  recGot = plainLen = plainPos = 0;
  rxCounter = txCounter = 0;
  openedMs = millis();
  esp_fill_random(bridgeRandom, sizeof(bridgeRandom));
  uint8_t hello[20] = {'F', 'R', 'B', '1'};
  memcpy(hello + 4, bridgeRandom, 16);
  if (!sendAll(hello, sizeof(hello))) drop();
}

// Read up to `want` bytes of the current record. True when it holds that many.
static bool fill(size_t want) {
  if (recGot < want) {
    int r = ::recv(client.fd(), rec + recGot, want - recGot, MSG_DONTWAIT);
    if (r == 0 || (r < 0 && errno != EAGAIN && errno != EWOULDBLOCK)) {
      drop();
      return false;
    }
    if (r > 0) recGot += r;
  }
  return recGot >= want;
}

// Service the link. `mayAccept` is false while a USB host runs the bridge.
static void poll(bool mayAccept, bool idle) {
  if (reload.exchange(false)) restart();
  if (!serving) return;
  // Modem sleep adds up to a beacon interval to each reply. Set before the station is
  // connected, the setting does not last.
  bool up = WiFi.isConnected();
  if (up && !online) {
    WiFi.setSleep(false);
    static bool before = false;
    if (before) rejoins++;
    before = true;
  }
  if (up) {
    joinMs = millis();
  } else if (millis() - joinMs > REJOIN_MS && !portalOpen.load()) {
    WiFi.disconnect();
    join();
  }
  online = up;
  // One host at a time. A new connection replaces one whose host went silent, for example
  // after it lost the network and came back.
  if (mayAccept && (client.fd() < 0 || (authed && idle)) && server.hasClient()) {
    drop();
    accept();
  }
  if (client.fd() < 0) return;
  if (!authed && millis() - openedMs > HANDSHAKE_MS) {
    drop();
    return;
  }
  if (plainPos < plainLen) return;
  if (!keyed) {
    if (!fill(16)) return;
    recGot = 0;
    if (!deriveKey(&rxGcm, "freedo host to bridge", rec) || !deriveKey(&txGcm, "freedo bridge to host", rec)) {
      drop();
      return;
    }
    keyed = true;
  }
  if (!fill(2)) return;
  size_t len = ((size_t)rec[0] << 8) | rec[1];
  if (len == 0 || len > RECORD_MAX) {
    drop();
    return;
  }
  if (!fill(2 + len + TAG_LEN)) return;
  uint8_t nonce[12];
  nonceOf(rxCounter++, nonce);
  if (mbedtls_gcm_auth_decrypt(&rxGcm, len, nonce, 12, rec, 2, rec + 2 + len, TAG_LEN, rec + 2, plain)) {
    drop();
    return;
  }
  authed = true;
  recGot = 0;
  plainLen = len;
  plainPos = 0;
}

static int read() {
  return plainPos < plainLen ? plain[plainPos++] : -1;
}

}  // namespace tcplink
