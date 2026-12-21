//go:build linux || darwin || freebsd || openbsd

package cc1101

import (
	"fmt"

	"go.bug.st/serial"
	"golang.org/x/sys/unix"
)

// modemLines sets DTR and RTS of a serial port in one step, which the serial library cannot.
type modemLines struct{ fd int }

func openModemLines(portName string) (modemLines, error) {
	fd, err := unix.Open(portName, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return modemLines{}, fmt.Errorf("open %s: %w", portName, err)
	}
	return modemLines{fd}, nil
}

func (m modemLines) Set(_ serial.Port, dtr, rts bool) error {
	v, err := unix.IoctlGetInt(m.fd, unix.TIOCMGET)
	if err != nil {
		return err
	}
	v &^= unix.TIOCM_DTR | unix.TIOCM_RTS
	if dtr {
		v |= unix.TIOCM_DTR
	}
	if rts {
		v |= unix.TIOCM_RTS
	}
	return unix.IoctlSetPointerInt(m.fd, unix.TIOCMSET, v)
}

func (m modemLines) Close() error { return unix.Close(m.fd) }
