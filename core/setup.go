// Dodavanje kamere: pretraga mreže i prijava, na samom TV-u ili s telefona preko QR koda.
// Lozinka se šifruje već na telefonu (NaCl box), jer kućna mreža nema HTTPS.
package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/crypto/nacl/box"
)

//go:embed setup.html
var setupHTML string

//go:embed nacl.js
var naclJS string

type Setup struct {
	m   *Manager
	out *Out

	mu    sync.Mutex
	srv   *http.Server
	key   string
	pub   *[32]byte
	priv  *[32]byte
	tries int

	scan   *Scan
	cancel context.CancelFunc
	found  []byte // zadnja lista nađenih, spremna za telefon

	accMu sync.Mutex
	cams  []Cam // kamere kojima se upravo može pristupiti
}

func (s *Setup) Start(nets []netip.Prefix) {
	s.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	scan := &Scan{log: s.m.log}
	scan.out = func(list []Device, busy bool) {
		b, _ := json.Marshal(map[string]any{"cams": list, "busy": busy})
		s.mu.Lock()
		s.found = b
		s.mu.Unlock()
		s.out.Event("found", "cams", list, "busy", busy)
	}
	s.mu.Lock()
	s.scan, s.cancel = scan, cancel
	s.mu.Unlock()
	go scan.Run(ctx, nets)

	ip := "127.0.0.1"
	if len(nets) > 0 {
		ip = nets[0].Addr().String()
	}
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return
	}
	const abc = "abcdefghjkmnpqrstuvwxyz23456789"
	k := make([]byte, 6)
	_, _ = rand.Read(k)
	for i := range k {
		k[i] = abc[int(k[i])%len(abc)]
	}
	ln, err := net.Listen("tcp", ":8090")
	if err != nil {
		ln, err = net.Listen("tcp", ":0")
	}
	if err != nil {
		s.out.Event("setup", "url", "", "msg", err.Error())
		return
	}
	mux := http.NewServeMux()
	srv := &http.Server{Handler: mux, ReadTimeout: 20 * time.Second, WriteTimeout: 70 * time.Second}
	s.mu.Lock()
	s.srv, s.key, s.pub, s.priv, s.tries = srv, string(k), pub, priv, 0
	s.mu.Unlock()
	mux.HandleFunc("/", s.handle)
	go srv.Serve(ln)

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	url := "http://" + net.JoinHostPort(ip, port) + "/" + s.key
	var rows []string
	if q, err := qrcode.New(url, qrcode.Medium); err == nil {
		q.DisableBorder = true
		for _, r := range q.Bitmap() {
			var b strings.Builder
			for _, on := range r {
				if on {
					b.WriteByte('1')
				} else {
					b.WriteByte('0')
				}
			}
			rows = append(rows, b.String())
		}
	}
	s.out.Event("setup", "url", url, "qr", rows)
}

func (s *Setup) Stop() {
	s.mu.Lock()
	srv, cancel := s.srv, s.cancel
	s.srv, s.cancel = nil, nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

func (s *Setup) handle(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(r.URL.Path, "/")
	s.mu.Lock()
	key, pub, priv := s.key, s.pub, s.priv
	blocked := s.tries > 40
	if !strings.HasPrefix(path, key) {
		s.tries++
	}
	s.mu.Unlock()
	if blocked || !strings.HasPrefix(path, key) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch action := strings.TrimPrefix(strings.TrimPrefix(path, key), "/"); {
	case action == "" && r.Method == "GET":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		page := strings.Replace(setupHTML, "/*NACL*/", naclJS, 1)
		page = strings.Replace(page, "{{PUB}}", base64.StdEncoding.EncodeToString(pub[:]), 1)
		_, _ = w.Write([]byte(strings.ReplaceAll(page, "{{KEY}}", key)))
	case action == "found" && r.Method == "GET":
		s.mu.Lock()
		b := s.found
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(b)
	case action == "login" && r.Method == "POST":
		var in struct{ Pub, Nonce, Box []byte }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in) != nil || len(in.Pub) != 32 || len(in.Nonce) != 24 {
			http.Error(w, "neispravan zahtjev", 400)
			return
		}
		plain, ok := box.Open(nil, in.Box, (*[24]byte)(in.Nonce), (*[32]byte)(in.Pub), priv)
		var c struct{ Kind, Host, User, Pass string }
		if !ok || json.Unmarshal(plain, &c) != nil {
			http.Error(w, "neispravan zahtjev", 400)
			return
		}
		cams, err := s.Login(c.Kind, c.Host, c.User, c.Pass)
		reply(w, c.Kind, cams, err)
	case action == "pick" && r.Method == "POST":
		var in struct{ ID string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in) != nil {
			http.Error(w, "neispravan zahtjev", 400)
			return
		}
		reply(w, "", nil, s.Pick(in.ID))
	default:
		http.NotFound(w, r)
	}
}

func reply(w http.ResponseWriter, kind string, cams []CamInfo, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	m := map[string]any{"ok": err == nil, "cams": cams}
	if err != nil {
		m["msg"] = human(kind, err)
	}
	_ = json.NewEncoder(w).Encode(m)
}

// human prevodi česte greške u rečenicu koju korisnik razumije.
func human(kind string, err error) string {
	s := err.Error()
	if kind == kindDahua {
		if strings.HasSuffix(s, ".") { // već je napisana za korisnika
			return s
		}
		return "Kamera nije odgovorila kako treba (" + s + ")."
	}
	up := strings.ToUpper(s)
	var api *APIError
	if errors.As(err, &api) {
		up += " " + strings.ToUpper(api.Code)
	}
	var net net.Error
	switch {
	case strings.Contains(up, "PASSW"), strings.Contains(up, "USER_NOT"), strings.Contains(up, "NOT EXIST"), strings.Contains(up, "密码"):
		return "E-mail ili lozinka nisu tačni."
	case strings.Contains(up, "FREQUENT"), strings.Contains(up, "TOO MANY"), strings.Contains(up, "LIMIT"):
		return "Previše pokušaja. Sačekaj nekoliko minuta pa probaj ponovo."
	case errors.As(err, &net), strings.Contains(up, "NO SUCH HOST"), strings.Contains(up, "DIAL"):
		return "TV ne može do Tuya servera. Provjeri internet na TV-u."
	}
	return s
}

// Login se prijavi i vrati kamere koje se mogu izabrati.
func (s *Setup) Login(kind, host, user, pass string) ([]CamInfo, error) {
	s.accMu.Lock()
	defer s.accMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var cams []Cam
	var err error
	if kind == kindDahua {
		cams, err = s.dahua(ctx, host, user, pass)
	} else {
		cams, err = tuyaLogin(ctx, user, pass)
	}
	if err != nil {
		return nil, err
	}
	s.cams = cams
	list := make([]CamInfo, len(cams))
	for i, c := range cams {
		list[i] = CamInfo{ID: c.ID, Name: c.Name}
	}
	return list, nil
}

func (s *Setup) dahua(ctx context.Context, host, user, pass string) ([]Cam, error) {
	host, web, stream, err := parseHost(host)
	if err != nil {
		return nil, err
	}
	d := Device{IP: host}
	s.mu.Lock()
	scan := s.scan
	s.mu.Unlock()
	if scan != nil {
		d = scan.find(host)
	}
	if web != 0 {
		d.HTTP = web
	}
	cams, err := dahuaLogin(ctx, d, stream, user, pass, s.m.log)
	switch {
	case err != nil && d.Fresh:
		err = errors.New("Kamera javlja da još nema šifru. Prvo je podesi u aplikaciji DMSS ili ConfigTool.")
	case err != nil && d.Other:
		err = errors.New("Kamera ima adresu " + d.IP + ", a TV je u drugoj mreži i ne može do nje. Promijeni joj adresu u aplikaciji ConfigTool.")
	}
	return cams, err
}

// tuyaLogin proba srednju pa istočnu Evropu i vrati kamere s naloga.
func tuyaLogin(ctx context.Context, user, pass string) ([]Cam, error) {
	if strings.TrimSpace(user) == "" || pass == "" {
		return nil, errors.New("Upiši e-mail i lozinku.")
	}
	var first error
	for _, region := range []string{"eu-central", "eu-east"} {
		acc := NewAccount(region, user, md5hex(pass))
		err := acc.Login(ctx, true)
		if err == nil {
			list, err := acc.Cameras(ctx)
			if err != nil {
				return nil, err
			}
			if len(list) == 0 {
				return nil, errors.New("Na ovom računu nema nijedne kamere.")
			}
			var cams []Cam
			for _, c := range list {
				cams = append(cams, Cam{ID: c.ID, Kind: kindTuya, Name: c.Name, User: acc.User, Pass: acc.PassMD5, Region: acc.Region.Name})
			}
			return cams, nil
		}
		if first == nil {
			first = err
		}
		var bad errLogin
		if !errors.As(err, &bad) {
			break
		}
	}
	return nil, first
}

// Pick završi dodavanje: aplikacija dobije sve kamere s tog uređaja, a prikaže izabranu.
func (s *Setup) Pick(id string) error {
	s.accMu.Lock()
	defer s.accMu.Unlock()
	for _, c := range s.cams {
		if c.ID == id {
			s.out.Event("added", "cams", s.cams, "id", id)
			return nil
		}
	}
	return errors.New("Prijavi se ponovo.")
}
