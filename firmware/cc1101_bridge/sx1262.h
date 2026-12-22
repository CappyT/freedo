// SX1262 backend. Like sx1276.h it answers the CC1101 SPI protocol, so the host driver, the CSL
// engine and the CC1101 path stay as they are. The host loads its CC1101 register set into a
// shadow, and the backend derives the SX1262 settings from it.
//
// The SX1262 takes commands, not registers, and waits on its BUSY line between them. It holds a
// whole frame in its 256-byte buffer, so a frame reaches the queue in one piece at RxDone, and
// a frame to send goes to the chip in one piece before SetTx.
//
// Included by cc1101_bridge.ino after the CC1101 constants. The radio task owns the state.
#pragma once

namespace sx1262 {

static const uint8_t OP_CLEAR_ERRORS = 0x07;
static const uint8_t OP_SET_IRQ = 0x08;
static const uint8_t OP_CLEAR_IRQ = 0x02;
static const uint8_t OP_WRITE_REG = 0x0D;
static const uint8_t OP_WRITE_BUF = 0x0E;
static const uint8_t OP_GET_IRQ = 0x12;
static const uint8_t OP_RX_BUF_STATUS = 0x13;
static const uint8_t OP_PACKET_STATUS = 0x14;
static const uint8_t OP_RSSI_INST = 0x15;
static const uint8_t OP_GET_ERRORS = 0x17;
static const uint8_t OP_READ_REG = 0x1D;
static const uint8_t OP_READ_BUF = 0x1E;
static const uint8_t OP_STANDBY = 0x80;
static const uint8_t OP_RX = 0x82;
static const uint8_t OP_TX = 0x83;
static const uint8_t OP_RF_FREQ = 0x86;
static const uint8_t OP_CALIBRATE = 0x89;
static const uint8_t OP_PACKET_TYPE = 0x8A;
static const uint8_t OP_MODULATION = 0x8B;
static const uint8_t OP_PACKET_PARAMS = 0x8C;
static const uint8_t OP_TX_PARAMS = 0x8E;
static const uint8_t OP_BUFFER_BASE = 0x8F;
static const uint8_t OP_FALLBACK = 0x93;
static const uint8_t OP_PA_CONFIG = 0x95;
static const uint8_t OP_REGULATOR = 0x96;
static const uint8_t OP_TCXO = 0x97;
static const uint8_t OP_CAL_IMAGE = 0x98;
static const uint8_t OP_RF_SWITCH = 0x9D;
static const uint8_t OP_FS = 0xC1;

static const uint16_t REG_CRC = 0x06BC;  // init value, then polynomial
static const uint16_t REG_SYNC = 0x06C0;
static const uint16_t REG_RX_GAIN = 0x08AC;
static const uint8_t RX_GAIN_BOOSTED = 0x96;

static const uint16_t IRQ_TX_DONE = 0x0001;
static const uint16_t IRQ_RX_DONE = 0x0002;
static const uint16_t IRQ_PREAMBLE = 0x0004;
static const uint16_t IRQ_SYNC = 0x0008;
static const uint16_t IRQ_CRC_ERR = 0x0040;
static const uint16_t IRQ_TIMEOUT = 0x0200;
static const uint16_t IRQ_ALL = IRQ_TX_DONE | IRQ_RX_DONE | IRQ_PREAMBLE | IRQ_SYNC | IRQ_CRC_ERR | IRQ_TIMEOUT;
// DIO1 takes the place of GDO0: it rises at the end of a frame that came in or went out.
static const uint16_t IRQ_DIO1 = IRQ_TX_DONE | IRQ_RX_DONE | IRQ_TIMEOUT;

static const uint8_t STANDBY_XOSC = 0x01;  // keeps the TCXO on, so RX and TX start without its delay
static const uint8_t FALLBACK_FS = 0x40;
static const uint16_t ERR_PLL_LOCK = 0x0040;
static const uint8_t RX_STATUS_LENGTH_ERR = 0x04;

// The answer of the host to VERSION, which the SX1262 does not have. freedo-dev config names it.
static const uint8_t VERSION_SX1262 = 0x62;

static const double CC_XTAL_HZ = 26000000.0;
static const double CC_OFFSET_HZ = CC_XTAL_HZ / 16384.0;  // one unit of FSCTRL0
static const double SX_XTAL_HZ = 32000000.0;
static const double SX_FREQ_STEP = SX_XTAL_HZ / 33554432.0;  // 2^25
static const int FSCTRL0_NOMINAL = 0x34;  // as in sx1276.h: the host starts here uncalibrated

static const uint32_t BUSY_WAIT_US = 10000;
static const uint16_t QUEUE_LEN = 512;
static const uint8_t RX_MAX_LEN = 0xFF;

// The receive bandwidths of GFSK, double sided as the CC1101 counts them, and their codes.
static const struct {
  uint32_t hz;
  uint8_t code;
} BANDWIDTHS[] = {
    {4800, 0x1F},   {5800, 0x17},   {7300, 0x0F},   {9700, 0x1E},   {11700, 0x16},  {14600, 0x0E},
    {19500, 0x1D},  {23400, 0x15},  {29300, 0x0D},  {39000, 0x1C},  {46900, 0x14},  {58600, 0x0C},
    {78200, 0x1B},  {93800, 0x13},  {117300, 0x0B}, {156200, 0x1A}, {187200, 0x12}, {234300, 0x0A},
    {312000, 0x19}, {373600, 0x11}, {467000, 0x09}};

enum : uint8_t { STATE_IDLE, STATE_RX, STATE_TX };

static bool active = false;
static int pinReset = -1;
static int pinBusy = -1;
static SPISettings spi(8000000, MSBFIRST, SPI_MODE0);

static uint8_t shadow[0x30];
static uint8_t paTable;
static bool dirty;
static bool loaded;  // the chip holds the packet settings, so another sync word is a chip reset
static uint8_t state;
static uint8_t packetLen;  // the payload length of the packet settings in the chip

// Bytes of received frames as the CC1101 RX FIFO holds them: length, payload, RSSI, LQI/CRC.
// One more byte follows each frame, its FREQEST, which rxPop takes out with the last byte.
static uint8_t rxq[QUEUE_LEN];
static uint16_t rxFirst, rxCount;
static bool rxOverflow;
static int16_t popLeft;
static uint32_t goodStampLo;  // gdo0StampLo of the last frame with a good CRC

// The first look that saw the sync word of the frame on its way in, 0 before. A frame that breaks
// off after its sync word ends in no RxDone, and the flag would mark the channel busy for good.
static uint32_t syncSeenUs;
// The longest frame takes 41 ms on air at 50 kBaud.
static const uint32_t SYNC_HOLD_US = 50000;

static uint8_t txq[1 + MAX_TX_FRAME];
static uint16_t txLen;
static bool txWaiting;  // STX came before the whole frame

static bool waitBusy() {
  uint32_t start = micros();
  while (digitalRead(pinBusy)) {
    if (micros() - start > BUSY_WAIT_US) return false;
  }
  return true;
}

// One command: the opcode, the arguments, then n bytes of answer after the status byte.
static void command(uint8_t op, const uint8_t *args, uint8_t argLen, uint8_t *answer = nullptr,
                    uint8_t answerLen = 0) {
  waitBusy();
  SPI.beginTransaction(spi);
  digitalWrite(PIN_CS, LOW);
  SPI.transfer(op);
  for (uint8_t i = 0; i < argLen; i++) SPI.transfer(args[i]);
  if (answerLen > 0) {
    SPI.transfer(0);  // the status byte
    for (uint8_t i = 0; i < answerLen; i++) answer[i] = SPI.transfer(0);
  }
  digitalWrite(PIN_CS, HIGH);
  SPI.endTransaction();
}

static void command(uint8_t op, std::initializer_list<uint8_t> args) {
  command(op, args.begin(), (uint8_t)args.size());
}

static void writeRegs(uint16_t addr, const uint8_t *val, uint8_t n) {
  uint8_t b[2 + 8] = {(uint8_t)(addr >> 8), (uint8_t)addr};
  memcpy(b + 2, val, n);
  command(OP_WRITE_REG, b, 2 + n);
}

static uint8_t readReg(uint16_t addr) {
  uint8_t a[2] = {(uint8_t)(addr >> 8), (uint8_t)addr}, v = 0;
  command(OP_READ_REG, a, 2, &v, 1);
  return v;
}

static uint16_t irqStatus() {
  uint8_t b[2] = {0};
  command(OP_GET_IRQ, nullptr, 0, b, 2);
  return ((uint16_t)b[0] << 8) | b[1];
}

static void clearIrq(uint16_t mask) {
  command(OP_CLEAR_IRQ, {(uint8_t)(mask >> 8), (uint8_t)mask});
}

static uint16_t deviceErrors() {
  uint8_t b[2] = {0};
  command(OP_GET_ERRORS, nullptr, 0, b, 2);
  return ((uint16_t)b[0] << 8) | b[1];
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
  else if (--popLeft == 0) rxTakeByte();  // FREQEST: the SX1262 has none to report
  return b;
}

static void rxClear() {
  rxFirst = rxCount = 0;
  rxOverflow = false;
  popLeft = 0;
}

// RSSI in the encoding of the CC1101: half dB steps above -74 dBm. The chip counts -dBm in
// half dB steps.
static uint8_t rssiRaw(uint8_t minusHalfDb) {
  int v = 2 * RSSI_OFFSET_DBM - (int)minusHalfDb;
  return (uint8_t)(int8_t)constrain(v, -128, 127);
}

static uint8_t rssiNow() {
  if (state != STATE_RX) return 0x80;
  uint8_t v = 0;
  command(OP_RSSI_INST, nullptr, 0, &v, 1);
  return rssiRaw(v);
}

static void setPacketLen(uint8_t n) {
  // Preamble in bits, its detector at 16 bits, a 32-bit sync word, no address, variable length,
  // 2 CRC bytes, no whitening.
  static const uint8_t PREAMBLE_BYTES[] = {2, 3, 4, 6, 8, 12, 16, 24};  // NUM_PREAMBLE of MDMCFG1
  uint16_t preamble = 8 * PREAMBLE_BYTES[(shadow[0x13] >> 4) & 0x07];
  command(OP_PACKET_PARAMS, {(uint8_t)(preamble >> 8), (uint8_t)preamble, 0x05, 0x20, 0x00, 0x01, n,
                             0x02, 0x00});
  packetLen = n;
}

static uint32_t freqWord(double hz) { return (uint32_t)(hz / SX_FREQ_STEP + 0.5); }

// Load the settings that follow from the CC1101 registers. The chip is in standby.
static void apply() {
  dirty = false;
  uint32_t freq = ((uint32_t)shadow[0x0D] << 16) | ((uint32_t)shadow[0x0E] << 8) | shadow[0x0F];
  double spacing = CC_XTAL_HZ / 262144.0 * (256 + shadow[0x14]) * (1 << (shadow[0x13] & 0x03));
  double hz = CC_XTAL_HZ / 65536.0 * freq + spacing * shadow[0x0A] +
              CC_OFFSET_HZ * ((int)(int8_t)shadow[0x0C] - FSCTRL0_NOMINAL);
  uint32_t frf = freqWord(hz);
  command(OP_RF_FREQ, {(uint8_t)(frf >> 24), (uint8_t)(frf >> 16), (uint8_t)(frf >> 8), (uint8_t)frf});

  double rate = (256.0 + shadow[0x11]) * (double)(1UL << (shadow[0x10] & 0x0F)) * CC_XTAL_HZ / 268435456.0;
  uint32_t br = (uint32_t)(32.0 * SX_XTAL_HZ / rate + 0.5);
  double dev = CC_XTAL_HZ / 131072.0 * (8 + (shadow[0x15] & 0x07)) * (1 << ((shadow[0x15] >> 4) & 0x07));
  uint32_t fdev = freqWord(dev);
  double bw = CC_XTAL_HZ / (8.0 * (4 + ((shadow[0x10] >> 4) & 0x03)) * (1 << (shadow[0x10] >> 6)));
  uint8_t bwCode = BANDWIDTHS[sizeof(BANDWIDTHS) / sizeof(BANDWIDTHS[0]) - 1].code;
  for (const auto &b : BANDWIDTHS) {
    if (b.hz >= bw) {
      bwCode = b.code;
      break;
    }
  }
  // Gaussian shaping BT 0.5, as the SX1276 backend uses.
  command(OP_MODULATION, {(uint8_t)(br >> 16), (uint8_t)(br >> 8), (uint8_t)br, 0x09, bwCode,
                          (uint8_t)(fdev >> 16), (uint8_t)(fdev >> 8), (uint8_t)fdev});
  setPacketLen(RX_MAX_LEN);
  const uint8_t crc[4] = {0xFF, 0xFF, 0x80, 0x05};  // the CRC-16 of the CC1101
  writeRegs(REG_CRC, crc, 4);
  uint8_t sync[4];
  for (uint8_t i = 0; i < 4; i++) sync[i] = shadow[0x04 + (i & 1)];
  writeRegs(REG_SYNC, sync, 4);
  const uint8_t gain = RX_GAIN_BOOSTED;
  writeRegs(REG_RX_GAIN, &gain, 1);
  // The high power PA at its settings for 14 dBm, and 4 dB below them: about 10 dBm, near the
  // 11 dBm of a CC1101 with PATABLE 0xC0. Any other PATABLE value gets the minimum, -9 dBm.
  // The output power is not measured.
  command(OP_PA_CONFIG, {0x02, 0x02, 0x00, 0x01});
  command(OP_TX_PARAMS, {(uint8_t)(paTable == 0xC0 ? 18 : -9), 0x02});  // 40 us ramp
  loaded = true;
}

static void standby() {
  command(OP_STANDBY, {STANDBY_XOSC});
  state = STATE_IDLE;
}

static void startRx() {
  if (state != STATE_IDLE) standby();
  if (dirty) apply();
  if (packetLen != RX_MAX_LEN) setPacketLen(RX_MAX_LEN);
  clearIrq(IRQ_ALL);
  syncSeenUs = 0;
  command(OP_RX, {0xFF, 0xFF, 0xFF});  // continuous
  state = STATE_RX;
}

// Move a frame that came in from the chip to the queue.
static void rxPump() {
  if (state != STATE_RX || !digitalRead(PIN_GDO0)) return;
  uint16_t irq = irqStatus();
  if (!(irq & IRQ_RX_DONE)) {
    clearIrq(irq & IRQ_DIO1);
    return;
  }
  uint8_t bs[2] = {0}, ps[3] = {0};
  command(OP_RX_BUF_STATUS, nullptr, 0, bs, 2);
  command(OP_PACKET_STATUS, nullptr, 0, ps, 3);
  clearIrq(IRQ_ALL);
  syncSeenUs = 0;
  uint8_t len = bs[0];
  bool crcOk = !(irq & IRQ_CRC_ERR) && !(ps[0] & RX_STATUS_LENGTH_ERR);
  // IOCFG0 0x07 of a CC1101 stamps frames with a good CRC only. RxDone comes with every frame,
  // so a bad one gives the stamp back.
  if (crcOk) goodStampLo = gdo0StampLo.load(std::memory_order_relaxed);
  else gdo0StampLo.store(goodStampLo, std::memory_order_relaxed);
  if (len == 0) return;
  if (rxCount + len + 4 > QUEUE_LEN) {
    rxOverflow = true;
    return;
  }
  uint8_t buf[256] = {0};
  waitBusy();
  SPI.beginTransaction(spi);
  digitalWrite(PIN_CS, LOW);
  SPI.transfer(OP_READ_BUF);
  SPI.transfer(bs[1]);  // the offset of the frame
  SPI.transfer(0);      // the status byte
  SPI.transferBytes(buf, buf, len);
  digitalWrite(PIN_CS, HIGH);
  SPI.endTransaction();
  rxPush(len);
  for (uint8_t i = 0; i < len; i++) rxPush(buf[i]);
  rxPush(rssiRaw(ps[1]));
  rxPush(crcOk ? CRC_OK_BIT : 0);
  rxPush(0);  // FREQEST
}

// True while a frame whose sync word came in is on its way.
static bool frameArriving() {
  if (state != STATE_RX) return false;
  uint16_t irq = irqStatus();
  if ((irq & (IRQ_SYNC | IRQ_RX_DONE)) != IRQ_SYNC) {
    syncSeenUs = 0;
    return false;
  }
  uint32_t now = micros() | 1;
  if (syncSeenUs == 0) syncSeenUs = now;
  if (now - syncSeenUs < SYNC_HOLD_US) return true;
  clearIrq(IRQ_SYNC | IRQ_PREAMBLE);
  syncSeenUs = 0;
  return false;
}

// CCA_MODE 3 of the CC1101: a receiver refuses STX while the channel is busy.
static bool channelClear() {
  if (frameArriving()) return false;
  return (int)(int8_t)rssiNow() < 2 * ((int)lbtThresholdDbm + RSSI_OFFSET_DBM);
}

static bool txComplete() { return txLen >= 1 && txLen >= (uint16_t)txq[0] + 1; }

static void launchTx() {
  txWaiting = false;
  uint8_t n = txq[0];
  if (n == 0 || n > MAX_TX_FRAME) {
    txLen = 0;
    startRx();
    return;
  }
  if (state != STATE_IDLE) standby();
  if (dirty) apply();
  setPacketLen(n);
  waitBusy();
  SPI.beginTransaction(spi);
  digitalWrite(PIN_CS, LOW);
  SPI.transfer(OP_WRITE_BUF);
  SPI.transfer(0);
  for (uint8_t i = 0; i < n; i++) SPI.transfer(txq[1 + i]);
  digitalWrite(PIN_CS, HIGH);
  SPI.endTransaction();
  clearIrq(IRQ_ALL);
  command(OP_TX, {0x00, 0x00, 0x00});  // no timeout
  state = STATE_TX;
}

static void txPump() {
  if (state != STATE_TX) return;
  if (txWaiting) {
    if (txComplete()) launchTx();
    return;
  }
  if (!digitalRead(PIN_GDO0)) return;
  if (irqStatus() & IRQ_TX_DONE) {
    txLen = 0;
    startRx();  // MCSM1 TXOFF_MODE=RX of the host register set
  }
}

// The sketch writes the first 64 bytes, strobes STX and then writes the rest. The SX1262 needs
// the whole frame first, so the frame goes out once its last byte is there.
static void startTx() {
  if (state == STATE_RX && (shadow[0x17] & 0x30) == 0x30 && !channelClear()) return;
  if (txComplete()) {
    launchTx();
    return;
  }
  if (state != STATE_IDLE) standby();
  txWaiting = true;
  state = STATE_TX;
}

static void shadowReset() {
  memset(shadow, 0, sizeof(shadow));
  shadow[CC_IOCFG0] = GDO_RESET_VALUE;
  dirty = true;
  loaded = false;
}

// Hardware reset and the setup that does not follow from the CC1101 registers. The board has a
// TCXO on DIO3 and its antenna switch on DIO2.
static void reset() {
  digitalWrite(pinReset, LOW);
  pinMode(pinReset, OUTPUT);
  delayMicroseconds(200);
  pinMode(pinReset, INPUT);
  delay(2);
  waitBusy();
  command(OP_STANDBY, {0x00});
  command(OP_TCXO, {0x02, 0x00, 0x01, 0x40});  // 1.8 V, 5 ms
  command(OP_CALIBRATE, {0x7F});
  delay(5);
  waitBusy();
  command(OP_CLEAR_ERRORS, {0x00, 0x00});
  command(OP_STANDBY, {STANDBY_XOSC});
  command(OP_RF_SWITCH, {0x01});
  command(OP_REGULATOR, {0x01});  // DC-DC
  command(OP_PACKET_TYPE, {0x00});  // GFSK
  command(OP_BUFFER_BASE, {0x00, 0x00});
  command(OP_FALLBACK, {FALLBACK_FS});
  command(OP_SET_IRQ, {(uint8_t)(IRQ_ALL >> 8), (uint8_t)IRQ_ALL, (uint8_t)(IRQ_DIO1 >> 8),
                       (uint8_t)IRQ_DIO1, 0, 0, 0, 0});
  packetLen = 0;
  shadowReset();
  rxClear();
  txLen = 0;
  txWaiting = false;
  state = STATE_IDLE;
}

// The host reads the result of SCAL from FSCAL1, where a CC1101 shows 0x3F without a lock.
static const uint8_t CC_FSCAL1 = 0x25;
static const uint8_t FSCAL1_NO_LOCK = 0x3F;

static void calibrate() {
  standby();
  if (dirty) apply();
  command(OP_CAL_IMAGE, {0xD7, 0xDB});  // 863 to 870 MHz
  command(OP_CLEAR_ERRORS, {0x00, 0x00});
  command(OP_FS, {});
  delayMicroseconds(200);
  bool locked = !(deviceErrors() & ERR_PLL_LOCK);
  standby();
  shadow[CC_FSCAL1] = locked ? 0x00 : FSCAL1_NO_LOCK;
}

static void strobe(uint8_t addr) {
  switch (addr) {
    case CC_SRES: reset(); break;
    case 0x33: calibrate(); break;  // SCAL
    case CC_SRX:
      if (state != STATE_RX) startRx();
      break;
    case CC_STX: startTx(); break;
    case CC_SIDLE: standby(); break;
    case CC_SFRX: rxClear(); break;
    case CC_SFTX:
      txLen = 0;
      txWaiting = false;
      break;
    default: break;
  }
}

static uint8_t status(uint8_t addr) {
  switch (addr) {
    case 0x31: return VERSION_SX1262;
    case CC_FREQEST: return 0;
    case CC_RSSI: return rssiNow();
    case CC_PKTSTATUS: return frameArriving() ? PKT_SFD_BIT : 0;
    case CC_MARCSTATE:
      txPump();
      return state == STATE_TX ? MARC_TX : state == STATE_RX ? MARC_RX : 0x01;
    case CC_RXBYTES:
      rxPump();
      return (rxOverflow ? FIFO_ERROR_BIT : 0) | min<uint16_t>(rxCount, FIFO_SIZE);
    case CC_TXBYTES:
      // A frame that waits for its last bytes leaves room in the FIFO, one that is on the air
      // is in the chip.
      txPump();
      return 0;
    default: return 0;
  }
}

static uint8_t readShadow(uint8_t addr) {
  // A chip that reset on its own lost the sync word.
  if (addr == CC_IOCFG0 && loaded && readReg(REG_SYNC) != shadow[0x04]) {
    shadowReset();
    state = STATE_IDLE;
  }
  return shadow[addr];
}

static void writeShadow(uint8_t addr, uint8_t val) {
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
        if (rd) p[i] = readShadow(addr);
        else writeShadow(addr, val);
        if (burst) addr++;
      }
      i++;
    } while (burst);
  }
  if (txWaiting && txComplete()) launchTx();
}

// True when an SX1262 answers on the pins in force: BUSY falls after the reset, a register takes
// a value, and the next reset clears it.
static bool present(int reset_, int busy) {
  pinReset = reset_;
  pinBusy = busy;
  pinMode(pinBusy, INPUT);
  reset();
  if (digitalRead(pinBusy)) return false;
  const uint8_t mark = 0xA5;
  writeRegs(REG_SYNC, &mark, 1);
  if (readReg(REG_SYNC) != mark) return false;
  reset();
  return readReg(REG_SYNC) != mark;
}

}  // namespace sx1262
