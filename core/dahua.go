// Dahua kamera ili snimač na kućnoj mreži: prijava, slika preko RTSP-a i okretanje.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/rtsp"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/pion/rtp"
)

const (
	subMain  = 0
	subSmall = 1
)

var (
	errAway     = errors.New("Kamera se ne javlja.")
	errRTSP     = errors.New("Kamera ne prima RTSP. Uključi RTSP u mrežnim podešavanjima kamere (Network, Port).")
	errChannel  = errors.New("Na tom kanalu nema kamere.")
	errViewers  = errors.New("Kamera ima previše gledalaca.")
	errCodec    = errors.New("Kamera šalje format koji TV ne prikazuje. Postavi joj H.264 ili H.265.")
	errNoAnswer = errors.New("Kamera je prihvatila šifru, ali ne šalje sliku.")
)

// ---------- jedna RTSP veza ----------

type feed struct {
	c     *rtsp.Conn
	media *core.Media
	codec *core.Codec
	code  atomic.Int32
}

func (f *feed) hevc() bool { return f.codec.Name == core.CodecH265 }

// openFeed se prijavi i pročita šta kamera nudi, ali još ne pokreće sliku.
func openFeed(cam *Cam, sub int) (*feed, error) {
	f := &feed{c: rtsp.NewClient(cam.address(sub))}
	f.c.UserAgent = agent
	f.c.Media = core.KindVideo
	f.c.Listen(func(msg any) {
		if r, ok := msg.(*tcp.Response); ok {
			f.code.Store(int32(r.StatusCode))
		}
	})
	if err := f.c.Dial(); err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil, errRTSP
		}
		return nil, fmt.Errorf("%w (%v)", errAway, brief(err))
	}
	if err := f.c.Describe(); err != nil {
		_ = f.c.Close()
		return nil, f.why(err)
	}
	for _, m := range f.c.Medias {
		for _, k := range m.Codecs {
			if m.Kind == core.KindVideo && (k.Name == core.CodecH264 || k.Name == core.CodecH265) {
				f.media, f.codec = m, k
				return f, nil
			}
		}
	}
	_ = f.c.Close()
	return nil, errCodec
}

func (f *feed) why(err error) error {
	switch f.code.Load() {
	case 401:
		return errWrong{}
	case 400, 404, 406, 454, 459:
		return errChannel
	case 453, 503:
		return errViewers
	}
	return brief(err)
}

// brief skrati mrežnu grešku na ono bitno, bez adresa.
func brief(err error) error {
	var op *net.OpError
	if errors.As(err, &op) {
		if op.Timeout() {
			return errors.New("isteklo vrijeme")
		}
		return op.Err
	}
	return err
}

// size čita dimenzije iz opisa toka, prije prve slike.
func (f *feed) size() (int, int) {
	if f.hevc() {
		if _, sps, _ := h265.GetParameterSet(f.codec.FmtpLine); len(sps) > 3 {
			if s := h265.DecodeSPS(sps); s != nil {
				w, h := s.Size()
				return int(w), int(h)
			}
		}
	} else if sps, _ := h264.GetParameterSet(f.codec.FmtpLine); len(sps) > 3 {
		if s := h264.DecodeSPS(sps); s != nil {
			w, h := s.Size()
			return int(w), int(h)
		}
	}
	return 0, 0
}

// ---------- prijava ----------

// dahuaLogin provjeri šifru i vrati sve kanale uređaja. Pogrešna šifra se šalje samo jednom.
func dahuaLogin(ctx context.Context, d Device, rtspPort int, user, pass string, log func(string, ...any)) ([]Cam, error) {
	user = strings.TrimSpace(user)
	if user == "" || pass == "" {
		return nil, errors.New("Upiši korisnika i šifru.")
	}
	if d.Serial == "" { // adresa je upisana rukom: neka se uređaj sam predstavi
		if k, ok := introduce(ctx, d.IP); ok {
			k.HTTP = cmp.Or(d.HTTP, k.HTTP)
			d = k
		}
	}
	base := Cam{Kind: kindDahua, User: user, Pass: pass, Host: d.IP, HTTP: cmp.Or(d.HTTP, 80), RTSP: rtspPort,
		Serial: d.Serial, Model: d.Model, Name: cmp.Or(d.Name, "Dahua kamera")}
	names, off, count := map[int]string{}, map[int]bool{}, d.Channels

	web := newRPC(d.IP, base.HTTP, user, pass)
	defer web.logout()
	inside := false
	switch err := web.login(ctx); {
	case err == nil:
		inside = true
		short, stop := context.WithTimeout(ctx, 12*time.Second)
		count = max(count, web.describe(short, &base, names, off))
		stop()
	case errors.As(err, new(errWrong)), errors.As(err, new(errLocked)):
		return nil, err
	default:
		log("web prijava na %s ne radi: %v", d.IP, brief(unwrapURL(err)))
	}

	var cams []Cam
	for ch := 1; ch <= max(count, 1); ch++ {
		if off[ch] && ch > d.Local && len(off) < count {
			continue
		}
		c := base
		c.Ch = ch
		c.ID = c.Serial
		if c.ID == "" {
			c.ID = c.Host
		}
		c.ID += "#" + strconv.Itoa(ch)
		if n := names[ch]; n != "" && !dullName(n) {
			c.Name = n
		} else if count > 1 {
			c.Name = fmt.Sprintf("%s, kanal %d", base.Name, ch)
		}
		cams = append(cams, c)
	}
	if inside {
		short, stop := context.WithTimeout(ctx, 6*time.Second)
		for i := range cams {
			if short.Err() == nil {
				cams[i].PTZ = web.turns(short, cams[i].Ch-1)
			}
		}
		stop()
	}
	// RTSP je put kojim ide slika, pa se provjerava i kad je web prijava prošla.
	f, err := openFeed(&cams[0], subSmall)
	if noSmall(err) {
		f, err = openFeed(&cams[0], subMain)
	}
	if err == nil {
		_ = f.c.Close()
		return cams, nil
	}
	if errors.As(err, new(errWrong)) && inside {
		return nil, errors.New("Šifra je tačna, ali ovaj korisnik nema dozvolu za gledanje slike.")
	}
	switch {
	case inside && len(cams) > 1 && !errors.Is(err, errRTSP) && !errors.Is(err, errAway):
		return cams, nil // na snimaču prvi kanal smije biti prazan
	case !inside && errors.Is(err, errAway):
		return nil, fmt.Errorf("Na adresi %s se ne javlja nijedna kamera. Provjeri adresu i da li je TV na istoj mreži.", d.IP)
	case !inside && errors.Is(err, errRTSP):
		return nil, fmt.Errorf("Uređaj na adresi %s nije Dahua kamera, ili joj je isključen RTSP.", d.IP)
	}
	return nil, err
}

// introduce pita jedan uređaj ko je; ne traži prijavu.
func introduce(ctx context.Context, host string) (d Device, ok bool) {
	var c net.Conn
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "udp4", net.JoinHostPort(host, strconv.Itoa(dhPort)))
	if err != nil {
		return d, false
	}
	defer c.Close()
	b := make([]byte, 64<<10)
	for range 3 {
		_, _ = c.Write(dhProbe())
		_ = c.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
		if n, err := c.Read(b); err == nil {
			if d, ok = dhParse(b[:n], c.RemoteAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()); ok {
				return d, true
			}
		}
	}
	return d, false
}

// noSmall: kamera je tu i šifra je dobra, ali mala slika je isključena ili u čudnom formatu.
func noSmall(err error) bool { return errors.Is(err, errCodec) || errors.Is(err, errChannel) }

func unwrapURL(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

// describe popuni podatke o uređaju i vrati broj kanala. Šta uređaj ne kaže, preskače se.
func (r *rpc) describe(ctx context.Context, c *Cam, names map[int]string, off map[int]bool) int {
	var typ struct{ Type string }
	if r.get(ctx, "magicBox.getDeviceType", nil, &typ) == nil && typ.Type != "" && c.Model == "" {
		c.Model = typ.Type
		c.Name = deviceName("", c.Model, "")
	}
	var sn struct{ SN string }
	if c.Serial == "" && r.get(ctx, "magicBox.getSerialNo", nil, &sn) == nil {
		c.Serial = sn.SN
	}
	var port struct{ Port int }
	if c.RTSP == 0 && r.config(ctx, "RTSP", &port) == nil && port.Port > 0 && port.Port < 65536 {
		c.RTSP = port.Port
	}
	var titles []struct{ Name string }
	_ = r.config(ctx, "ChannelTitle", &titles)
	for i, t := range titles {
		names[i+1] = strings.TrimSpace(strings.SplitN(t.Name, "|", 2)[0])
	}
	count := len(titles)

	// Snimač: koja su mjesta prazna.
	var remote map[string]struct{ Enable *bool }
	if r.config(ctx, "RemoteDevice", &remote) == nil {
		for k, v := range remote {
			if i := strings.LastIndexByte(k, '_'); i > 0 && v.Enable != nil && !*v.Enable {
				if n, err := strconv.Atoi(k[i+1:]); err == nil {
					off[n+1] = true
				}
			}
		}
	}
	return count
}

// turns kaže da li se kamera na kanalu (od 0) okreće.
func (r *rpc) turns(ctx context.Context, ch int) bool {
	var p struct {
		Caps struct{ Pan, Tile, Tilt bool }
	}
	return r.get(ctx, "ptz.getCurrentProtocolCaps", map[string]any{"channel": ch}, &p) == nil && (p.Caps.Pan || p.Caps.Tile || p.Caps.Tilt)
}

// ---------- prikaz ----------

// Odbijena šifra se ponovi najviše dva puta, s razmakom: kamera koja se tek diže zna odbiti i
// tačnu šifru, a pet promašaja zaredom zaključava nalog.
var denyWait = []time.Duration{20 * time.Second, 5 * time.Minute}

func init() {
	if os.Getenv("BASHCAM_HURRY") != "" { // samo za testove
		denyWait = []time.Duration{2 * time.Second, 4 * time.Second}
	}
}

// watch drži sliku s Dahua kamere stalno živom.
func (m *Manager) watch(ctx context.Context, done chan struct{}, cam *Cam, q string) {
	defer close(done)
	sub := subSmall
	if q == "hd" {
		sub = subMain
	}
	m.out.Event("cam", "ptz", cam.PTZ, "battery", false)
	m.log("%s %s, kanal %d", cam.Model, cam.Host, cam.Ch)
	fails, denied := 0, 0
	for ctx.Err() == nil {
		if fails == 0 {
			m.state("login", "")
		}
		t0 := time.Now()
		life, err := m.stream(ctx, cam, sub, func(hevc bool) {
			fails, denied = 0, 0
			w, h := m.seen()
			m.log("slika za %.1f s, %dx%d, h265=%v", time.Since(t0).Seconds(), w, h, hevc)
			m.state("live", "")
			if sub == subSmall && cam.Ratio == 0 { // tek sad, kad je šifra sigurno tačna
				go m.measure(ctx, cam, *cam)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if life > 0 {
			m.log("slika stala nakon %d s: %v", int(life.Seconds()), err)
			m.state("stall", "")
			sleep(ctx, time.Second)
			continue
		}
		if noSmall(err) && sub == subSmall {
			m.log("mala slika ne radi (%v), prelazim na veliku", err)
			sub = subMain
			continue
		}
		if errors.As(err, new(errWrong)) {
			m.log("kamera je odbila šifru")
			if denied == len(denyWait) {
				m.state("error", "Kamera više ne prima ovu šifru. Dodaj je ponovo.")
				m.out.Event("save", "serial", cam.Serial, "id", cam.ID, "set", map[string]any{"bad": true})
				<-ctx.Done()
				return
			}
			if denied == 0 {
				m.state("retry", "Kamera ne prima šifru, probaću još jednom.")
			} else {
				m.state("error", "Kamera više ne prima ovu šifru. Dodaj je ponovo.")
			}
			sleep(ctx, denyWait[denied])
			denied++
			continue
		}
		fails++
		wait := time.Second << min(fails, 5)
		m.log("greška: %v (opet za %d s)", err, int(wait.Seconds()))
		m.state("retry", err.Error())
		if cam.Serial != "" && errors.Is(err, errAway) && (fails == 3 || fails%10 == 0) {
			m.relocate(ctx, cam)
		}
		sleep(ctx, wait)
	}
}

// relocate: ruter je kameri možda dao drugu adresu, pa je potraži po serijskom broju.
func (m *Manager) relocate(ctx context.Context, cam *Cam) {
	m.mu.Lock()
	nets := m.nets
	m.mu.Unlock()
	ip := follow(ctx, nets, cam.Serial)
	if ip == "" || ip == cam.Host {
		return
	}
	port := cam.RTSP
	if port == 0 {
		port = 554
	}
	// Na novu adresu se niko nije prijavio svojom rukom: prihvati je samo ako šifra ne bi išla otvoreno.
	if r, err := rtspAsk(ctx, ip, port, 2*time.Second); err != nil || !r.digest {
		return
	}
	m.log("kamera je sada na adresi %s", ip)
	cam.Host = ip
	m.out.Event("save", "serial", cam.Serial, "id", cam.ID, "set", map[string]any{"host": ip})
}

// measure pročita omjer velike slike, vidi Cam.shape.
func (m *Manager) measure(ctx context.Context, cam *Cam, c Cam) {
	f, err := openFeed(&c, subMain)
	if err != nil {
		return
	}
	w, h := f.size()
	_ = f.c.Close()
	m.sinkMu.Lock()
	defer m.sinkMu.Unlock()
	if w > 0 && h > 0 && ctx.Err() == nil {
		m.setRatio(cam, float64(w)/float64(h))
	}
}

func (m *Manager) setRatio(cam *Cam, r float64) { // pod m.sinkMu
	r = math.Round(r*1000) / 1000
	if r != cam.Ratio {
		cam.Ratio = r
		m.out.Event("save", "id", cam.ID, "set", map[string]any{"ratio": r})
	}
}

// stream drži jednu RTSP vezu dok slika ne stane i vraća koliko je slika trajala.
func (m *Manager) stream(ctx context.Context, cam *Cam, sub int, live func(hevc bool)) (time.Duration, error) {
	f, err := openFeed(cam, sub)
	if err != nil {
		return 0, err
	}
	hevc := f.hevc()
	w, h := f.size()
	var frames, bytes, last atomic.Int64
	first := make(chan struct{})
	picture := func(p *rtp.Packet) {
		avcc := p.Payload
		if len(avcc) < 6 {
			return
		}
		key := false
		if hevc {
			key = h265.IsKeyframe(avcc)
		} else {
			key = h264.IsKeyframe(avcc)
		}
		if key {
			if a, b := size(avcc, hevc); a > 0 {
				w, h = a, b
			} else if w == 0 {
				w, h = 704, 576
			}
		} else if frames.Load() == 0 {
			return // dekoder nema od čega početi
		}
		f := Frame{Key: key, HEVC: hevc, W: w, H: h, DW: w, DH: h, Data: annexb.DecodeAVCC(avcc, true), Micros: time.Now().UnixMicro()}
		m.sinkMu.Lock()
		if ctx.Err() == nil {
			if sub == subMain {
				m.setRatio(cam, float64(w)/float64(h))
			} else {
				f.DW, f.DH = cam.shape(w, h)
			}
			m.show(f)
		}
		m.sinkMu.Unlock()
		last.Store(time.Now().UnixNano())
		if frames.Add(1) == 1 {
			close(first)
		}
	}
	track, err := f.c.GetTrack(f.media, f.codec)
	if err != nil {
		_ = f.c.Close()
		return 0, f.why(err)
	}
	var depay core.HandlerFunc
	if hevc {
		depay = h265.RTPDepay(f.codec, picture)
	} else {
		depay = h264.RTPDepay(f.codec, picture)
	}
	track.Input = func(p *rtp.Packet) {
		bytes.Add(int64(len(p.Payload)))
		if len(p.Payload) > 0 {
			depay(p)
		}
	}

	ended := make(chan error, 1)
	go func() { ended <- f.c.Start() }()
	defer f.c.Stop()

	limit := time.NewTimer(12 * time.Second)
	defer limit.Stop()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case err = <-ended:
		if err == nil {
			err = errStopped
		}
		return 0, f.why(err)
	case <-limit.C:
		return 0, errNoAnswer
	case <-first:
	}
	start := time.Now()
	m.setKey(f.c.RequestKeyframe)
	defer m.setKey(nil)
	live(hevc)

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var fr, by int64
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			return time.Since(start), ctx.Err()
		case err = <-ended:
			if err == nil {
				err = errStopped
			}
			return max(time.Since(start), 1), brief(err)
		case <-tick.C:
			if time.Since(time.Unix(0, last.Load())) > 7*time.Second {
				return max(time.Since(start), 1), errStopped
			}
			if n%10 == 0 {
				a, b := frames.Load(), bytes.Load()
				w, h := m.seen()
				m.out.Event("stat", "fps", float64(a-fr)/10, "kbps", (b-by)*8/10000, "live", int(time.Since(start).Seconds()),
					"via", cam.Host, "w", w, "h", h)
				fr, by = a, b
			}
		}
	}
}

// parseHost prima ono što korisnik upiše: 192.168.1.108, 192.168.1.108:5554, http://…, rtsp://…
func parseHost(s string) (host string, web, stream int, err error) {
	s = strings.TrimSpace(s)
	scheme := ""
	if a, b, ok := strings.Cut(s, "://"); ok {
		scheme, s = strings.ToLower(a), b
	}
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		s = s[i+1:]
	}
	s, _, _ = strings.Cut(s, "/")
	host = s
	if h, p, e := net.SplitHostPort(s); e == nil {
		host = h
		n, _ := strconv.Atoi(p)
		if n < 1 || n > 65535 {
			return "", 0, 0, errors.New("Port u adresi nije ispravan.")
		}
		if scheme == "http" || scheme == "https" || n == 80 || n == 443 || n == 8080 {
			web = n
		} else {
			stream = n
		}
	} else if scheme == "https" {
		web = 443
	}
	if host == "" || strings.ContainsAny(host, " ,;") {
		return "", 0, 0, errors.New("Upiši adresu kamere, npr. 192.168.1.108.")
	}
	return host, web, stream, nil
}
