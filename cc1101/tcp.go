package cc1101

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"go.bug.st/serial"
)

// The bridge protocol over Wi-Fi. A port name "tcp://host[:port]" selects it, and the
// key comes from the environment so that it never shows in a process list or a log.
// firmware/cc1101_bridge/link_tcp.h describes the handshake and the records.
const (
	tcpScheme = "tcp://"
	tcpPort   = "6638"
	// BridgeKeyEnv holds the key of the Wi-Fi link, 64 hex digits.
	BridgeKeyEnv = "FREEDO_BRIDGE_KEY"
	// BridgeKeyLen is the length of that key in bytes.
	BridgeKeyLen = 32

	tcpHello     = "FRB1"
	tcpRecordMax = 5 + maxReqPayload
	tcpDialWait  = 3 * time.Second
	tcpWriteWait = time.Second
	// tcpRedialEvery keeps a bridge that left the network from costing every request a dial.
	tcpRedialEvery = time.Second
)

// ErrUnreachable means that the Wi-Fi bridge did not take a connection. It can be off, still
// starting, or busy with another host, so a later try can work.
var ErrUnreachable = errors.New("the Wi-Fi bridge is not reachable")

// ParseBridgeKey reads the key of the Wi-Fi link.
func ParseBridgeKey(s string) ([]byte, error) {
	key, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(key) != BridgeKeyLen {
		return nil, fmt.Errorf("the bridge key must be %d hex digits", 2*BridgeKeyLen)
	}
	return key, nil
}

// netPort is the encrypted TCP link as a serial.Port. A lost connection looks like a
// lost reply: reads time out, and the next write connects again. The host already
// recovers from lost replies, and it checks the radio configuration by itself.
type netPort struct {
	addr     string
	key      []byte
	conn     net.Conn
	rx, tx   cipher.AEAD
	rxCount  uint64
	txCount  uint64
	timeout  time.Duration
	lastDial time.Time
	raw      []byte // received bytes that do not fill a record yet
	plain    []byte
}

func openTCP(name string) (*netPort, error) {
	key, err := ParseBridgeKey(os.Getenv(BridgeKeyEnv))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", BridgeKeyEnv, err)
	}
	addr := strings.TrimPrefix(name, tcpScheme)
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, tcpPort)
	}
	p := &netPort{addr: addr, key: key, timeout: 100 * time.Millisecond}
	if err := p.dial(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	return p, nil
}

func (p *netPort) dial() error {
	p.drop()
	p.lastDial = time.Now()
	conn, err := net.DialTimeout("tcp", p.addr, tcpDialWait)
	if err != nil {
		return err
	}
	conn.SetDeadline(time.Now().Add(tcpDialWait))
	hello := make([]byte, len(tcpHello)+16)
	if _, err := io.ReadFull(conn, hello); err != nil {
		conn.Close()
		return fmt.Errorf("bridge handshake: %w", err)
	}
	if string(hello[:len(tcpHello)]) != tcpHello {
		conn.Close()
		return errors.New("bridge handshake: not a bridge")
	}
	host := make([]byte, 16)
	rand.Read(host)
	if _, err := conn.Write(host); err != nil {
		conn.Close()
		return fmt.Errorf("bridge handshake: %w", err)
	}
	conn.SetDeadline(time.Time{})
	randoms := append(hello[len(tcpHello):], host...)
	p.tx = linkAEAD(p.key, "freedo host to bridge", randoms)
	p.rx = linkAEAD(p.key, "freedo bridge to host", randoms)
	p.conn, p.rxCount, p.txCount = conn, 0, 0
	return nil
}

func linkAEAD(key []byte, label string, randoms []byte) cipher.AEAD {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(label))
	mac.Write(randoms)
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		panic(err) // the key length is fixed
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return aead
}

func linkNonce(counter uint64) []byte {
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint64(nonce[4:], counter)
	return nonce
}

func (p *netPort) drop() {
	if p.conn != nil {
		p.conn.Close()
		p.conn = nil
	}
	p.raw, p.plain = nil, nil
}

// take decrypts the first whole record of raw. False means that it is not complete.
func (p *netPort) take() (bool, error) {
	if len(p.raw) < 2 {
		return false, nil
	}
	n := int(binary.BigEndian.Uint16(p.raw))
	if n == 0 || n > tcpRecordMax {
		return false, fmt.Errorf("bridge record of %d bytes", n)
	}
	end := 2 + n + p.rx.Overhead()
	if len(p.raw) < end {
		return false, nil
	}
	plain, err := p.rx.Open(nil, linkNonce(p.rxCount), p.raw[2:end], p.raw[:2])
	if err != nil {
		return false, err
	}
	p.rxCount++
	p.raw = append([]byte(nil), p.raw[end:]...)
	p.plain = plain
	return true, nil
}

// Read follows serial.Port: it returns 0 and no error when the timeout passes.
func (p *netPort) Read(b []byte) (int, error) {
	deadline := time.Now().Add(p.timeout)
	buf := make([]byte, 2048)
	for len(p.plain) == 0 {
		if p.conn == nil {
			time.Sleep(time.Until(deadline))
			return 0, nil
		}
		if ok, err := p.take(); err != nil {
			p.drop()
			continue
		} else if ok {
			continue
		}
		p.conn.SetReadDeadline(deadline)
		n, err := p.conn.Read(buf)
		p.raw = append(p.raw, buf[:n]...)
		if n == 0 && errors.Is(err, os.ErrDeadlineExceeded) {
			return 0, nil
		}
		if n == 0 && err != nil {
			p.drop()
		}
	}
	n := copy(b, p.plain)
	p.plain = p.plain[n:]
	return n, nil
}

func (p *netPort) Write(b []byte) (int, error) {
	if p.conn == nil {
		if time.Since(p.lastDial) < tcpRedialEvery || p.dial() != nil {
			return len(b), nil
		}
	}
	for rest := b; len(rest) > 0; {
		chunk := rest[:min(len(rest), tcpRecordMax)]
		rest = rest[len(chunk):]
		rec := binary.BigEndian.AppendUint16(nil, uint16(len(chunk)))
		rec = p.tx.Seal(rec, linkNonce(p.txCount), chunk, rec[:2])
		p.txCount++
		p.conn.SetWriteDeadline(time.Now().Add(tcpWriteWait))
		if _, err := p.conn.Write(rec); err != nil {
			p.drop()
			break
		}
	}
	return len(b), nil
}

func (p *netPort) Close() error {
	p.drop()
	return nil
}

func (p *netPort) SetReadTimeout(t time.Duration) error {
	p.timeout = t
	return nil
}

// A network link has no line settings.
func (p *netPort) SetMode(*serial.Mode) error { return nil }
func (p *netPort) Drain() error               { return nil }
func (p *netPort) ResetInputBuffer() error    { p.plain = nil; return nil }
func (p *netPort) ResetOutputBuffer() error   { return nil }
func (p *netPort) SetDTR(bool) error          { return nil }
func (p *netPort) SetRTS(bool) error          { return nil }
func (p *netPort) Break(time.Duration) error  { return nil }
func (p *netPort) GetModemStatusBits() (*serial.ModemStatusBits, error) {
	return &serial.ModemStatusBits{}, nil
}

// WiFiStatus is the state of the network link of the bridge.
type WiFiStatus struct {
	Stored    bool
	Connected bool
	IP        net.IP
	RSSI      int           // dBm of the access point
	Reset     byte          // esp_reset_reason of the last start
	Rejoins   int           // times the bridge came back to the network, modulo 256
	Uptime    time.Duration // modulo 49 days
	MinHeap   int           // lowest free memory since the start, in bytes
}

// WiFi reads the state of the network link.
func (b *Bridge) WiFi() (WiFiStatus, error) { return b.wifi(nil) }

// StoreWiFi gives the bridge its network and the key of the link. The bridge takes it
// over USB only.
func (b *Bridge) StoreWiFi(ssid, pass string, key []byte) error {
	if len(ssid) == 0 || len(ssid) > 32 {
		return errors.New("the network name must have 1 to 32 bytes")
	}
	if len(pass) > 64 {
		return errors.New("the network password must have 64 bytes at most")
	}
	if len(key) != BridgeKeyLen {
		return fmt.Errorf("the bridge key must have %d bytes", BridgeKeyLen)
	}
	p := append([]byte{1, byte(len(ssid))}, ssid...)
	p = append(append(p, byte(len(pass))), pass...)
	_, err := b.wifi(append(p, key...))
	return err
}

// ClearWiFi turns the network link off.
func (b *Bridge) ClearWiFi() error {
	_, err := b.wifi([]byte{1})
	return err
}

func (b *Bridge) wifi(payload []byte) (WiFiStatus, error) {
	status, d, err := b.req(cmdWiFi, payload, okLen(17))
	if err != nil {
		return WiFiStatus{}, err
	}
	if status != 0 {
		return WiFiStatus{}, fmt.Errorf("the bridge refused the WIFI command: status 0x%02x", status)
	}
	return WiFiStatus{
		Stored: d[0] != 0, Connected: d[1] != 0, IP: net.IP(d[2:6]),
		RSSI: int(int8(d[6])), Reset: d[7], Rejoins: int(d[8]),
		Uptime:  time.Duration(binary.BigEndian.Uint32(d[9:])) * time.Second,
		MinHeap: int(binary.BigEndian.Uint32(d[13:])),
	}, nil
}
