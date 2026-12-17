package cc1101

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// tcpFirmware answers PING and the register read of Configured as the bridge does.
type tcpFirmware struct {
	net.Listener
	key     []byte
	corrupt atomic.Bool // damage the next reply
	conns   atomic.Int32
	last    atomic.Pointer[net.Conn]
	build   atomic.Pointer[string]                           // of the banner, dev without one
	flash   func(payload []byte) (status byte, reply []byte) // a nil reply is a lost one
}

func newTCPFirmware(t *testing.T, key []byte) *tcpFirmware {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &tcpFirmware{Listener: ln, key: key}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.conns.Add(1)
			f.last.Store(&c)
			go f.serve(c)
		}
	}()
	return f
}

func (f *tcpFirmware) serve(c net.Conn) {
	defer c.Close()
	randoms := bytes.Repeat([]byte{byte(f.conns.Load())}, 16)
	c.Write(append([]byte(tcpHello), randoms...))
	host := make([]byte, 16)
	if _, err := io.ReadFull(c, host); err != nil {
		return
	}
	randoms = append(randoms, host...)
	rx := linkAEAD(f.key, "freedo host to bridge", randoms)
	tx := linkAEAD(f.key, "freedo bridge to host", randoms)
	for n, sent := uint64(0), uint64(0); ; {
		head := make([]byte, 2)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		body := make([]byte, int(binary.BigEndian.Uint16(head))+16)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		req, err := rx.Open(nil, linkNonce(n), body, head)
		if err != nil {
			return
		}
		n++
		var reply []byte
		switch {
		case len(req) > 1 && req[1] == cmdPing:
			build := "dev"
			if v := f.build.Load(); v != nil {
				build = *v
			}
			reply = autoAckResponse(0, []byte("CC1101BRIDGE v2.11 ("+build+")"))
		case len(req) > 1 && req[1] == cmdXfer:
			reply = autoAckResponse(0, []byte{0, iocfg0Tado})
		case len(req) > 5 && req[1] == cmdFlash && f.flash != nil:
			status, body := f.flash(req[4 : len(req)-1])
			if body == nil {
				continue
			}
			reply = autoAckResponse(status, body)
		default:
			continue
		}
		rec := binary.BigEndian.AppendUint16(nil, uint16(len(reply)))
		rec = tx.Seal(rec, linkNonce(sent), reply, rec[:2])
		sent++
		if f.corrupt.Swap(false) {
			rec[len(rec)-1] ^= 1
		}
		if _, err := c.Write(rec); err != nil {
			return
		}
	}
}

func testBridgeKey() []byte { return bytes.Repeat([]byte{0x5A}, BridgeKeyLen) }

func TestTCPLink(t *testing.T) {
	f := newTCPFirmware(t, testBridgeKey())
	t.Setenv(BridgeKeyEnv, hex.EncodeToString(testBridgeKey()))
	b, err := Open(tcpScheme + f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if ok, err := b.Configured(); err != nil || !ok {
		t.Fatalf("configured=%v err=%v", ok, err)
	}

	// A damaged record ends the connection. The request fails as a lost reply does, and
	// the link comes back without a new Open.
	f.corrupt.Store(true)
	if _, err := b.Ping(); err == nil {
		t.Fatal("a damaged record was accepted")
	}
	time.Sleep(tcpRedialEvery)
	if _, err := b.Ping(); err != nil {
		t.Fatalf("ping after a damaged record: %v", err)
	}
	if f.conns.Load() != 2 {
		t.Fatalf("%d connections, want 2", f.conns.Load())
	}

	// So does a connection that the network cut.
	(*f.last.Load()).Close()
	time.Sleep(tcpRedialEvery)
	b.Ping()
	if _, err := b.Ping(); err != nil {
		t.Fatalf("ping after a cut connection: %v", err)
	}
}

func TestTCPLinkNeedsTheKey(t *testing.T) {
	f := newTCPFirmware(t, testBridgeKey())
	t.Setenv(BridgeKeyEnv, "")
	if _, err := Open(tcpScheme + f.Addr().String()); err == nil || !strings.Contains(err.Error(), BridgeKeyEnv) {
		t.Fatalf("open without a key: %v", err)
	}
	t.Setenv(BridgeKeyEnv, strings.Repeat("11", BridgeKeyLen))
	if b, err := Open(tcpScheme + f.Addr().String()); err == nil {
		b.Close()
		t.Fatal("a wrong key opened the link")
	}
}

// The sketch has no host harness, so this pins what both ends of the link have to agree on.
func TestSketchTCPContract(t *testing.T) {
	text := ""
	for _, name := range []string{"cc1101_bridge.ino", "link_tcp.h"} {
		src, err := os.ReadFile("../firmware/cc1101_bridge/" + name)
		if err != nil {
			t.Fatal(err)
		}
		text += string(src)
	}
	for _, want := range []string{
		"CMD_WIFI = 0x13",
		"PORT = " + tcpPort + ";",
		"{'F', 'R', 'B', '1'}",
		`"freedo host to bridge"`,
		`"freedo bridge to host"`,
		"RECORD_MAX = 5 + MAX_PAYLOAD;",
		"if (!msg->usb || p[0] != 1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the sketch does not say %q", want)
		}
	}
}

// A bridge that is off can answer later, so the caller has to tell it from a bad key.
func TestTCPBridgeOffIsUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	t.Setenv(BridgeKeyEnv, strings.Repeat("ab", BridgeKeyLen))
	if _, err := Open(tcpScheme + addr); !errors.Is(err, ErrUnreachable) {
		t.Errorf("bridge off: %v, want ErrUnreachable", err)
	}
	t.Setenv(BridgeKeyEnv, "ab")
	if _, err := Open(tcpScheme + addr); err == nil || errors.Is(err, ErrUnreachable) {
		t.Errorf("bad key: %v, want an error that is not ErrUnreachable", err)
	}
}
