package tado

import (
	"bytes"
	"encoding/hex"
	"slices"
	"strings"
	"time"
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

// errReportMark is the last err report taken from one node.
type errReportMark struct {
	raw []byte
	at  time.Time
}

// noteErrReport records m when it is the PUT d/<serial>/err of src to the
// coordinator. A CoAP retransmission, the same message again inside
// exchangeLifetime, gives no second report.
func (e *EmuState) noteErrReport(src []byte, m *CoAPMessage, f *Frame) {
	if m == nil || m.Code != "0.03" || normalizeResource(m.Path) != "d/err" || !e.addressedToSelf(m, f) {
		return
	}
	now := e.cfg.Now()
	key := hexEUI(src)
	if last, ok := e.errReportSeen[key]; ok && bytes.Equal(last.raw, m.Raw) && now.Sub(last.at) < exchangeLifetime {
		return
	}
	if e.errReportSeen == nil {
		e.errReportSeen = map[string]errReportMark{}
	}
	e.errReportSeen[key] = errReportMark{raw: slices.Clone(m.Raw), at: now}
	var parts []string
	for _, t := range parseTLVList(m.Payload) {
		parts = append(parts, t.Tag+"="+hex.EncodeToString(t.Val))
	}
	e.errReports = append(e.errReports, ErrReport{Device: e.name(src), Path: m.Path, Body: strings.Join(parts, " ")})
}
