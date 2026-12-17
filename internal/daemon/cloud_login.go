package daemon

// cloud_login: the dashboard reads a tado cloud home through the daemon, because the
// cloud does not answer a page of another site. The user confirms the login on the
// website of tado, so freedo sees no password. The access token stays in memory until
// the rooms are read or its login ends, and the refresh token of the answer is dropped.
// All requests after the login are GET, and nothing contacts the cloud without a login.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The public client id that tado documents for the device login of other programs.
const cloudClientID = "1bb50063-6b0c-4d11-bd99-387f4a91cc46"

// The hosts of the cloud. Tests replace them.
var (
	cloudAuthURL = "https://login.tado.com/oauth2"
	cloudAPIURL  = "https://my.tado.com/api/v2"
)

const (
	cloudTimeout  = 20 * time.Second
	cloudMaxBody  = 4 << 20
	cloudTokenMax = 10 * time.Minute
)

var (
	errCloudRateLimit = errors.New("tado allows no more requests of this account today: try again tomorrow")
	errCloudNoLogin   = &conflictError{msg: "no tado login is open: start the login again"}
)

type cloudHomeRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// cloudLogin is the one login that the daemon holds.
type cloudLogin struct {
	mu         sync.Mutex
	deviceCode string
	token      string
	homes      []cloudHomeRef
	every      time.Duration // the shortest time between two questions
	asked      time.Time
	ends       time.Time
	forget     *time.Timer
}

// clear drops the login. The caller holds mu.
func (l *cloudLogin) clear() {
	if l.forget != nil {
		l.forget.Stop()
	}
	l.deviceCode, l.token, l.homes, l.forget = "", "", nil, nil
}

// keep sets how long the login may live, and forgets it then also without a request.
func (l *cloudLogin) keep(d time.Duration) {
	if l.forget != nil {
		l.forget.Stop()
	}
	l.ends = time.Now().Add(d)
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.forget == t {
			l.clear()
		}
	})
	l.forget = t
}

func cloudCall(ctx context.Context, method, address, token string, form url.Values, out any) (status int, err error) {
	ctx, cancel := context.WithTimeout(ctx, cloudTimeout)
	defer cancel()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return 0, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // without the address, which holds the home id
		}
		return 0, fmt.Errorf("the tado cloud does not answer: %w", err)
	}
	defer resp.Body.Close()
	err = json.NewDecoder(io.LimitReader(resp.Body, cloudMaxBody)).Decode(out)
	if resp.StatusCode == http.StatusOK && err != nil {
		return resp.StatusCode, errors.New("the tado cloud sent an answer that freedo cannot read")
	}
	return resp.StatusCode, nil
}

// get reads one path of the cloud. An optional path that the cloud refuses gives false.
func (l *cloudLogin) get(ctx context.Context, path string, optional bool, out any) (bool, error) {
	status, err := cloudCall(ctx, http.MethodGet, cloudAPIURL+"/"+path, l.token, nil, out)
	switch {
	case err != nil:
		return false, err
	case status == http.StatusOK:
		return true, nil
	case status == http.StatusTooManyRequests:
		return false, errCloudRateLimit
	case optional && status >= 400 && status < 500 && status != http.StatusUnauthorized:
		return false, nil
	}
	return false, fmt.Errorf("the tado cloud answered with HTTP %d", status)
}

// postCloudLogin starts a login and answers the link that the user opens.
func (d *daemon) postCloudLogin(w http.ResponseWriter, r *http.Request) {
	l := &d.cloudLogin
	l.mu.Lock()
	defer l.mu.Unlock()
	l.clear()
	var a struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		Link       string `json:"verification_uri_complete"`
		ExpiresIn  int    `json:"expires_in"`
		Interval   int    `json:"interval"`
	}
	status, err := cloudCall(r.Context(), http.MethodPost, cloudAuthURL+"/device_authorize", "",
		url.Values{"client_id": {cloudClientID}, "scope": {"offline_access"}}, &a)
	if err == nil && (status != http.StatusOK || a.DeviceCode == "" || !strings.HasPrefix(a.Link, "https://")) {
		err = fmt.Errorf("the tado cloud refused the login: HTTP %d", status)
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	expires := min(max(time.Duration(a.ExpiresIn)*time.Second, time.Minute), cloudTokenMax)
	l.deviceCode, l.every, l.asked = a.DeviceCode, min(max(time.Duration(a.Interval), 1), 60)*time.Second, time.Now()
	l.keep(expires)
	writeJSON(w, http.StatusCreated, map[string]any{
		"state": "pending", "url": a.Link, "code": a.UserCode,
		"interval_sec": int(l.every.Seconds()), "expires_sec": int(expires.Seconds()),
	})
}

// getCloudLogin asks tado whether the user confirmed the login, and answers the homes then.
func (d *daemon) getCloudLogin(w http.ResponseWriter, r *http.Request) {
	l := &d.cloudLogin
	l.mu.Lock()
	defer l.mu.Unlock()
	state, err := l.check(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	homes := l.homes
	if homes == nil {
		homes = []cloudHomeRef{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": state, "homes": homes})
}

// check answers none, pending, expired or ready.
func (l *cloudLogin) check(ctx context.Context) (string, error) {
	if l.token == "" {
		if l.deviceCode == "" {
			return "none", nil
		}
		if time.Since(l.asked) < l.every {
			return "pending", nil
		}
		l.asked = time.Now()
		var a struct {
			Token     string `json:"access_token"`
			ExpiresIn int    `json:"expires_in"`
			Error     string `json:"error"`
		}
		status, err := cloudCall(ctx, http.MethodPost, cloudAuthURL+"/token", "", url.Values{
			"client_id": {cloudClientID}, "device_code": {l.deviceCode},
			"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"},
		}, &a)
		switch {
		case err != nil:
			return "", err
		case status == http.StatusOK && a.Token != "":
			l.token, l.deviceCode = a.Token, ""
			l.keep(min(max(time.Duration(a.ExpiresIn)*time.Second, time.Minute), cloudTokenMax))
		case a.Error == "slow_down":
			l.every += 5 * time.Second
			return "pending", nil
		case a.Error == "authorization_pending":
			return "pending", nil
		case a.Error == "expired_token" || a.Error == "access_denied" || a.Error == "invalid_grant":
			l.clear()
			return "expired", nil
		default:
			return "", fmt.Errorf("the tado cloud refused the login: HTTP %d", status)
		}
	}
	if l.homes == nil {
		var me struct {
			Homes []cloudHomeRef `json:"homes"`
		}
		if _, err := l.get(ctx, "me", false, &me); err != nil {
			return "", err
		}
		l.homes = append([]cloudHomeRef{}, me.Homes...)
	}
	return "ready", nil
}

func (d *daemon) deleteCloudLogin(w http.ResponseWriter, _ *http.Request) {
	d.cloudLogin.mu.Lock()
	defer d.cloudLogin.mu.Unlock()
	d.cloudLogin.clear()
	writeJSON(w, http.StatusOK, map[string]any{"state": "none"})
}

// postCloudRead reads the rooms of one home and answers the snapshot that the two import
// routes take. The login ends with it.
func (d *daemon) postCloudRead(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Home int64 `json:"home"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	l := &d.cloudLogin
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.token == "" {
		writeInstallErr(w, errCloudNoLogin)
		return
	}
	known := false
	for _, h := range l.homes {
		known = known || h.ID == b.Home
	}
	if !known {
		writeErr(w, http.StatusBadRequest, "home is not a home of this tado account")
		return
	}
	s, err := l.snapshot(r.Context(), b.Home)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	l.clear()
	writeJSON(w, http.StatusOK, s)
}

// The answers of the cloud, with the fields that freedo can use.
type (
	cloudSetting struct {
		Power       string `json:"power"`
		Temperature *struct {
			Celsius *float64 `json:"celsius"`
		} `json:"temperature"`
	}
	cloudRoom struct {
		ID         int    `json:"id"`
		Name       string `json:"name"`
		Type       string `json:"type"`
		OpenWindow *struct {
			Supported *bool `json:"supported"`
			Enabled   *bool `json:"enabled"`
			Timeout   int   `json:"timeoutInSeconds"`
		} `json:"openWindowDetection"`
	}
	cloudBlockAnswer struct {
		DayType string       `json:"dayType"`
		Start   string       `json:"start"`
		Setting cloudSetting `json:"setting"`
	}
	cloudAway struct {
		AutoAdjust bool         `json:"autoAdjust"`
		Setting    cloudSetting `json:"setting"`
	}
)

// celsius is the temperature of a setting, nil when it is off or has none.
func (s cloudSetting) celsius() *float64 {
	if s.Power != "ON" || s.Temperature == nil {
		return nil
	}
	return s.Temperature.Celsius
}

// snapshot reads the rooms, about five requests each. A setting that the cloud does not
// state stays out, and freedo keeps its own.
func (l *cloudLogin) snapshot(ctx context.Context, home int64) (cloudSnapshot, error) {
	root := "homes/" + strconv.FormatInt(home, 10)
	s := cloudSnapshot{Zones: []cloudZone{}}
	var info struct {
		Timezone string `json:"dateTimeZone"`
	}
	if _, err := l.get(ctx, root, false, &info); err != nil {
		return s, err
	}
	s.Timezone = info.Timezone
	var rooms []cloudRoom
	if _, err := l.get(ctx, root+"/zones", false, &rooms); err != nil {
		return s, err
	}
	for _, room := range rooms {
		if room.Type != "HEATING" && room.Type != "HOT_WATER" {
			continue
		}
		z, err := l.room(ctx, root+"/zones/"+strconv.Itoa(room.ID), room)
		if err != nil {
			return s, err
		}
		s.Zones = append(s.Zones, z)
	}
	return s, nil
}

func (l *cloudLogin) room(ctx context.Context, path string, room cloudRoom) (cloudZone, error) {
	z := cloudZone{ID: room.ID, Name: room.Name, Type: room.Type, Blocks: []cloudZoneProgram{}}
	var table struct {
		ID int `json:"id"`
	}
	ok, err := l.get(ctx, path+"/schedule/activeTimetable", true, &table)
	if err != nil {
		return z, err
	}
	var blocks []cloudBlockAnswer
	if ok {
		if _, err := l.get(ctx, path+"/schedule/timetables/"+strconv.Itoa(table.ID)+"/blocks", true, &blocks); err != nil {
			return z, err
		}
	}
	for _, b := range blocks {
		t := b.Setting.celsius()
		if t == nil && b.Setting.Power == "ON" {
			// Hot water without a temperature control has no value to take over.
			z.Blocks = []cloudZoneProgram{}
			break
		}
		z.Blocks = append(z.Blocks, cloudZoneProgram{DayType: b.DayType, Start: b.Start, TemperatureC: t})
	}
	if room.Type != "HEATING" {
		return z, nil
	}
	if o := room.OpenWindow; o != nil && o.Enabled != nil && (o.Supported == nil || *o.Supported) {
		z.OpenWindow = &cloudOpenWindow{Enabled: *o.Enabled, DurationSec: o.Timeout}
	}
	var early struct {
		Enabled *bool `json:"enabled"`
	}
	if _, err := l.get(ctx, path+"/earlyStart", true, &early); err != nil {
		return z, err
	}
	z.EarlyStart = early.Enabled
	var overlay struct {
		End struct {
			Type     string `json:"type"`
			Duration int    `json:"durationInSeconds"`
		} `json:"terminationCondition"`
	}
	if _, err := l.get(ctx, path+"/defaultOverlay", true, &overlay); err != nil {
		return z, err
	}
	switch overlay.End.Type {
	case "MANUAL", "TADO_MODE":
		z.DeviceOverlayEnd = &cloudOverlayEnd{Type: overlay.End.Type}
	case "TIMER":
		z.DeviceOverlayEnd = &cloudOverlayEnd{Type: "TIMER", DurationSec: overlay.End.Duration}
	}
	var away *cloudAway
	if _, err := l.get(ctx, path+"/schedule/awayConfiguration", true, &away); err != nil {
		return z, err
	}
	// With the automatic adjustment the cloud picks the away temperature itself.
	if away != nil && !away.AutoAdjust {
		z.AwayTemperatureC = away.Setting.celsius()
	}
	return z, nil
}
