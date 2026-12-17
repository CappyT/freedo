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
	// tcpHelloWait is short: the bridge sends its hello at once, or a USB host holds it.
	tcpHelloWait = time.Second
	// A dial can cost a request tcpDialWait. The pause after a failed one doubles between these
	// two, so a bridge that is off or busy does not cost every request that time.
	tcpRedialEvery = time.Second
	tcpRedialMax   = 8 * time.Second
	// tcpSilentMax missed replies in a row, over tcpSilentWait at least, end a connection. A
	// bridge that lost its power closes nothing, and TCP alone takes minutes to give up.
	tcpSilentMax = 3
)

// tcpSilentWait is longer than a stall of a Wi-Fi network that recovers. Tests shorten it.
var tcpSilentWait = 3 * time.Second

// ErrUnreachable means that the Wi-Fi bridge did not take a connection. It can be off, still
// starting, or busy with another host, so a later try can work.
var ErrUnreachable = errors.New("the Wi-Fi bridge is not reachable")

// ErrBridgeKey means that the bridge took the connection and closed it at the first record. A
// host on USB that takes over in that moment looks the same, so a later try can work.
var ErrBridgeKey = errors.New("the Wi-Fi bridge does not accept the key: compare " + BridgeKeyEnv + " with the key of the bridge")

// ErrSessionLost means that the connection broke before the bridge gave its banner.
var ErrSessionLost = errors.New("the Wi-Fi bridge stopped answering during the start")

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
	lastDial time.Time     // the end of the last dial
	redial   time.Duration // the pause after it
	missed   int           // requests without a reply since the last record
	waiting  time.Time     // the first write since the last record, zero without one
	refused  bool          // the bridge ended a connection before its first record
	raw      []byte        // received bytes that do not fill a record yet
	plain    []byte
}

func openTCP(name string) (*netPort, error) {
	key, err := ParseBridgeKey(os.Getenv(BridgeKeyEnv))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", BridgeKeyEnv, err)
	}
	return dialTCP(strings.TrimPrefix(name, tcpScheme), key)
}

// CheckWiFi opens the Wi-Fi link of a bridge with this key once and asks for its banner.
func CheckWiFi(addr string, key []byte) error {
	p, err := dialTCP(addr, key)
	if err != nil {
		return err
	}
	b, err := attachWiFi(p)
	if err != nil {
		return err
	}
	return b.Close()
}

func dialTCP(addr string, key []byte) (*netPort, error) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, tcpPort)
	}
	p := &netPort{addr: addr, key: key, timeout: 100 * time.Millisecond}
	if err := p.dial(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	return p, nil
}

// openWiFi opens the Wi-Fi link. Advice about a serial port or a flash does not fit a
// connection that broke, so it gets an error of its own.
func openWiFi(name string) (*Bridge, error) {
	p, err := openTCP(name)
	if err != nil {
		return nil, err
	}
	return attachWiFi(p)
}

func attachWiFi(p *netPort) (*Bridge, error) {
	b, err := attach(p, 0)
	var fw *FirmwareError
	switch {
	case err == nil || errors.As(err, &fw):
		return b, err
	case p.refused:
		return nil, ErrBridgeKey
	case errors.Is(err, errSilent):
		return nil, ErrSessionLost
	}
	return nil, fmt.Errorf("%w: %w", ErrSessionLost, err)
}

func (p *netPort) dial() error {
	p.drop()
	err := p.connect()
	p.lastDial = time.Now()
	if err != nil {
		p.redial = min(max(2*p.redial, tcpRedialEvery), tcpRedialMax)
	} else {
		p.redial = tcpRedialEvery
	}
	return err
}

func (p *netPort) connect() error {
	conn, err := net.DialTimeout("tcp", p.addr, tcpDialWait)
	if err != nil {
		return err
	}
	conn.SetDeadline(time.Now().Add(tcpHelloWait))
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
	p.missed, p.waiting = 0, time.Time{}
}

// lose drops a connection that the bridge ended or damaged.
func (p *netPort) lose() {
	p.refused = p.rxCount == 0 && p.txCount > 0
	p.drop()
}

// replyMissed counts a request whose reply did not arrive by its deadline.
func (p *netPort) replyMissed() {
	p.missed++
	if p.missed >= tcpSilentMax && !p.waiting.IsZero() && time.Since(p.waiting) >= tcpSilentWait {
		p.drop()
	}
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
	p.missed, p.waiting, p.refused = 0, time.Time{}, false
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
			p.lose()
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
			p.lose()
		}
	}
	n := copy(b, p.plain)
	p.plain = p.plain[n:]
	return n, nil
}

func (p *netPort) Write(b []byte) (int, error) {
	if p.conn == nil {
		if time.Since(p.lastDial) < p.redial || p.dial() != nil {
			return len(b), nil
		}
	}
	if p.waiting.IsZero() {
		p.waiting = time.Now()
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

// A network link has no line settings. An error on the lines that reset the ESP32 tells the
// open that there is no hard reset.
func (p *netPort) SetMode(*serial.Mode) error { return nil }
func (p *netPort) Drain() error               { return nil }
func (p *netPort) ResetInputBuffer() error    { p.plain = nil; return nil }
func (p *netPort) ResetOutputBuffer() error   { return nil }
func (p *netPort) SetDTR(bool) error          { return errNoLines }
func (p *netPort) SetRTS(bool) error          { return errNoLines }
func (p *netPort) Break(time.Duration) error  { return nil }
func (p *netPort) GetModemStatusBits() (*serial.ModemStatusBits, error) {
	return &serial.ModemStatusBits{}, nil
}

var errNoLines = errors.New("a network link has no modem lines")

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
	if len(pass) > 64 || (len(pass) > 0 && len(pass) < 8) {
		return errors.New("the network password must have 8 to 64 bytes, or none for an open network")
	}
	if len(key) != BridgeKeyLen {
		return fmt.Errorf("the bridge key must have %d bytes", BridgeKeyLen)
	}
	p := append([]byte{1, byte(len(ssid))}, ssid...)
	p = append(append(p, byte(len(pass))), pass...)
	_, err := b.wifi(append(p, key...))
	return err
}

// OpenWiFiSetup opens the access point with the setup page of the bridge for some minutes. The
// bridge takes it over USB only.
func (b *Bridge) OpenWiFiSetup() error {
	_, err := b.wifi([]byte{2})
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
