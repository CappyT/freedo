//go:build !linux && !darwin && !freebsd && !openbsd

package cc1101

import "go.bug.st/serial"

// modemLines sets DTR and RTS one after the other, where no call for both is known.
type modemLines struct{}

func openModemLines(string) (modemLines, error) { return modemLines{}, nil }

func (modemLines) Set(p serial.Port, dtr, rts bool) error {
	if err := p.SetDTR(dtr); err != nil {
		return err
	}
	return p.SetRTS(rts)
}

func (modemLines) Close() error { return nil }
