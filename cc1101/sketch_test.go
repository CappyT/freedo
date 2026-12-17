package cc1101

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// At 250000 baud or less the ESP32 core clocks the UART from a 1 MHz tick, and
// a CH340 adapter garbled 28 of 100 replies at 230400. The sketch has to name
// the APB clock before it opens the port.
func TestSketchClocksTheUARTFromAPB(t *testing.T) {
	sketch, err := os.ReadFile("../firmware/cc1101_bridge/cc1101_bridge.ino")
	if err != nil {
		t.Fatal(err)
	}
	text := string(sketch)
	clock := strings.Index(text, "Serial.setClockSource(UART_CLK_SRC_APB)")
	begin := strings.Index(text, "Serial.begin(SERIAL_BAUD)")
	if clock < 0 || begin < 0 || clock > begin {
		t.Fatalf("setClockSource at %d, begin at %d: the APB clock has to come first", clock, begin)
	}
	if want := fmt.Sprintf("SERIAL_BAUD = %d;", DefaultBaud); !strings.Contains(text, want) {
		t.Fatalf("the sketch does not say %q: the host and the firmware disagree on the rate", want)
	}
}

// The sketch has no host harness, so this pins the guard that keeps a damaged
// Enhanced ACK from counting as an anchor miss.
func TestSketchDamagedAckIsNoAnchorMiss(t *testing.T) {
	sketch, err := os.ReadFile("../firmware/cc1101_bridge/cc1101_bridge.ino")
	if err != nil {
		t.Fatal(err)
	}
	text := string(sketch)
	for _, want := range []string{
		"if (!(txn.sawAckLen && txn.anchored)) anchorMiss(txn.job.shortAddr);",
		"if (!crcOk && raw[0] == CSL_ACK_LEN_BYTE) txn.sawAckLen = true;",
		"CSL_ACK_LEN_BYTE = 29;",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the sketch does not say %q", want)
		}
	}
}

// The sketch has no host harness, so this pins the two measures that keep the
// SPI clock from damaging a weak frame on air: the weakest drive on the lines of
// the ESP32, set after the SPI start that configures the pins, and an RX FIFO
// read whose data bytes go in one transfer.
func TestSketchKeepsTheSPILinesQuiet(t *testing.T) {
	sketch, err := os.ReadFile("../firmware/cc1101_bridge/cc1101_bridge.ino")
	if err != nil {
		t.Fatal(err)
	}
	text := string(sketch)
	begin := strings.Index(text, "SPI.begin(PIN_SCK, PIN_MISO, PIN_MOSI, PIN_CS)")
	if begin < 0 {
		t.Fatal("the sketch does not start SPI on the four pins")
	}
	for _, pin := range []string{"PIN_SCK", "PIN_MOSI", "PIN_CS"} {
		want := fmt.Sprintf("gpio_set_drive_capability((gpio_num_t)%s, GPIO_DRIVE_CAP_0);", pin)
		if at := strings.Index(text, want); at < begin {
			t.Errorf("%q at %d, SPI.begin at %d: the drive strength has to follow the SPI start", want, at, begin)
		}
	}
	if want := "SPI.transferBytes((const uint8_t *)words, (uint8_t *)words, n);"; !strings.Contains(text, want) {
		t.Errorf("the sketch does not say %q: the FIFO read has a gap after each byte", want)
	}
}

// This pins the lines that the host depends on: the command byte and the type
// byte and length of the bad frame record.
func TestSketchBadFrameContract(t *testing.T) {
	sketch, err := os.ReadFile("../firmware/cc1101_bridge/cc1101_bridge.ino")
	if err != nil {
		t.Fatal(err)
	}
	text := string(sketch)
	for _, want := range []string{
		fmt.Sprintf("CMD_BADFRAMES = 0x%02x", cmdBadFrames),
		fmt.Sprintf("respBuf[0] = %d;", cslQueueBadFrame),
		fmt.Sprintf("sendResp(ST_OK, respBuf, %d);", badFrameRecordLen),
		fmt.Sprintf("respBuf[0] = %d;", cslQueueBadFrameHead),
		"sendResp(ST_OK, respBuf, 9 + bad->headLen);",
		fmt.Sprintf("CSL_BAD_HEAD = %d;", badFrameHeadMax),
		fmt.Sprintf("BAD_LEVEL_SHORT = %d;", badFrameLevelShort),
		fmt.Sprintf("BAD_LEVEL_HEAD = %d;", badFrameLevelHead),
		"if (p[0] > BAD_LEVEL_HEAD) {",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the sketch does not say %q", want)
		}
	}
}

// The SX1276 backend reads FSCTRL0 relative to the value an uncalibrated host starts from.
func TestSketchSX1276TuneStart(t *testing.T) {
	src, err := os.ReadFile("../firmware/cc1101_bridge/sx1276.h")
	if err != nil {
		t.Fatal(err)
	}
	if want := "FSCTRL0_NOMINAL = 0x34;"; TuneDefault != 0x34 || !strings.Contains(string(src), want) {
		t.Errorf("TuneDefault is %#02x and the backend has to say the same: %q", TuneDefault, want)
	}
}
