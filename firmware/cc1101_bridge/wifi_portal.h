// A setup page for the Wi-Fi link on an access point of the bridge, for a phone or a laptop.
//
// It opens only on request: CMD_WIFI over USB, or the BOOT button held for some seconds. A bridge with a key asks for the start of that key as the password of the access
// point, so nobody else can move it to another network. A new bridge has the password of the
// README. The page then shows the new key once.
//
// Included by cc1101_bridge.ino after link_tcp.h. Its own task on the core of the serial task
// runs it: a slow browser must not hold up the serial link.
#pragma once

#include <DNSServer.h>
#include <WebServer.h>

namespace portal {

static const int PIN_BUTTON = 0;              // BOOT on the boards of the README
static const uint32_t HOLD_MS = 3000;         // the button opens the access point when it is
static const uint32_t HOLD_MAX_MS = 10000;    // released after a time between these two
static const uint32_t OPEN_MS = 600000;       // the access point closes after this
static const uint32_t DONE_MS = 120000;       // and this long after the bridge is on the network
static const uint32_t RETRY_MS = 30000;       // the stored network, while nobody uses the page
static const uint32_t RETRY_STOP_MS = 15000;  // a station that searches disturbs the access point
static const size_t KEY_PASS_LEN = 16;   // hex digits of the key
static const char FIRST_PASS[] = "freedo-setup";

static DNSServer dns;
static WebServer web(80);
static bool saved;

static const char PAGE[] PROGMEM = R"html(<!doctype html><html lang="en"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>freedo bridge</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:26rem;margin:2rem auto;padding:0 1rem}
label{display:block;margin-top:1rem}input,button{font:inherit;width:100%;box-sizing:border-box;padding:.6rem}
button{margin-top:1.5rem}code{display:block;overflow-wrap:anywhere;background:#8883;padding:.6rem}
[hidden]{display:none}</style><h1>freedo bridge</h1>
<form id="f"><label>Wi-Fi network (2.4 GHz)<input id="s" list="n" maxlength="32" required autocomplete="off"></label>
<datalist id="n"></datalist><label>Password<input id="p" type="password" maxlength="64" autocomplete="off"></label>
<button>Save</button></form><p id="m" role="status"></p>
<div id="k" hidden><p>Bridge key. Copy it now, the bridge does not show it again:</p><code id="c"></code></div>
<script>const $=i=>document.getElementById(i);
fetch('/scan').then(r=>r.json()).then(l=>l.forEach(x=>{const o=document.createElement('option');o.value=x;$('n').append(o)})).catch(()=>{});
async function poll(){try{const r=await(await fetch('/status')).json();
$('m').textContent=r.ip?'Connected. Bridge address: '+r.ip:'Connecting. If this takes more than a minute, join the access point of the bridge again and check the password. Your router lists the bridge as freedo-bridge.';
if(r.ip)return}catch(e){}setTimeout(poll,2000)}
$('f').onsubmit=async e=>{e.preventDefault();$('m').textContent='Saving';
try{const r=await fetch('/save',{method:'POST',body:new URLSearchParams({s:$('s').value,p:$('p').value})});
const t=await r.text();if(!r.ok){$('m').textContent=t;return}
if(t){$('c').textContent=t;$('k').hidden=false}poll()}
catch(e){$('m').textContent='No answer. Join the access point of the bridge again.'}}</script></html>)html";

static String jsonString(const String &s) {
  String out = "\"";
  for (size_t i = 0; i < s.length(); i++) {
    char c = s[i];
    if (c == '"' || c == '\\') out += '\\';
    if ((uint8_t)c >= 0x20) out += c;
  }
  return out + "\"";
}

// scanList answers the last scan. The scan runs before the access point opens, because it
// leaves the channel.
static String scanList;
// The channel of the strongest network, probably the one to join. The access point has to follow
// the station to its channel, and a phone can leave at that moment.
static int apChannel = 1;

static void scan() {
  int n = WiFi.scanNetworks();
  if (n > 0 && WiFi.channel(0) >= 1 && WiFi.channel(0) <= 13) apChannel = WiFi.channel(0);
  scanList = "[";
  for (int i = 0; i < n && i < 20; i++) {
    if (WiFi.SSID(i).isEmpty()) continue;
    if (scanList.length() > 1) scanList += ',';
    scanList += jsonString(WiFi.SSID(i));
  }
  scanList += "]";
  WiFi.scanDelete();
}

static void handleSave() {
  String ssid = web.arg("s"), pass = web.arg("p");
  if (ssid.isEmpty() || ssid.length() > 32 || pass.length() > 64 || (pass.length() > 0 && pass.length() < 8)) {
    web.send(400, "text/plain", "The name needs 1 to 32 characters, and the password 8 to 64 or none.");
    return;
  }
  tcplink::Settings now = tcplink::current();
  bool keep = now.valid;
  uint8_t key[tcplink::KEY_LEN];
  if (keep) memcpy(key, now.key, sizeof(key));
  else esp_fill_random(key, sizeof(key));
  uint8_t p[2 + 32 + 64 + tcplink::KEY_LEN];
  size_t n = 0;
  p[n++] = (uint8_t)ssid.length();
  memcpy(p + n, ssid.c_str(), ssid.length());
  n += ssid.length();
  p[n++] = (uint8_t)pass.length();
  memcpy(p + n, pass.c_str(), pass.length());
  n += pass.length();
  memcpy(p + n, key, sizeof(key));
  n += sizeof(key);
  if (!tcplink::store(p, n)) {
    web.send(500, "text/plain", "The bridge could not store the settings.");
    return;
  }
  saved = true;
  String shown;
  if (!keep) {
    char hex[3];
    for (uint8_t b : key) {
      snprintf(hex, sizeof(hex), "%02x", b);
      shown += hex;
    }
  }
  web.sendHeader("Cache-Control", "no-store");
  web.send(200, "text/plain", shown);
}

static void addRoutes() {
  web.on("/", HTTP_GET, [] { web.send_P(200, "text/html", PAGE); });
  web.on("/scan", HTTP_GET, [] { web.send(200, "application/json", scanList); });
  web.on("/status", HTTP_GET, [] {
    bool up = saved && WiFi.isConnected();
    web.send(200, "application/json", "{\"ip\":\"" + (up ? WiFi.localIP().toString() : String()) + "\"}");
  });
  web.on("/save", HTTP_POST, handleSave);
  // Phones ask for a page of their own to find a portal. Send them here.
  web.onNotFound([] {
    web.sendHeader("Location", "http://" + WiFi.softAPIP().toString() + "/");
    web.send(302, "text/plain", "");
  });
}

static void openAccessPoint() {
  char name[24], pass[KEY_PASS_LEN + 1];
  snprintf(name, sizeof(name), "freedo-bridge-%04x", (unsigned)((ESP.getEfuseMac() >> 32) & 0xFFFF));
  tcplink::Settings now = tcplink::current();
  if (now.valid) {
    for (size_t i = 0; i < KEY_PASS_LEN / 2; i++) snprintf(pass + 2 * i, 3, "%02x", now.key[i]);
  } else {
    strlcpy(pass, FIRST_PASS, sizeof(pass));
  }
  saved = false;
  WiFi.persistent(false);
  WiFi.mode(WIFI_AP_STA);
  WiFi.disconnect();  // a station that joins blocks the scan
  scan();
  WiFi.softAP(name, pass, apChannel, 0, 1);  // one client: the page shows the key
  dns.start(53, "*", WiFi.softAPIP());
  static bool routed = false;
  if (!routed) addRoutes();
  routed = true;
  web.begin();
}

static void closeAccessPoint() {
  web.stop();
  dns.stop();
  WiFi.softAPdisconnect(false);
  WiFi.mode(tcplink::current().valid ? WIFI_STA : WIFI_OFF);
  tcplink::portalOpen.store(false);
}

static void task(void *) {
  openAccessPoint();
  uint32_t opened = millis(), upSince = 0, tried = opened;
  bool trying = false;
  while (millis() - opened < OPEN_MS) {
    dns.processNextRequest();
    web.handleClient();
    bool up = WiFi.isConnected();
    if (!up) upSince = 0;
    else if (upSince == 0) upSince = millis() | 1;
    bool used = WiFi.softAPgetStationNum() != 0;
    if (up && (saved || !used) && millis() - upSince > DONE_MS) break;
    if (!up && !saved && tcplink::current().valid) {
      if (!trying && millis() - tried > RETRY_MS && !used) {
        tcplink::join();
        tried = millis();
        trying = true;
      } else if (trying && millis() - tried > RETRY_STOP_MS) {
        WiFi.disconnect();
        trying = false;
      }
    }
    vTaskDelay(pdMS_TO_TICKS(5));
  }
  closeAccessPoint();
  vTaskDelete(nullptr);
}

// Open the access point. False when the bridge has no memory for it.
static bool request() {
  if (tcplink::portalOpen.exchange(true)) return true;
  if (xTaskCreatePinnedToCore(task, "portal", 8192, nullptr, 1, nullptr, SERIAL_CORE) == pdPASS) return true;
  tcplink::portalOpen.store(false);
  return false;
}

static void begin() {
  pinMode(PIN_BUTTON, INPUT_PULLUP);
}

// Watch the button. The reset circuit of a board holds its line low while a USB host asserts DTR
// alone, so a line that is low from the start, or for long, or while a USB host talks, is no
// button.
static void pollButton() {
  static bool released = false;
  static uint32_t downMs = 0;
  uint32_t now = millis();
  if (digitalRead(PIN_BUTTON) == LOW) {
    if (released && downMs == 0) downMs = now | 1;
    return;
  }
  uint32_t held = downMs != 0 ? now - downMs : 0;
  uint32_t usb = tcplink::usbMs.load();
  if (held >= HOLD_MS && held <= HOLD_MAX_MS && (usb == 0 || now - usb > HOST_TIMEOUT_MS)) request();
  released = true;
  downMs = 0;
}

}  // namespace portal
