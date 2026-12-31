// SX1276 backend. It answers the CC1101 SPI protocol on top of an SX1276, so the host
// driver, the CSL engine and the CC1101 path stay as they are. The host loads its CC1101
// register set into a shadow, and the backend derives the SX1276 settings from it.
//
// Included by cc1101_bridge.ino after the CC1101 constants. The radio task owns the state.
#pragma once

namespace sx1276 {

static const uint8_t REG_FIFO = 0x00;
static const uint8_t REG_OPMODE = 0x01;
static const uint8_t REG_BITRATE = 0x02;
static const uint8_t REG_FDEV = 0x04;
static const uint8_t REG_FRF = 0x06;
static const uint8_t REG_PACONFIG = 0x09;
static const uint8_t REG_PARAMP = 0x0A;
static const uint8_t REG_LNA = 0x0C;
static const uint8_t REG_RXCONFIG = 0x0D;
static const uint8_t REG_RSSI = 0x11;
static const uint8_t REG_RXBW = 0x12;
static const uint8_t REG_AFCBW = 0x13;
static const uint8_t REG_AFCFEI = 0x1A;
static const uint8_t REG_AFC = 0x1B;
static const uint8_t REG_PREAMBLEDETECT = 0x1F;
static const uint8_t REG_PREAMBLE = 0x25;
static const uint8_t REG_SYNCCONFIG = 0x27;
static const uint8_t REG_SYNC = 0x28;
static const uint8_t REG_PACKETCONFIG1 = 0x30;
static const uint8_t REG_PACKETCONFIG2 = 0x31;
static const uint8_t REG_PAYLOADLENGTH = 0x32;
static const uint8_t REG_FIFOTHRESH = 0x35;
static const uint8_t REG_IMAGECAL = 0x3B;
static const uint8_t REG_IRQ1 = 0x3E;
static const uint8_t REG_IRQ2 = 0x3F;
static const uint8_t REG_DIOMAP1 = 0x40;
static const uint8_t REG_VERSION = 0x42;
static const uint8_t REG_PADAC = 0x4D;

static const uint8_t VERSION_SX1276 = 0x12;

static const uint8_t MODE_SLEEP = 0x00;
static const uint8_t MODE_STANDBY = 0x01;
static const uint8_t MODE_TX = 0x03;
static const uint8_t MODE_FSRX = 0x04;  // the synthesizer alone, on the receive frequency
static const uint8_t MODE_RX = 0x05;
static const uint8_t MODE_LORA = 0x80;  // sleep takes the change of this bit, no other mode does

static const uint8_t IRQ1_SYNC = 0x01;
static const uint8_t IRQ1_PLL_LOCK = 0x10;
static const uint8_t IRQ2_FIFO_EMPTY = 0x40;
static const uint8_t IRQ2_FIFO_LEVEL = 0x20;
static const uint8_t IRQ2_FIFO_OVERRUN = 0x10;
static const uint8_t IRQ2_PACKET_SENT = 0x08;
static const uint8_t IRQ2_PAYLOAD_READY = 0x04;
static const uint8_t IRQ2_CRC_OK = 0x02;

static const double CC_XTAL_HZ = 26000000.0;
static const double CC_OFFSET_HZ = CC_XTAL_HZ / 16384.0;  // one unit of FSCTRL0 and FREQEST
static const double SX_XTAL_HZ = 32000000.0;
static const double SX_STEP_HZ = SX_XTAL_HZ / 524288.0;
// The host starts an uncalibrated receiver at this FSCTRL0, the offset of the CC1101 module
// it was written for. The crystal of an SX1276 board is close to nominal, so the backend
// reads the register relative to that start value.
static const int FSCTRL0_NOMINAL = 0x34;

// FifoLevel goes high above this many bytes: the length byte and the RSSI are there. It stays as
// it is in RX. A write to it during a frame cost the frame.
static const uint8_t RX_LEVEL = 3;
// An SPI access during a frame can cost a weak one a bit (docs/PROTOCOL.md, "Weak frames and the
// RX FIFO read"). So a frame gets one at its start, for the length and for the RSSI that the chip
// does not keep, and then one for all bytes that arrived by the clock, once there are this many.
static const uint8_t RX_CHUNK = 8;
static const uint8_t RX_HEAD = 3;  // with the length byte, so that the sketch sees a frame begin
static const uint8_t TX_LEVEL = 31;  // FifoLevel low leaves room for 32 bytes
static const uint8_t CHIP_FIFO = 64;
static const uint16_t QUEUE_LEN = 512;

// AFC and AGC on the preamble take most of the 4 preamble bytes. In about one of ten receptions
// right after a TX they ended inside the sync word, and the frame was lost.
static const uint8_t RXCONFIG_AUTO = 0x1E;
// Neither of them and no preamble: the receiver looks for the sync word at maximum gain.
static const uint8_t RXCONFIG_FIXED = 0x00;
static const uint8_t LNA_MAX = 0x23;  // maximum gain, boosted

enum : uint8_t { STATE_IDLE, STATE_RX, STATE_TX };

static bool active = false;
static int pinReset = -1;
static SPISettings spi(8000000, MSBFIRST, SPI_MODE0);

static uint8_t shadow[0x30];
static uint8_t paTable;
static bool dirty;
static bool loaded;  // the chip holds the packet settings, so a sync word of 0 is a chip reset
static uint8_t state;
static bool fixedGain;    // receive with RXCONFIG_FIXED from the next RX start on
static uint8_t rxConfig;  // RXCONFIG in the chip

// Bytes of received frames as the CC1101 RX FIFO holds them: length, payload, RSSI, LQI/CRC.
// One more byte follows each frame, its FREQEST. rxPop takes it out with the last byte, so the
// register belongs to the frame that was read and not to one that came in behind it.
static uint8_t rxq[QUEUE_LEN];
static uint16_t rxFirst, rxCount;
static bool rxOverflow;
static uint32_t byteUs = 160;  // time on air of a byte
static uint32_t rxDueUs;       // the next RX_CHUNK bytes are in the chip FIFO
static uint32_t rxBaseUs;      // the head was read, the bytes after it arrive one per byteUs
static uint16_t rxTaken;       // bytes read after the head
static int16_t rxLeft;  // payload bytes of the current frame still in the chip, -1 before its length
static int16_t popLeft;  // bytes of the frame that rxPop is in, 0 between frames
static uint32_t goodStampLo;  // gdo0StampLo of the last frame with a good CRC
static uint8_t rxRssi;
static uint8_t rxFreqest;

static uint8_t txq[1 + MAX_TX_FRAME];
static uint16_t txLen, txPos;

static uint8_t read(uint8_t addr) {
  SPI.beginTransaction(spi);
  digitalWrite(PIN_CS, LOW);
  SPI.transfer(addr);
  uint8_t v = SPI.transfer(0);
  digitalWrite(PIN_CS, HIGH);
  SPI.endTransaction();
  return v;
}

static void write(uint8_t addr, uint8_t val) {
  SPI.beginTransaction(spi);
  digitalWrite(PIN_CS, LOW);
  SPI.transfer(addr | 0x80);
  SPI.transfer(val);
  digitalWrite(PIN_CS, HIGH);
  SPI.endTransaction();
}

static void writeN(uint8_t addr, uint32_t val, uint8_t n) {
  while (n > 0) {
    n--;
    write(addr++, (uint8_t)(val >> (8 * n)));
  }
}

static void fifoRead(uint8_t *dst, uint8_t n) {
  uint32_t words[CHIP_FIFO / 4] = {0};
  SPI.beginTransaction(spi);
  digitalWrite(PIN_CS, LOW);
  SPI.transfer(REG_FIFO);
  SPI.transferBytes((const uint8_t *)words, (uint8_t *)words, n);
  digitalWrite(PIN_CS, HIGH);
  SPI.endTransaction();
  memcpy(dst, words, n);
}

static void fifoWrite(const uint8_t *src, uint8_t n) {
  SPI.beginTransaction(spi);
  digitalWrite(PIN_CS, LOW);
  SPI.transfer(REG_FIFO | 0x80);
  for (uint8_t i = 0; i < n; i++) SPI.transfer(src[i]);
  digitalWrite(PIN_CS, HIGH);
  SPI.endTransaction();
}

static void rxPush(uint8_t b) {
  if (rxCount >= QUEUE_LEN) {
    rxOverflow = true;
    return;
  }
  rxq[(rxFirst + rxCount) % QUEUE_LEN] = b;
  rxCount++;
}

static uint8_t rxTakeByte() {
  if (rxCount == 0) return 0;
  uint8_t b = rxq[rxFirst];
  rxFirst = (rxFirst + 1) % QUEUE_LEN;
  rxCount--;
  return b;
}

static uint8_t rxPop() {
  if (rxCount == 0) return 0;
  uint8_t b = rxTakeByte();
  if (popLeft == 0) popLeft = b + 2;  // a length byte: the payload, the RSSI and the LQI/CRC follow
  else if (--popLeft == 0) rxFreqest = rxTakeByte();
  return b;
}

static void rxClear() {
  rxFirst = rxCount = 0;
  rxOverflow = false;
  rxLeft = -1;
  popLeft = 0;
}

// What the AFC leaves of the offset of a frame, on each side of the receive filter.
static const double RX_MARGIN_HZ = 10000.0;

// RxBw is single sided, MDMCFG4 is double sided. Take the next setting above half of it.
static uint8_t bandwidthReg(double hz) {
  static const uint8_t mant[] = {24, 20, 16};
  for (int e = 7; e >= 1; e--) {
    for (uint8_t m = 0; m < 3; m++) {
      if (SX_XTAL_HZ / (mant[m] * (double)(1UL << (e + 2))) >= hz) return ((2 - m) << 3) | e;
    }
  }
  return 0x01;
}

// Load the settings that follow from the CC1101 registers. The chip is in standby.
static void apply() {
  dirty = false;
  uint32_t freq = ((uint32_t)shadow[0x0D] << 16) | ((uint32_t)shadow[0x0E] << 8) | shadow[0x0F];
  double spacing = CC_XTAL_HZ / 262144.0 * (256 + shadow[0x14]) * (1 << (shadow[0x13] & 0x03));
  double hz = CC_XTAL_HZ / 65536.0 * freq + spacing * shadow[0x0A] +
              CC_OFFSET_HZ * ((int)(int8_t)shadow[0x0C] - FSCTRL0_NOMINAL);
  writeN(REG_FRF, (uint32_t)(hz / SX_STEP_HZ + 0.5), 3);

  double rate = (256.0 + shadow[0x11]) * (double)(1UL << (shadow[0x10] & 0x0F)) * CC_XTAL_HZ / 268435456.0;
  writeN(REG_BITRATE, (uint32_t)(SX_XTAL_HZ / rate + 0.5), 2);
  byteUs = (uint32_t)(8e6 / rate + 1);
  double dev = CC_XTAL_HZ / 131072.0 * (8 + (shadow[0x15] & 0x07)) * (1 << ((shadow[0x15] >> 4) & 0x07));
  writeN(REG_FDEV, (uint32_t)(dev / SX_STEP_HZ + 0.5), 2);
  double bw = CC_XTAL_HZ / (8.0 * (4 + ((shadow[0x10] >> 4) & 0x03)) * (1 << (shadow[0x10] >> 6)));
  // The AFC looks at the preamble with the filter of the host, so it catches the carrier of a
  // device that is off by a calibration's worth. The receiver then needs no more than the band of
  // the signal (Carson: deviation plus half the rate, on each side) and some kHz for what the AFC
  // leaves. On the Tado PHY that is 62.5 kHz against 83.3: about 1 dB less noise.
  double carson = dev + rate / 2 + RX_MARGIN_HZ;
  write(REG_RXBW, bandwidthReg(carson < bw / 2 ? carson : bw / 2));
  write(REG_AFCBW, bandwidthReg(bw / 2));

  write(REG_LNA, LNA_MAX);
  write(REG_RXCONFIG, rxConfig = RXCONFIG_AUTO);
  write(REG_AFCFEI, 0x01);             // clear the AFC before each packet
  write(REG_PREAMBLEDETECT, 0xAA);     // 2 bytes, 10 chips of tolerance
  writeN(REG_PREAMBLE, 4, 2);
  write(REG_SYNCCONFIG, 0x53);         // restart RX after a packet, 4 sync bytes
  for (uint8_t i = 0; i < 4; i++) write(REG_SYNC + i, shadow[0x04 + (i & 1)]);
  write(REG_PACKETCONFIG1, 0x99);      // variable length, CRC 0x8005, keep a frame with a bad CRC
  write(REG_PACKETCONFIG2, 0x40);      // packet mode
  // The datasheet does not agree with itself on a frame of exactly this length, so leave one byte
  // of room. The sketch drops a longer frame.
  write(REG_PAYLOADLENGTH, shadow[0x06] < 0xFF ? shadow[0x06] + 1 : 0xFF);
  write(REG_DIOMAP1, 0x00);            // DIO0 PayloadReady, DIO1 FifoLevel
  write(REG_PARAMP, 0x49);             // Gaussian shaping BT 0.5, 40 us ramp
  // PA_BOOST: 2 to 17 dBm in steps of 1 dB. 0xC0 is the only PATABLE value of the host, about
  // 11 dBm on a CC1101. It gets 14 dBm here, the 25 mW that the band at 868.3 MHz allows. Any
  // other value gets the minimum.
  write(REG_PACONFIG, 0x80 | (paTable == 0xC0 ? 12 : 0));
  write(REG_PADAC, 0x84);
  loaded = true;
}

static void standby() {
  write(REG_OPMODE, MODE_STANDBY);
  state = STATE_IDLE;
}

static void startRx() {
  if (dirty) apply();
  uint8_t config = fixedGain ? RXCONFIG_FIXED : RXCONFIG_AUTO;
  if (rxConfig != config) {
    write(REG_LNA, LNA_MAX);  // the AGC left its own gain here
    write(REG_RXCONFIG, rxConfig = config);
  }
  write(REG_IRQ2, IRQ2_FIFO_OVERRUN);  // clears the FIFO too
  write(REG_FIFOTHRESH, 0x80 | RX_LEVEL);
  rxLeft = -1;
  write(REG_OPMODE, MODE_RX);
  state = STATE_RX;
}

// Go back to AFC and AGC after the window of fixedGain, unless a frame is on its way in.
// rxPump calls this again when that frame is over.
static void settleRx() {
  if (state != STATE_RX || fixedGain || rxConfig == RXCONFIG_AUTO) return;
  if (rxLeft >= 0 || (read(REG_IRQ1) & IRQ1_SYNC)) return;
  standby();
  startRx();
}

// RSSI in the encoding of the CC1101: half dB steps above -74 dBm.
static uint8_t rssiRaw() {
  int v = 2 * RSSI_OFFSET_DBM - (int)read(REG_RSSI);
  return (uint8_t)(int8_t)constrain(v, -128, 127);
}

// The AFC of the current frame as a CC1101 FREQEST. The chip clears it at the next preamble,
// which it looks for once its FIFO is empty.
static uint8_t freqest() {
  int16_t afc = (int16_t)(((uint16_t)read(REG_AFC) << 8) | read(REG_AFC + 1));
  int units = (int)lround(afc * SX_STEP_HZ / CC_OFFSET_HZ);
  return (uint8_t)(int8_t)constrain(units, -128, 127);
}

// Move received bytes from the chip to the queue. The CRC flag clears when the chip FIFO
// runs empty, so the last byte stays in the chip until PayloadReady shows the end.
static void rxPump() {
  if (state != STATE_RX) return;
  // DIO0 is PayloadReady and DIO1 is FifoLevel. Look over SPI only when there is something to fetch.
  if (!digitalRead(PIN_GDO0)) {
    if (!digitalRead(PIN_GDO2)) return;
    if (rxLeft >= 0 && (rxLeft <= RX_CHUNK || (int32_t)(micros() - rxDueUs) < 0)) return;
  }
  uint8_t irq = read(REG_IRQ2);
  if (irq & IRQ2_FIFO_OVERRUN) {
    rxOverflow = true;
    return;
  }
  bool ready = (irq & IRQ2_PAYLOAD_READY) != 0;
  if (rxLeft < 0) {
    if (!ready && !(irq & IRQ2_FIFO_LEVEL)) return;
    rxRssi = rssiRaw();
    uint8_t head[RX_HEAD] = {0};
    fifoRead(head, 1);
    if (head[0] < RX_HEAD) {  // no frame is that short
      standby();
      startRx();
      rxOverflow = true;
      return;
    }
    fifoRead(head + 1, RX_HEAD - 1);
    for (uint8_t b : head) rxPush(b);
    rxLeft = head[0] - (RX_HEAD - 1);
    rxBaseUs = micros();
    rxTaken = 0;
    rxDueUs = rxBaseUs + (RX_CHUNK + 2) * byteUs;
    if (!ready) return;
  }
  uint8_t chunk[CHIP_FIFO];
  if (!ready) {
    // Take all bytes that the clock says are there, but two, in one read. A look that came
    // early and took nothing must not leave the chip so full that the next look comes too late:
    // the 64-byte FIFO runs over in 10 ms at 50 kBaud.
    int32_t n = (int32_t)((micros() - rxBaseUs) / byteUs) - 2 - rxTaken;
    if (n > rxLeft - 1) n = rxLeft - 1;  // PayloadReady takes the tail
    if (n > CHIP_FIFO) n = CHIP_FIFO;
    if (n < RX_CHUNK) return;
    fifoRead(chunk, (uint8_t)n);
    for (int32_t i = 0; i < n; i++) rxPush(chunk[i]);
    rxLeft -= n;
    rxTaken += n;
    rxDueUs = rxBaseUs + (rxTaken + RX_CHUNK + 2) * byteUs;
    return;
  }
  // The frame is over. Take what the next one overwrites before the FIFO runs empty.
  uint8_t offset = freqest();
  bool crcOk = (irq & IRQ2_CRC_OK) != 0;
  // IOCFG0 0x07 of a CC1101 stamps frames with a good CRC only. PayloadReady comes with every
  // frame, so a bad one gives the stamp back.
  if (crcOk) goodStampLo = gdo0StampLo.load(std::memory_order_relaxed);
  else gdo0StampLo.store(goodStampLo, std::memory_order_relaxed);
  uint8_t n = rxLeft > CHIP_FIFO ? CHIP_FIFO : (uint8_t)rxLeft;
  fifoRead(chunk, n);
  for (uint8_t i = 0; i < n; i++) rxPush(chunk[i]);
  rxPush(rxRssi);
  rxPush(crcOk ? CRC_OK_BIT : 0);
  rxPush(offset);
  rxLeft = -1;
  settleRx();
}

static void txPump() {
  if (state != STATE_TX) return;
  uint8_t irq = read(REG_IRQ2);
  if (irq & IRQ2_PACKET_SENT) {
    txLen = txPos = 0;
    standby();
    startRx();  // MCSM1 TXOFF_MODE=RX of the host register set
    return;
  }
  if (txPos < txLen && !(irq & IRQ2_FIFO_LEVEL)) {
    uint16_t n = min<uint16_t>(txLen - txPos, CHIP_FIFO - TX_LEVEL - 1);
    fifoWrite(txq + txPos, (uint8_t)n);
    txPos += n;
  }
}

// CCA_MODE 3 of the CC1101: a receiver refuses STX while the channel is busy.
static bool channelClear() {
  if (read(REG_IRQ1) & IRQ1_SYNC) return false;
  return (int)(int8_t)rssiRaw() < 2 * ((int)lbtThresholdDbm + RSSI_OFFSET_DBM);
}

static void startTx() {
  if (state == STATE_RX && (shadow[0x17] & 0x30) == 0x30 && !channelClear()) return;
  standby();
  if (dirty) apply();
  write(REG_IRQ2, IRQ2_FIFO_OVERRUN);
  write(REG_FIFOTHRESH, 0x80 | TX_LEVEL);
  uint16_t n = min<uint16_t>(txLen, CHIP_FIFO);
  fifoWrite(txq, (uint8_t)n);
  txPos = n;
  write(REG_OPMODE, MODE_TX);
  state = STATE_TX;
}

static void shadowReset() {
  memset(shadow, 0, sizeof(shadow));
  shadow[CC_IOCFG0] = GDO_RESET_VALUE;
  dirty = true;
  loaded = false;
}

static void reset() {
  digitalWrite(pinReset, LOW);
  pinMode(pinReset, OUTPUT);
  delayMicroseconds(200);
  pinMode(pinReset, INPUT);
  delay(6);
  write(REG_OPMODE, MODE_SLEEP);
  write(REG_OPMODE, MODE_STANDBY);
  shadowReset();
  rxClear();
  txLen = txPos = 0;
  state = STATE_IDLE;
}

// The host reads the result of SCAL from FSCAL1, where a CC1101 shows 0x3F without a lock.
static const uint8_t CC_FSCAL1 = 0x25;
static const uint8_t FSCAL1_NO_LOCK = 0x3F;

static bool pllLocks() {
  write(REG_OPMODE, MODE_FSRX);
  bool locked = false;
  for (uint8_t i = 0; i < 20 && !locked; i++) {
    delayMicroseconds(100);
    locked = (read(REG_IRQ1) & IRQ1_PLL_LOCK) != 0;
  }
  standby();
  return locked;
}

static void strobe(uint8_t addr) {
  switch (addr) {
    case CC_SRES: reset(); break;
    case 0x33:  // SCAL
      standby();
      if (dirty) apply();
      write(REG_IMAGECAL, (read(REG_IMAGECAL) & 0xBF) | 0x40);
      for (uint8_t i = 0; i < 20 && (read(REG_IMAGECAL) & 0x20); i++) delay(1);
      shadow[CC_FSCAL1] = pllLocks() ? 0x00 : FSCAL1_NO_LOCK;
      break;
    case CC_SRX:
      if (state != STATE_RX) startRx();
      break;
    case CC_STX: startTx(); break;
    case CC_SIDLE: standby(); break;
    case CC_SFRX: rxClear(); break;
    case CC_SFTX: txLen = txPos = 0; break;
    default: break;
  }
}

static uint8_t status(uint8_t addr) {
  switch (addr) {
    case 0x31: return read(REG_VERSION);
    case CC_FREQEST: return rxFreqest;
    case CC_RSSI: return rssiRaw();
    case CC_PKTSTATUS: return (state == STATE_RX && (read(REG_IRQ1) & IRQ1_SYNC)) ? PKT_SFD_BIT : 0;
    case CC_MARCSTATE:
      txPump();
      return state == STATE_TX ? MARC_TX : state == STATE_RX ? MARC_RX : 0x01;
    case CC_RXBYTES:
      rxPump();
      return (rxOverflow ? FIFO_ERROR_BIT : 0) | min<uint16_t>(rxCount, FIFO_SIZE);
    case CC_TXBYTES:
      txPump();
      return state == STATE_TX ? min<uint16_t>(txLen - txPos + 1, FIFO_SIZE) : 0;
    default: return 0;
  }
}

static uint8_t readReg(uint8_t addr) {
  // A chip that reset on its own lost the sync word.
  if (addr == CC_IOCFG0 && loaded && read(REG_SYNC) != shadow[0x04]) {
    shadowReset();
    state = STATE_IDLE;
  }
  return shadow[addr];
}

static void writeReg(uint8_t addr, uint8_t val) {
  if (shadow[addr] == val) return;
  shadow[addr] = val;
  if (addr > CC_IOCFG0) dirty = true;
}

// One CC1101 SPI access, in place (datasheet 10.1 to 10.6).
static void xfer(uint8_t *p, size_t n) {
  size_t i = 0;
  while (i < n) {
    uint8_t head = p[i];
    uint8_t addr = head & 0x3F;
    bool rd = (head & 0x80) != 0;
    bool burst = (head & 0x40) != 0;
    p[i++] = 0;
    if (addr >= 0x30 && addr <= 0x3D) {
      if (!burst) strobe(addr);
      else if (i < n) p[i++] = status(addr);
      continue;
    }
    do {
      if (i >= n) break;
      uint8_t val = p[i];
      if (addr == CC_RXFIFO && rd) p[i] = rxPop();
      else if (addr == CC_TXFIFO) {
        if (txLen < sizeof(txq)) txq[txLen++] = val;
      } else if (addr == 0x3E) {
        if (rd) p[i] = paTable;
        else if (paTable != val) {
          paTable = val;
          dirty = true;
        }
      } else if (addr < sizeof(shadow)) {
        if (rd) p[i] = readReg(addr);
        else writeReg(addr, val);
        if (burst) addr++;
      }
      i++;
    } while (burst);
  }
}

// True when an SX1276 answers on the pins in force. Two reads and a register that takes a value
// tell it from an open line. The reset line stays alone until then.
static bool probe() {
  for (uint8_t i = 0; i < 2; i++) {
    if (read(REG_VERSION) != VERSION_SX1276) return false;
  }
  // Firmware that ran before a reset of the ESP32 alone can leave the chip in LoRa mode, which
  // has another register at REG_SYNC.
  write(REG_OPMODE, MODE_LORA | MODE_SLEEP);
  write(REG_OPMODE, MODE_SLEEP);
  write(REG_SYNC, 0xA5);
  return read(REG_SYNC) == 0xA5;
}

// Only the reset line that is wired clears the register that probe wrote.
static bool resets(int pin) {
  pinReset = pin;
  reset();
  return read(REG_VERSION) == VERSION_SX1276 && read(REG_SYNC) != 0xA5;
}

}  // namespace sx1276
