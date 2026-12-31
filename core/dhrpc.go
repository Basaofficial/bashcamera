// Prijava na Dahua uređaj istim putem kao njegova web stranica (RPC2).
//
// Šifra nikad ne ide mrežom, šalje se samo otisak s jednokratnim brojem. Prednost nad RTSP
// prijavom: uređaj ovdje kaže koliko je pokušaja ostalo i koliko dugo je nalog zaključan.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const agent = "Bash Camera"

var errNoRPC = errors.New("uređaj ne prima web prijavu")

// errWrong: uređaj je odbio korisnika ili šifru. Bez novog upisa nema ponavljanja, jer
// Dahua poslije nekoliko promašaja zaključa nalog.
type errWrong struct{ left int }

func (e errWrong) Error() string {
	s := "Korisnik ili šifra nisu tačni."
	if e.left > 0 {
		s += fmt.Sprintf(" Ostalo pokušaja: %d, onda kamera zaključa nalog.", e.left)
	}
	return s
}

type errLocked struct{ secs int }

func (e errLocked) Error() string {
	if e.secs <= 0 {
		return "Kamera je zaključala nalog zbog previše pogrešnih pokušaja. Probaj opet za pola sata."
	}
	return fmt.Sprintf("Kamera je zaključala nalog zbog previše pogrešnih pokušaja. Probaj opet za %d min.", (e.secs+59)/60)
}

type rpc struct {
	user, pass string
	http       *http.Client

	mu      sync.Mutex
	base    string
	session json.RawMessage
	id      int
	used    time.Time
	ptz     map[int]int64 // kanal (od 0) → objekat za okretanje
	refused error         // šifra je već jednom odbijena, ne troši nove pokušaje
}

type rpcReply struct {
	Result  json.RawMessage `json:"result"`
	Params  json.RawMessage `json:"params"`
	Session json.RawMessage `json:"session"`
	Error   *struct {
		Code    int64  `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func newRPC(host string, port int, user, pass string) *rpc {
	if port == 0 {
		port = 80
	}
	scheme := "http"
	if port == 443 {
		scheme = "https"
	}
	var suites []uint16 // stariji uređaji znaju samo stare šifre
	for _, c := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
		suites = append(suites, c.ID)
	}
	jar, _ := cookiejar.New(nil)
	return &rpc{
		user: user, pass: pass, base: scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port)), ptz: map[int]int64{},
		http: &http.Client{
			Jar: jar, Timeout: 6 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				TLSClientConfig:   &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10, CipherSuites: suites}, // certifikati kamera su samopotpisani
				DialContext:       (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
				DisableKeepAlives: true, // uređaji sami zatvaraju otvorene veze, pa bi sljedeći zahtjev na njoj propao
			},
		},
	}
}

func (r *rpc) call(ctx context.Context, path, method string, params any, object int64) (*rpcReply, error) {
	r.id++
	q := map[string]any{"method": method, "id": r.id, "params": params}
	if object != 0 {
		q["object"] = object
	}
	if r.session != nil {
		q["session"] = r.session
	}
	body, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, "POST", r.base+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", agent)
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		res, err := r.http.Do(req)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		if to, e := url.Parse(res.Header.Get("Location")); try == 0 && e == nil && to.Scheme == "https" && to.Hostname() == req.URL.Hostname() {
			r.base = "https://" + to.Host
			continue
		}
		var rep rpcReply
		if res.StatusCode != 200 || json.Unmarshal(bytes.TrimPrefix(b, []byte("\ufeff")), &rep) != nil {
			return nil, errNoRPC
		}
		r.used = time.Now()
		return &rep, nil
	}
}

func (p *rpcReply) refusal() error {
	if p.Error == nil {
		if string(p.Result) == "false" {
			return errors.New("uređaj je odbio zahtjev")
		}
		return nil
	}
	var left struct {
		Lock  int `json:"remainLockSecond"`
		Times int `json:"remainLoginTimes"`
	}
	_ = json.Unmarshal(p.Params, &left)
	msg := strings.ToLower(p.Error.Message)
	switch c := p.Error.Code; {
	case c == 268632081, strings.Contains(msg, "locked"):
		return errLocked{left.Lock}
	case c == 268632085, c == 268632080, strings.Contains(msg, "password not valid"), strings.Contains(msg, "user not valid"):
		return errWrong{left.Times}
	case c == 268632082, strings.Contains(msg, "blacklist"):
		return errors.New("Kamera blokira adresu ovog TV-a. Provjeri listu blokiranih adresa na kameri.")
	}
	return fmt.Errorf("uređaj je odbio zahtjev (%d %s)", p.Error.Code, p.Error.Message)
}

// login se zove s držanim r.mu ili dok r još niko drugi ne koristi.
func (r *rpc) login(ctx context.Context) error {
	if r.refused != nil {
		return r.refused
	}
	r.session, r.id = nil, 0
	clear(r.ptz)
	first, err := r.call(ctx, "/RPC2_Login", "global.login", map[string]any{"userName": r.user, "password": "", "clientType": "Web3.0"}, 0)
	if err != nil {
		return err
	}
	var c struct{ Realm, Random, Encryption string }
	_ = json.Unmarshal(first.Params, &c)
	if c.Realm == "" || c.Random == "" {
		if err = first.refusal(); err != nil {
			return err
		}
		return errNoRPC
	}
	if c.Encryption == "" {
		c.Encryption = "Default"
	}
	md := func(s string) string { return strings.ToUpper(md5hex(s)) }
	r.session = first.Session
	second, err := r.call(ctx, "/RPC2_Login", "global.login", map[string]any{
		"userName": r.user, "password": md(r.user + ":" + c.Random + ":" + md(r.user+":"+c.Realm+":"+r.pass)),
		"clientType": "Web3.0", "realm": c.Realm, "random": c.Random, "passwordType": "Default", "authorityType": c.Encryption,
	}, 0)
	if err == nil {
		err = second.refusal()
	}
	if err != nil {
		r.session = nil
		if errors.As(err, new(errWrong)) || errors.As(err, new(errLocked)) {
			r.refused = err
		}
		return err
	}
	if len(second.Session) > 0 && string(second.Session) != "null" {
		r.session = second.Session
	}
	return nil
}

func (r *rpc) logout() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = r.call(ctx, "/RPC2", "global.logout", nil, 0)
		r.session = nil
	}
}

// get pročita jedan podatak; out dobije polje params iz odgovora.
func (r *rpc) get(ctx context.Context, method string, params, out any) error {
	rep, err := r.call(ctx, "/RPC2", method, params, 0)
	if err != nil {
		return err
	}
	if err = rep.refusal(); err != nil {
		return err
	}
	return json.Unmarshal(rep.Params, out)
}

func (r *rpc) config(ctx context.Context, name string, table any) error {
	return r.get(ctx, "configManager.getConfig", map[string]any{"name": name}, &struct {
		Table any `json:"table"`
	}{table})
}

var turnCodes = map[string]string{
	"UP": "Up", "DOWN": "Down", "LEFT": "Left", "RIGHT": "Right",
	"LEFT_UP": "LeftUp", "RIGHT_UP": "RightUp", "LEFT_DOWN": "LeftDown", "RIGHT_DOWN": "RightDown",
}

// turn pokrene ili zaustavi okretanje. Prijava traje dok se koristi; poslije pauze se ponovi.
func (r *rpc) turn(ctx context.Context, ch int, dir string, start bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	method := "ptz.stop"
	if start {
		method = "ptz.start"
	}
	for try := 0; ; try++ {
		if r.session == nil || time.Since(r.used) > 45*time.Second {
			if err := r.login(ctx); err != nil {
				return err
			}
		}
		obj := r.ptz[ch]
		if obj == 0 {
			rep, err := r.call(ctx, "/RPC2", "ptz.factory.instance", map[string]any{"channel": ch}, 0)
			if err != nil {
				return err
			}
			if json.Unmarshal(rep.Result, &obj) != nil || obj == 0 {
				return errors.New("ova kamera se ne okreće")
			}
			r.ptz[ch] = obj
		}
		if dir == "" { // samo priprema, da prvi pritisak strelice ne kasni
			return nil
		}
		rep, err := r.call(ctx, "/RPC2", method, map[string]any{"code": turnCodes[dir], "arg1": 4, "arg2": 4, "arg3": 0, "arg4": 0}, obj)
		if err != nil {
			return err
		}
		if rep.Error != nil && (rep.Error.Code == 287637505 || rep.Error.Code == 287637504) && try == 0 { // sesija je istekla
			r.session = nil
			continue
		}
		return rep.refusal()
	}
}
