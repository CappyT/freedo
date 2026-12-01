package cc1101

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

// badFrameRecord is [2][id][window][length byte][3 bytes][rssi][lqi][freqest]:
// job 0x0102, ACK window, length byte 29, head 42 ee 17, RSSI byte 0xcc (-100 dBm),
// LQI 9, FREQEST -13.
var badFrameRecord = []byte{2, 0x01, 0x02, 0, 29, 0x42, 0xee, 0x17, 0xcc, 9, 0xf3}

func TestPollParsesABadFrameRecord(t *testing.T) {
	b := &Bridge{port: &fakePort{read: autoAckResponse(0, badFrameRecord)}, timeout: time.Millisecond}
	event, err := b.PollCSLQueue()
	if err != nil || event == nil || event.BadFrame == nil || event.Completion != nil || event.Inbound != nil {
		t.Fatalf("event=%+v err=%v", event, err)
	}
	bad := event.BadFrame
	if bad.ID != 0x0102 || bad.Window != BadFrameACK || bad.Window.String() != "ack" {
		t.Errorf("id=%#x window=%v", bad.ID, bad.Window)
	}
	f := bad.Frame
	if f.CRCOK || f.WireLen != 29 || !bytes.Equal(f.Payload, []byte{0x42, 0xee, 0x17}) {
		t.Errorf("crcok=%t wirelen=%d head=%x", f.CRCOK, f.WireLen, f.Payload)
	}
	if f.RSSIdBm != -100 || f.LQI != 9 || !f.HasFreqEst || f.FreqEst != -13 {
		t.Errorf("rssi=%v lqi=%d freqest=%d,%t", f.RSSIdBm, f.LQI, f.FreqEst, f.HasFreqEst)
	}
}

func TestPollParsesAFollowWindowRecord(t *testing.T) {
	record := append([]byte(nil), badFrameRecord...)
	record[3] = 1
	bad := parseBadFrame(record)
	if bad == nil || bad.Window != BadFrameFollow || bad.Window.String() != "follow" {
		t.Fatalf("bad frame = %+v", bad)
	}
}

func TestMalformedBadFrameRecordsAreRejected(t *testing.T) {
	short := badFrameRecord[:badFrameRecordLen-1]
	long := append(append([]byte(nil), badFrameRecord...), 0)
	window := append([]byte(nil), badFrameRecord...)
	window[3] = 2
	for name, data := range map[string][]byte{"short": short, "long": long, "unknown window": window} {
		if bad := parseBadFrame(data); bad != nil {
			t.Errorf("%s: parsed %+v", name, bad)
		}
		if _, err := parseCSLQueueEvent(0, data); err == nil {
			t.Errorf("%s: the poll reply was accepted", name)
		}
	}
	if _, err := parseCSLQueueEvent(0x16, badFrameRecord); err == nil {
		t.Error("a record with an error status was accepted")
	}
}

// The firmware sends a record only after the host asked for it, so a poll reply
// of a v2.11 bridge has no record type, and its completion still parses.
func TestCompletionStillParsesWithTheRecordType(t *testing.T) {
	completion := []byte{0, 0x01, 0x02, 0, 5}
	event, err := parseCSLQueueEvent(cslTxNoAck, completion)
	if err != nil || event == nil || event.Completion == nil || event.BadFrame != nil {
		t.Fatalf("event=%+v err=%v", event, err)
	}
}

func TestSetBadFrameReportsSendsTheSwitch(t *testing.T) {
	for _, on := range []bool{true, false} {
		want := byte(0)
		if on {
			want = 1
		}
		p := &fakePort{read: autoAckResponse(0, []byte{want})}
		b := &Bridge{port: p, timeout: time.Second}
		if err := b.SetBadFrameReports(on); err != nil {
			t.Fatalf("on=%t: %v", on, err)
		}
		if req := withCRC([]byte{reqMagic, cmdBadFrames, 0, 1, want}); !bytes.Equal(p.writes[0], req) {
			t.Fatalf("on=%t: request %x, want %x", on, p.writes[0], req)
		}
	}
}

func TestSetBadFrameReportsRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		reply []byte
		check func(error) bool
	}{
		"a firmware without the command": {autoAckResponse(statusBadCmd, nil), func(err error) bool { return errors.Is(err, ErrBadFrameReportsUnsupported) }},
		"a refused length":               {autoAckResponse(statusBadLen, nil), func(err error) bool { return err != nil && !errors.Is(err, ErrBadFrameReportsUnsupported) }},
		"a reply that does not echo":     {autoAckResponse(0, []byte{0}), func(err error) bool { return err != nil }},
	} {
		b := &Bridge{port: &fakePort{read: tc.reply}, timeout: time.Second}
		if err := b.SetBadFrameReports(true); !tc.check(err) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// With the option, Configure turns the records on before the airtime load and
// CONFIGURED. Without it, Configure sends nothing about them.
func TestConfigureAsksForBadFrameRecordsOnlyOnRequest(t *testing.T) {
	for name, tc := range map[string]struct {
		opts []ConfigureOption
		want []byte
	}{
		"requested": {[]ConfigureOption{WithBadFrameReports()}, []byte{1}},
		"default":   {nil, nil},
	} {
		p := &firmwarePort{}
		b := &Bridge{port: p, timeout: time.Second}
		if err := b.Configure(tc.opts...); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got []byte
		for _, w := range p.writes {
			if w[1] == cmdBadFrames {
				got = append(got, w[4])
			}
		}
		if !bytes.Equal(got, tc.want) {
			t.Errorf("%s: switch requests %x, want %x", name, got, tc.want)
		}
	}
}

// A v2.11 bridge answers ST_BAD_CMD. The host runs on it and gets no records.
func TestConfigureRunsOnAFirmwareWithoutBadFrameRecords(t *testing.T) {
	p := &noBadFramesPort{}
	b := &Bridge{port: p, timeout: time.Second}
	if err := b.Configure(WithBadFrameReports()); err != nil {
		t.Fatal(err)
	}
	if !p.asked || !p.configured {
		t.Fatalf("asked=%t configured=%t", p.asked, p.configured)
	}
}

// noBadFramesPort is a firmware that answers CMD_BADFRAMES with ST_BAD_CMD.
type noBadFramesPort struct {
	firmwarePort
	asked, configured bool
}

func (p *noBadFramesPort) Write(data []byte) (int, error) {
	if data[1] != cmdBadFrames {
		if data[1] == cmdConfigured {
			p.configured = true
		}
		return p.firmwarePort.Write(data)
	}
	p.asked = true
	p.fakePort.Write(data)
	p.cmds = append(p.cmds, data[1])
	p.read = append(p.read, autoAckResponse(statusBadCmd, nil)...)
	return len(data), nil
}
