package daemon

// cloud_login: the dashboard reads a tado cloud home through the daemon, because the
// cloud does not answer a page of another site. The user confirms the login on the
// website of tado, so freedo sees no password. The access token stays in memory until
// a read of the rooms ends, with or without a result, or until its login ends. The refresh
// token of the answer is dropped.
// All requests after the login are GET, and nothing contacts the cloud without a login.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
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

// cloudLogin is the one login that the daemon holds. mu is never held during a request to
// the cloud, so the login can end at any time, and its end stops the request.
type cloudLogin struct {
	mu  sync.Mutex
	now *cloudSession // nil without a login
}

// cloudSession is one login. The fields after end belong to the holder of cloudLogin.mu.
type cloudSession struct {
	ctx        context.Context // done when the login ends
	end        context.CancelFunc
	forget     *time.Timer
	deviceCode string
	token      string
	homes      []cloudHomeRef
	asking     bool          // a question to the cloud is open
	every      time.Duration // the shortest time between two questions
	asked      time.Time
}

// begin replaces the login by a new one that lives for d at most.
func (l *cloudLogin) begin(d time.Duration) *cloudSession {
	s := &cloudSession{}
	s.ctx, s.end = context.WithCancel(context.Background())
	l.mu.Lock()
	defer l.mu.Unlock()
	l.clear()
	l.now = s
	l.keep(s, d)
	return s
}

// clear drops the login and stops its request. The caller holds mu.
func (l *cloudLogin) clear() {
	if s := l.now; s != nil {
		s.end()
		s.forget.Stop()
		s.deviceCode, s.token, s.homes = "", "", nil
		l.now = nil
	}
}

// drop ends s, unless another login has replaced it.
func (l *cloudLogin) drop(s *cloudSession) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.now == s {
		l.clear()
	}
}

// keep sets how long s may live, and forgets it then also without a request. The caller holds mu.
func (l *cloudLogin) keep(s *cloudSession, d time.Duration) {
	if s.forget != nil {
		s.forget.Stop()
	}
	s.forget = time.AfterFunc(d, func() { l.drop(s) })
}

// during is ctx that also ends with the login.
func (s *cloudSession) during(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}

// cloudCall makes one request. It fills out from an answer with status 200 only, and refusal
// from the OAuth error code of any other.
func cloudCall(ctx context.Context, method, address, token string, form url.Values, out any) (status int, refusal string, err error) {
	ctx, cancel := context.WithTimeout(ctx, cloudTimeout)
	defer cancel()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return 0, "", err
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
		return 0, "", fmt.Errorf("the tado cloud does not answer: %w", err)
	}
	defer resp.Body.Close()
	answer := json.NewDecoder(io.LimitReader(resp.Body, cloudMaxBody))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if answer.Decode(&e) != nil {
			e.Error = "" // the status says enough
		}
		return resp.StatusCode, e.Error, nil
	}
	if answer.Decode(out) != nil {
		return resp.StatusCode, "", errors.New("the tado cloud sent an answer that freedo cannot read")
	}
	return resp.StatusCode, "", nil
}

// cloudReader reads the API of the cloud with the token of a login.
type cloudReader struct{ token string }

// get reads one path of the cloud. An optional path that the cloud refuses gives false.
func (c cloudReader) get(ctx context.Context, path string, optional bool, out any) (bool, error) {
	status, _, err := cloudCall(ctx, http.MethodGet, cloudAPIURL+"/"+path, c.token, nil, out)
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

// writeCloudErr answers a failed request. The reason is the end of the login when that stopped it.
func writeCloudErr(w http.ResponseWriter, s *cloudSession, err error) {
	if s.ctx.Err() != nil {
		writeInstallErr(w, errCloudNoLogin)
		return
	}
	writeErr(w, http.StatusBadGateway, err.Error())
}

// postCloudLogin starts a login and answers the link that the user opens.
func (d *daemon) postCloudLogin(w http.ResponseWriter, r *http.Request) {
	l := &d.cloudLogin
	s := l.begin(cloudTokenMax)
	ctx, cancel := s.during(r.Context())
	defer cancel()
	var a struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		Link       string `json:"verification_uri_complete"`
		ExpiresIn  int    `json:"expires_in"`
		Interval   int    `json:"interval"`
	}
	status, _, err := cloudCall(ctx, http.MethodPost, cloudAuthURL+"/device_authorize", "",
		url.Values{"client_id": {cloudClientID}, "scope": {"offline_access"}}, &a)
	if err == nil && (status != http.StatusOK || a.DeviceCode == "" || !strings.HasPrefix(a.Link, "https://")) {
		err = fmt.Errorf("the tado cloud refused the login: HTTP %d", status)
	}
	if err != nil {
		writeCloudErr(w, s, err)
		l.drop(s)
		return
	}
	expires := cloudLife(a.ExpiresIn)
	every := min(max(time.Duration(a.Interval), 1), 60) * time.Second
	l.mu.Lock()
	open := l.now == s
	if open {
		s.deviceCode, s.every, s.asked = a.DeviceCode, every, time.Now()
		l.keep(s, expires)
	}
	l.mu.Unlock()
	if !open {
		writeInstallErr(w, errCloudNoLogin)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"state": "pending", "url": a.Link, "code": a.UserCode,
		"interval_sec": int(every.Seconds()), "expires_sec": int(expires.Seconds()),
	})
}

// cloudLife is the time a code or a token of the cloud may live here.
func cloudLife(expiresIn int) time.Duration {
	return min(max(time.Duration(expiresIn)*time.Second, time.Minute), cloudTokenMax)
}

// getCloudLogin asks tado whether the user confirmed the login, and answers the homes then.
func (d *daemon) getCloudLogin(w http.ResponseWriter, r *http.Request) {
	l := &d.cloudLogin
	l.mu.Lock()
	s := l.now
	state, ask := "none", false
	homes := []cloudHomeRef{}
	switch {
	case s == nil || s.token == "" && s.deviceCode == "":
	case s.homes != nil:
		state, homes = "ready", s.homes
	case s.asking || s.token == "" && time.Since(s.asked) < s.every:
		state = "pending"
	default:
		ask, s.asking = true, true
	}
	l.mu.Unlock()
	if ask {
		var err error
		if state, homes, err = l.ask(r.Context(), s); err != nil {
			writeCloudErr(w, s, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": state, "homes": homes})
}

// ask asks the cloud for the token of s, and for the homes once there is one.
func (l *cloudLogin) ask(ctx context.Context, s *cloudSession) (string, []cloudHomeRef, error) {
	ctx, cancel := s.during(ctx)
	defer cancel()
	none := []cloudHomeRef{}
	l.mu.Lock()
	deviceCode, token := s.deviceCode, s.token
	s.asked = time.Now()
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		s.asking = false
		l.mu.Unlock()
	}()
	if token == "" {
		var a struct {
			Token     string `json:"access_token"`
			ExpiresIn int    `json:"expires_in"`
		}
		status, refusal, err := cloudCall(ctx, http.MethodPost, cloudAuthURL+"/token", "", url.Values{
			"client_id": {cloudClientID}, "device_code": {deviceCode},
			"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"},
		}, &a)
		switch {
		case err != nil:
			return "", nil, err
		case status == http.StatusOK && a.Token != "":
			token = a.Token
			if !l.confirm(s, token, cloudLife(a.ExpiresIn)) {
				return "none", none, nil
			}
		case refusal == "slow_down":
			l.mu.Lock()
			s.every += 5 * time.Second
			l.mu.Unlock()
			return "pending", none, nil
		case refusal == "authorization_pending":
			return "pending", none, nil
		case refusal == "expired_token" || refusal == "access_denied" || refusal == "invalid_grant":
			l.drop(s)
			return "expired", none, nil
		default:
			return "", nil, fmt.Errorf("the tado cloud refused the login: HTTP %d", status)
		}
	}
	var me struct {
		Homes []cloudHomeRef `json:"homes"`
	}
	if _, err := (cloudReader{token}).get(ctx, "me", false, &me); err != nil {
		return "", nil, err
	}
	homes := append(none, me.Homes...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.now != s {
		return "none", none, nil
	}
	s.homes = homes
	return "ready", homes, nil
}

// confirm gives s its token, unless s ended meanwhile.
func (l *cloudLogin) confirm(s *cloudSession, token string, life time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.now != s {
		return false
	}
	s.token, s.deviceCode = token, ""
	l.keep(s, life)
	return true
}

func (d *daemon) deleteCloudLogin(w http.ResponseWriter, _ *http.Request) {
	d.cloudLogin.mu.Lock()
	defer d.cloudLogin.mu.Unlock()
	d.cloudLogin.clear()
	writeJSON(w, http.StatusOK, map[string]any{"state": "none"})
}

// postCloudRead reads the rooms of one home and answers the snapshot that the two import
// routes take. The login ends with it, also when the read fails.
func (d *daemon) postCloudRead(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Home int64 `json:"home"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	l := &d.cloudLogin
	l.mu.Lock()
	s := l.now
	if s == nil || s.token == "" {
		l.mu.Unlock()
		writeInstallErr(w, errCloudNoLogin)
		return
	}
	if !slices.ContainsFunc(s.homes, func(h cloudHomeRef) bool { return h.ID == b.Home }) {
		l.mu.Unlock()
		writeErr(w, http.StatusBadRequest, "home is not a home of this tado account")
		return
	}
	// The read takes the token out of the login, so no second read can use it.
	c := cloudReader{s.token}
	s.token, s.homes = "", nil
	l.mu.Unlock()
	defer l.drop(s)
	ctx, cancel := s.during(r.Context())
	defer cancel()
	snapshot, err := c.snapshot(ctx, b.Home)
	if err != nil {
		writeCloudErr(w, s, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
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
func (c cloudReader) snapshot(ctx context.Context, home int64) (cloudSnapshot, error) {
	root := "homes/" + strconv.FormatInt(home, 10)
	s := cloudSnapshot{Zones: []cloudZone{}}
	var info struct {
		Timezone string `json:"dateTimeZone"`
	}
	if _, err := c.get(ctx, root, false, &info); err != nil {
		return s, err
	}
	s.Timezone = info.Timezone
	var rooms []cloudRoom
	if _, err := c.get(ctx, root+"/zones", false, &rooms); err != nil {
		return s, err
	}
	for _, room := range rooms {
		if room.Type != "HEATING" && room.Type != "HOT_WATER" {
			continue
		}
		z, err := c.room(ctx, root+"/zones/"+strconv.Itoa(room.ID), room)
		if err != nil {
			return s, err
		}
		s.Zones = append(s.Zones, z)
	}
	return s, nil
}

func (c cloudReader) room(ctx context.Context, path string, room cloudRoom) (cloudZone, error) {
	z := cloudZone{ID: room.ID, Name: room.Name, Type: room.Type, Blocks: []cloudZoneProgram{}}
	var table struct {
		ID int `json:"id"`
	}
	ok, err := c.get(ctx, path+"/schedule/activeTimetable", true, &table)
	if err != nil {
		return z, err
	}
	var blocks []cloudBlockAnswer
	if ok {
		if _, err := c.get(ctx, path+"/schedule/timetables/"+strconv.Itoa(table.ID)+"/blocks", true, &blocks); err != nil {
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
	if _, err := c.get(ctx, path+"/earlyStart", true, &early); err != nil {
		return z, err
	}
	z.EarlyStart = early.Enabled
	var overlay struct {
		End struct {
			Type     string `json:"type"`
			Duration int    `json:"durationInSeconds"`
		} `json:"terminationCondition"`
	}
	if _, err := c.get(ctx, path+"/defaultOverlay", true, &overlay); err != nil {
		return z, err
	}
	switch overlay.End.Type {
	case "MANUAL", "TADO_MODE":
		z.DeviceOverlayEnd = &cloudOverlayEnd{Type: overlay.End.Type}
	case "TIMER":
		z.DeviceOverlayEnd = &cloudOverlayEnd{Type: "TIMER", DurationSec: overlay.End.Duration}
	}
	var away *cloudAway
	if _, err := c.get(ctx, path+"/schedule/awayConfiguration", true, &away); err != nil {
		return z, err
	}
	// With the automatic adjustment the cloud picks the away temperature itself.
	if away != nil && !away.AutoAdjust {
		z.AwayTemperatureC = away.Setting.celsius()
	}
	return z, nil
}
