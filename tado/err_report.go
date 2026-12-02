package tado

import (
	"encoding/hex"
	"strings"
)

// ErrReport is a PUT d/<serial>/err of a node: the tags and the hex of each
// value, in the order they came.
type ErrReport struct {
	Device string // label of the node
	Path   string
	Body   string // "tag=hex" for each TLV, joined by a space
}

// TakeErrReports returns the reports received since the last call.
func (e *EmuState) TakeErrReports() []ErrReport {
	out := e.errReports
	e.errReports = nil
	return out
}

// noteErrReport records m when it is the PUT d/<serial>/err of src.
func (e *EmuState) noteErrReport(src []byte, m *CoAPMessage) {
	if m.Code != "0.03" || normalizeResource(m.Path) != "d/err" {
		return
	}
	var parts []string
	for _, t := range parseTLVList(m.Payload) {
		parts = append(parts, t.Tag+"="+hex.EncodeToString(t.Val))
	}
	e.errReports = append(e.errReports, ErrReport{Device: e.name(src), Path: m.Path, Body: strings.Join(parts, " ")})
}
