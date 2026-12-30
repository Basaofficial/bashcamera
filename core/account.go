// Tuya račun: prijava i pozivi koje koristi i zvanični web plejer (protect-*.ismartlife.me).
//
// Protokol je preuzet iz go2rtc (pkg/tuya, MIT, © 2022 Alexey Khit).
package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Region struct{ Name, Host, Continent string }

var regions = []Region{
	{"eu-central", "protect-eu.ismartlife.me", "EU"},
	{"eu-east", "protect-we.ismartlife.me", "EU"},
	{"us-west", "protect-us.ismartlife.me", "AZ"},
	{"us-east", "protect-ue.ismartlife.me", "AZ"},
	{"india", "protect-in.ismartlife.me", "IN"},
	{"singapore", "protect-sg.ismartlife.me", "SG"},
}

func regionByName(name string) Region {
	for _, r := range regions {
		if r.Name == name {
			return r
		}
	}
	return regions[0]
}

// APIError je odgovor servera s success=false.
type APIError struct{ Path, Code, Msg string }

func (e *APIError) Error() string {
	if e.Msg == "" {
		return e.Code
	}
	return e.Msg
}

// errLogin znači da server ne prihvata korisničko ime ili lozinku: tu nema smisla pokušavati ponovo.
type errLogin struct{ err error }

func (e errLogin) Error() string { return e.err.Error() }
func (e errLogin) Unwrap() error { return e.err }

type Account struct {
	Region  Region
	User    string
	PassMD5 string

	http *http.Client
	base string

	mu      sync.Mutex
	mqttURL string
	since   time.Time // zadnja prijava
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func NewAccount(region, user, passMD5 string) *Account {
	r := regionByName(region)
	jar, _ := cookiejar.New(nil)
	base := "https://" + r.Host
	if t := os.Getenv("BASHCAM_API"); t != "" { // samo za testove
		base = t
	}
	return &Account{
		Region: r, User: strings.TrimSpace(user), PassMD5: passMD5, base: base,
		http: &http.Client{Timeout: 25 * time.Second, Jar: jar},
	}
}

func (a *Account) cookie(name string) string {
	u, _ := url.Parse(a.base)
	for _, c := range a.http.Jar.Cookies(u) {
		if c.Name == name {
			v, err := url.QueryUnescape(c.Value)
			if err != nil {
				return c.Value
			}
			return v
		}
	}
	return ""
}

func (a *Account) call(ctx context.Context, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", a.base+path, body)
	if err != nil {
		return err
	}
	h := req.Header
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Accept", "*/*")
	h.Set("Accept-Language", "en")
	h.Set("Origin", a.base)
	h.Set("Referer", a.base+"/login")
	h.Set("X-Requested-With", "XMLHttpRequest")
	if v := a.cookie("csrf-token"); v != "" {
		h.Set("csrf-token", v)
	}
	if v := a.cookie("s-sid"); v != "" {
		h.Set("s-sid", v)
	}
	res, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("server je odgovorio sa %d", res.StatusCode)
	}
	var env struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Msg     string          `json:"errorMsg"`
		Code    any             `json:"errorCode"`
	}
	if err = json.Unmarshal(data, &env); err != nil {
		return errors.New("server je poslao neočekivan odgovor")
	}
	if !env.Success {
		code := ""
		if env.Code != nil {
			code = fmt.Sprint(env.Code)
		}
		return &APIError{path, code, env.Msg}
	}
	if out != nil && len(env.Result) > 0 {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

func (a *Account) encrypt(pbKey string) (string, error) {
	block, _ := pem.Decode([]byte("-----BEGIN PUBLIC KEY-----\n" + pbKey + "\n-----END PUBLIC KEY-----"))
	if block == nil {
		return "", errors.New("neispravan ključ servera")
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return "", err
	}
	key, ok := pub.(*rsa.PublicKey)
	if !ok {
		return "", errors.New("neispravan ključ servera")
	}
	b, err := rsa.EncryptPKCS1v15(rand.Reader, key, []byte(a.PassMD5))
	return hex.EncodeToString(b), err
}

// refused razlikuje odbijenu prijavu od problema s mrežom.
func refused(err error) error {
	var api *APIError
	if errors.As(err, &api) {
		return errLogin{err}
	}
	return err
}

// Login se prijavi ako prijava ne važi. force traži novu prijavu.
func (a *Account) Login(ctx context.Context, force bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if age := time.Since(a.since); !a.since.IsZero() && (age < time.Minute || !force && age < 36*time.Hour) {
		return nil // i kad je tražena nova prijava: ne češće od jednom u minuti
	}
	var token struct {
		Token string `json:"token"`
		PbKey string `json:"pbKey"`
	}
	err := a.call(ctx, "/api/login/token", map[string]any{
		"countryCode": a.Region.Continent, "username": a.User, "isUid": false,
	}, &token)
	if err != nil {
		return refused(err)
	}
	pass, err := a.encrypt(token.PbKey)
	if err != nil {
		return err
	}
	req := map[string]any{
		"countryCode": a.Region.Continent, "passwd": pass, "token": token.Token,
		"ifencrypt": 1, "options": `{"group":1}`,
	}
	path := "/api/private/phone/login"
	if strings.Contains(a.User, "@") {
		path = "/api/private/email/login"
		req["email"] = a.User
	} else {
		req["mobile"] = a.User
	}
	var res struct {
		Domain struct {
			Host string `json:"mobileMqttsUrl"`
			Port int    `json:"mqttsPort"`
		} `json:"domain"`
	}
	if err = a.call(ctx, path, req, &res); err != nil {
		return refused(err)
	}
	a.mqttURL = fmt.Sprintf("ssl://%s:%d", res.Domain.Host, res.Domain.Port)
	if strings.HasPrefix(a.base, "http://") { // test
		a.mqttURL = strings.Replace(a.mqttURL, "ssl://", "tcp://", 1)
	}
	a.since = time.Now()
	return nil
}

// do poziva server, a ako prijava više ne važi, prijavi se jednom ponovo.
func (a *Account) do(ctx context.Context, path string, in, out any) error {
	if err := a.Login(ctx, false); err != nil {
		return err
	}
	a.mu.Lock()
	since := a.since
	a.mu.Unlock()
	err := a.call(ctx, path, in, out)
	var api *APIError
	if err != nil && errors.As(err, &api) && time.Since(since) > time.Minute {
		if e := a.Login(ctx, true); e != nil {
			return e
		}
		err = a.call(ctx, path, in, out)
	}
	return err
}

type CamInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type apiDevice struct {
	Category string `json:"category"`
	ID       string `json:"deviceId"`
	Name     string `json:"deviceName"`
	P2P      int    `json:"p2pType"`
}

// Cameras vraća sve kamere na računu, i one koje su podijeljene s njim.
func (a *Account) Cameras(ctx context.Context) ([]CamInfo, error) {
	var list []CamInfo
	seen := map[string]bool{}
	add := func(devs []apiDevice) {
		for _, d := range devs {
			if d.ID != "" && !seen[d.ID] && (d.Category == "sp" || d.Category == "dghsxj" || d.P2P > 0) {
				seen[d.ID] = true
				list = append(list, CamInfo{d.ID, d.Name})
			}
		}
	}
	var homes []struct {
		Gid int `json:"gid"`
	}
	err := a.do(ctx, "/api/new/common/homeList", nil, &homes)
	if err != nil {
		return nil, err
	}
	for _, h := range homes {
		var rooms []struct {
			Devices []apiDevice `json:"deviceList"`
		}
		if a.call(ctx, "/api/new/common/roomList", map[string]any{"homeId": strconv.Itoa(h.Gid)}, &rooms) == nil {
			for _, r := range rooms {
				add(r.Devices)
			}
		}
	}
	var shared struct {
		List []struct {
			Devices []apiDevice `json:"deviceInfoList"`
		} `json:"securityWebCShareInfoList"`
	}
	if a.call(ctx, "/api/new/playback/shareList", nil, &shared) == nil {
		for _, s := range shared.List {
			add(s.Devices)
		}
	}
	return list, nil
}

type ICEServer struct {
	Urls       string `json:"urls"`
	Username   string `json:"username,omitempty"`
	Credential string `json:"credential,omitempty"`
	TTL        int    `json:"ttl,omitempty"`
}

type Skill struct {
	WebRTC   int `json:"webrtc"`
	LowPower int `json:"lowPower"`
	Videos   []struct {
		StreamType int `json:"streamType"` // 2 = glavni, 4 = mali
		CodecType  int `json:"codecType"`  // 2 = H264, 4 = H265
		Width      int `json:"width"`
		Height     int `json:"height"`
	} `json:"videos"`
}

// Camera je ono što server kaže o jednoj kameri (/api/jarvis/config).
type Camera struct {
	ID       string
	To       string // kome se šalju poruke: kamera ili njena bazna stanica
	SubID    string
	MotoID   string
	Auth     string
	LocalKey string
	Protocol string
	PTZ      bool
	Ices     []ICEServer
	RawIces  json.RawMessage
	Skill    Skill
	loaded   time.Time
}

func (a *Account) Camera(ctx context.Context, id, trace string) (*Camera, error) {
	var r struct {
		Auth      string `json:"auth"`
		GatewayID string `json:"gatewayId"`
		NodeID    string `json:"nodeId"`
		Sub       bool   `json:"sub"`
		LocalKey  string `json:"localKey"`
		MotoID    string `json:"motoId"`
		Protocol  string `json:"protocolVersion"`
		PTZ       bool   `json:"supportsPtz"`
		WebRTC    bool   `json:"supportsWebrtc"`
		Skill     string `json:"skill"`
		P2P       struct {
			Ices json.RawMessage `json:"ices"`
		} `json:"p2pConfig"`
	}
	if err := a.do(ctx, "/api/jarvis/config", map[string]any{"devId": id, "clientTraceId": trace}, &r); err != nil {
		return nil, err
	}
	if r.MotoID == "" {
		return nil, errors.New("server nije dao podatke za kameru")
	}
	c := &Camera{
		ID: id, To: id, MotoID: r.MotoID, Auth: r.Auth, LocalKey: r.LocalKey,
		Protocol: r.Protocol, PTZ: r.PTZ, RawIces: r.P2P.Ices, loaded: time.Now(),
	}
	if c.Protocol == "" {
		c.Protocol = "2.2"
	}
	if r.Sub && r.GatewayID != "" && r.NodeID != "" {
		c.To, c.SubID = r.GatewayID, r.NodeID
	}
	_ = json.Unmarshal(r.P2P.Ices, &c.Ices)
	if r.Skill != "" {
		if err := json.Unmarshal([]byte(r.Skill), &c.Skill); err != nil {
			return nil, errors.New("kamera je poslala nepoznate podatke")
		}
	}
	return c, nil
}

// stream vraća vrstu streama za traženi kvalitet i da li je H265.
func (c *Camera) stream(q string) (typ int, hevc bool) {
	typ = 1
	best := 0
	for _, v := range c.Skill.Videos {
		px := v.Width * v.Height
		if best == 0 || (q == "hd" && px > best) || (q != "hd" && px < best) {
			best, typ, hevc = px, v.StreamType, v.CodecType == 4
		}
	}
	return
}

func (c *Camera) lowPower() bool { return c.Skill.LowPower > 0 }

// PTZ okreće kameru: UP, DOWN, LEFT, RIGHT, a prazno znači stani.
func (a *Account) PTZ(ctx context.Context, id, dir string) error {
	path, body := "/api/jarvis/ptz/start", map[string]any{"devId": id, "direction": dir}
	if dir == "" {
		path, body = "/api/jarvis/ptz/end", map[string]any{"devId": id}
	}
	if err := a.Login(ctx, false); err != nil {
		return err
	}
	return a.call(ctx, path, body, nil) // greška ovdje ne znači da prijava ne važi
}
