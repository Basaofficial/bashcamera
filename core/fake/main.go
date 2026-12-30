// Lažni Tuya server i lažna kamera na bateriji, za testove bez prave kamere.
//
//	go run ./fake -video test.h264 -rule wake -idle 15 -cap 60
//
// Kamera zaspi nakon -idle sekundi, osim ako je nešto iz -rule drži budnom, i uvijek nakon -cap sekundi.
package main

import (
	"bufio"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/h264reader"
)

const (
	dev      = "bf0000testcam"
	localKey = "abcdef0123456789"
	msid     = "msid77"
	user     = "test@primjer.ba"
	pass     = "tajna#1"
)

var (
	fVideo = flag.String("video", "test.h264", "H264 snimak")
	fRule  = flag.String("rule", "wake", "šta kameru drži budnom: wake, res, ptz, relay, sve")
	fIdle  = flag.Int("idle", 15, "zaspi nakon toliko sekundi")
	fCap   = flag.Int("cap", 0, "uvijek zaspi nakon toliko sekundi (0 = nikad)")
	fBoot  = flag.Int("boot", 3, "buđenje traje")
	fHTTP  = flag.String("http", ":8787", "")
	fMQTT  = flag.String("mqtt", ":1884", "")
	fHost  = flag.String("host", "127.0.0.1", "adresa koju dobije aplikacija")
	fFPS   = flag.Int("fps", 15, "")
)

// ---------- MQTT ----------

type conn struct {
	c  net.Conn
	mu sync.Mutex
}

type broker struct {
	mu   sync.Mutex
	subs map[string]map[*conn]bool
	in   func(topic string, payload []byte)
}

func (b *broker) serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go b.client(&conn{c: c})
	}
}

func (b *broker) client(c *conn) {
	defer func() {
		b.mu.Lock()
		for _, s := range b.subs {
			delete(s, c)
		}
		b.mu.Unlock()
		c.c.Close()
	}()
	r := bufio.NewReader(c.c)
	str := func(p []byte) (string, []byte) {
		n := int(binary.BigEndian.Uint16(p))
		return string(p[2 : 2+n]), p[2+n:]
	}
	for {
		h, err := r.ReadByte()
		if err != nil {
			return
		}
		n, shift := 0, 0
		for {
			x, err := r.ReadByte()
			if err != nil {
				return
			}
			n |= int(x&0x7f) << shift
			if shift += 7; x&0x80 == 0 {
				break
			}
		}
		p := make([]byte, n)
		if _, err = io.ReadFull(r, p); err != nil {
			return
		}
		switch h >> 4 {
		case 1:
			c.write([]byte{0x20, 2, 0, 0})
		case 3:
			topic, rest := str(p)
			if h&6 != 0 {
				c.write([]byte{0x40, 2, rest[0], rest[1]})
				rest = rest[2:]
			}
			b.in(topic, rest)
		case 8:
			topic, _ := str(p[2:])
			b.mu.Lock()
			if b.subs[topic] == nil {
				b.subs[topic] = map[*conn]bool{}
			}
			b.subs[topic][c] = true
			b.mu.Unlock()
			c.write([]byte{0x90, 3, p[0], p[1], 1})
		case 12:
			c.write([]byte{0xd0, 0})
		case 14:
			return
		}
	}
}

func (c *conn) write(b []byte) {
	c.mu.Lock()
	c.c.Write(b)
	c.mu.Unlock()
}

func (b *broker) publish(topic string, v any) {
	payload, _ := json.Marshal(v)
	body := binary.BigEndian.AppendUint16(nil, uint16(len(topic)))
	body = append(append(body, topic...), payload...)
	pkt := []byte{0x30}
	for n := len(body); ; {
		x := byte(n & 0x7f)
		if n >>= 7; n > 0 {
			pkt = append(pkt, x|0x80)
			continue
		}
		pkt = append(pkt, x)
		break
	}
	pkt = append(pkt, body...)
	b.mu.Lock()
	defer b.mu.Unlock()
	for c := range b.subs[topic] {
		c.write(pkt)
	}
}

// ---------- kamera ----------

type session struct {
	pc     *webrtc.PeerConnection
	track  *webrtc.TrackLocalStaticSample
	answer string
	live   bool
}

type camera struct {
	b  *broker
	mu sync.Mutex

	awake  bool
	boots  bool
	woke   time.Time
	last   time.Time
	list   map[string]*session
	sleeps int
	ptz    string
	nals   [][]byte
}

func (c *camera) rule(name string) {
	if *fRule == name || *fRule == "sve" {
		c.last = time.Now()
	}
}

func (c *camera) wake() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.awake {
		c.rule("wake")
		return
	}
	if c.boots {
		return
	}
	c.boots = true
	time.AfterFunc(time.Duration(*fBoot)*time.Second, func() {
		c.mu.Lock()
		c.awake, c.boots, c.woke, c.last = true, false, time.Now(), time.Now()
		c.mu.Unlock()
		log.Print("kamera: budna")
		c.b.publish("smart/decrypt/in/"+dev, map[string]any{"protocol": 4, "data": map[string]any{"dps": map[string]any{"149": true}}})
	})
}

func (c *camera) watch() {
	for range time.Tick(200 * time.Millisecond) {
		c.mu.Lock()
		idle := time.Since(c.last) > time.Duration(*fIdle)*time.Second
		capped := *fCap > 0 && time.Since(c.woke) > time.Duration(*fCap)*time.Second
		if c.awake && (idle || capped) {
			log.Printf("kamera: spava (idle=%v cap=%v, budna %.0f s)", idle, capped, time.Since(c.woke).Seconds())
			c.awake = false
			c.sleeps++
			old := c.list
			c.list = map[string]*session{}
			for _, s := range old { // prava kamera samo utihne, bez pozdrava
				s.live = false
				pc := s.pc
				time.AfterFunc(20*time.Second, func() { pc.Close() })
			}
		}
		c.mu.Unlock()
	}
}

func (c *camera) feed() {
	tick := time.NewTicker(time.Second / time.Duration(*fFPS))
	var au []byte
	for i := 0; ; i = (i + 1) % len(c.nals) {
		nal := c.nals[i]
		au = append(append(au, 0, 0, 0, 1), nal...)
		if t := nal[0] & 0x1f; t != 1 && t != 5 {
			continue
		}
		<-tick.C
		c.mu.Lock()
		if c.awake {
			for _, s := range c.list {
				if s.live {
					_ = s.track.WriteSample(media.Sample{Data: au, Duration: time.Second / time.Duration(*fFPS)})
				}
			}
		}
		c.mu.Unlock()
		au = nil
	}
}

type message struct {
	Protocol int `json:"protocol"`
	Data     struct {
		Header map[string]any `json:"header"`
		Msg    map[string]any `json:"msg"`
	} `json:"data"`
}

func (c *camera) reply(sid, typ string, msg map[string]any) {
	c.b.publish("/av/u/"+msid, map[string]any{"protocol": 302, "pv": "2.2", "data": map[string]any{
		"header": map[string]any{"type": typ, "sessionid": sid, "from": dev, "to": msid}, "msg": msg}})
}

func (c *camera) handle(m message) {
	sid, _ := m.Data.Header["sessionid"].(string)
	typ, _ := m.Data.Header["type"].(string)
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.awake {
		return
	}
	s := c.list[sid]
	switch typ {
	case "offer":
		if s != nil {
			c.reply(sid, "answer", map[string]any{"mode": "webrtc", "sdp": s.answer})
			return
		}
		sdp, _ := m.Data.Msg["sdp"].(string)
		pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			log.Print(err)
			return
		}
		track, _ := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "video", "cam")
		s = &session{pc: pc, track: track}
		c.list[sid] = s
		c.last = time.Now()
		if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
			log.Print("ponuda: ", err)
			return
		}
		snd, err := pc.AddTrack(track)
		if err != nil {
			log.Print(err)
			return
		}
		go func() {
			b := make([]byte, 1500)
			for {
				if _, _, err := snd.Read(b); err != nil {
					return
				}
			}
		}()
		pc.OnICECandidate(func(k *webrtc.ICECandidate) {
			if k != nil {
				c.reply(sid, "candidate", map[string]any{"mode": "webrtc", "candidate": "a=" + k.ToJSON().Candidate + "\r\n"})
			}
		})
		pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
			log.Printf("kamera: %s %s", sid[:6], st)
			if st == webrtc.PeerConnectionStateConnected {
				c.mu.Lock()
				s.live = true
				c.mu.Unlock()
			}
		})
		ans, err := pc.CreateAnswer(nil)
		if err != nil {
			log.Print(err)
			return
		}
		_ = pc.SetLocalDescription(ans)
		s.answer = ans.SDP
		c.reply(sid, "answer", map[string]any{"mode": "webrtc", "sdp": s.answer})
	case "candidate":
		if s != nil {
			k, _ := m.Data.Msg["candidate"].(string)
			_ = s.pc.AddICECandidate(webrtc.ICECandidateInit{Candidate: strings.TrimPrefix(k, "a=")})
		}
	case "resolution":
		c.rule("res")
	case "disconnect":
		if s != nil {
			delete(c.list, sid)
			go s.pc.Close()
		}
	}
}

// ---------- server ----------

func main() {
	flag.Parse()
	log.SetFlags(log.Ltime)
	f, err := os.Open(*fVideo)
	if err != nil {
		log.Fatal(err)
	}
	cam := &camera{list: map[string]*session{}}
	rd, _ := h264reader.NewReader(f)
	for {
		n, err := rd.NextNAL()
		if err != nil {
			break
		}
		cam.nals = append(cam.nals, append([]byte(nil), n.Data...))
	}
	b := &broker{subs: map[string]map[*conn]bool{}}
	cam.b = b
	b.in = func(topic string, p []byte) {
		if topic == "m/w/"+dev {
			if len(p) == 4 && binary.BigEndian.Uint32(p) == crc32.ChecksumIEEE([]byte(localKey)) {
				cam.wake()
			} else {
				log.Print("pogrešno buđenje")
			}
			return
		}
		if topic == "/av/moto/moto1/u/"+dev {
			var m message
			if json.Unmarshal(p, &m) == nil {
				go cam.handle(m)
			}
		}
	}
	ln, err := net.Listen("tcp", *fMQTT)
	if err != nil {
		log.Fatal(err)
	}
	go b.serve(ln)
	go cam.watch()
	go cam.feed()

	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	good := md5.Sum([]byte(pass))
	_, mport, _ := net.SplitHostPort(ln.Addr().String())

	in := func(r *http.Request) map[string]any {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}
	ok := func(w http.ResponseWriter, v any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": v, "t": time.Now().UnixMilli()})
	}
	bad := func(w http.ResponseWriter, code, msg string) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errorCode": code, "errorMsg": msg})
	}
	authed := func(h func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			if k, err := r.Cookie("s-sid"); err != nil || k.Value != "sesija" {
				bad(w, "USER_SESSION_INVALID", "session")
				return
			}
			h(w, r)
		}
	}
	var port int
	fmt.Sscan(mport, &port)
	http.HandleFunc("/api/login/token", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"token": "tok", "pbKey": base64.StdEncoding.EncodeToString(der)})
	})
	http.HandleFunc("/api/private/email/login", func(w http.ResponseWriter, r *http.Request) {
		m := in(r)
		enc, _ := hex.DecodeString(fmt.Sprint(m["passwd"]))
		got, _ := rsa.DecryptPKCS1v15(rand.Reader, key, enc)
		if m["email"] != user || string(got) != hex.EncodeToString(good[:]) {
			log.Printf("odbijena prijava %v", m["email"])
			bad(w, "USER_PASSWD_WRONG", "Incorrect account or password")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "s-sid", Value: "sesija", Path: "/"})
		http.SetCookie(w, &http.Cookie{Name: "csrf-token", Value: "csrf1", Path: "/"})
		ok(w, map[string]any{"domain": map[string]any{"mobileMqttsUrl": *fHost, "mqttsPort": port}})
	})
	http.HandleFunc("/api/new/common/homeList", authed(func(w http.ResponseWriter, r *http.Request) {
		ok(w, []any{map[string]any{"gid": 11, "name": "My Home"}})
	}))
	http.HandleFunc("/api/new/common/roomList", authed(func(w http.ResponseWriter, r *http.Request) {
		ok(w, []any{map[string]any{"deviceList": []any{
			map[string]any{"category": "sp", "deviceId": dev, "deviceName": "Outdoor Battery Solar PTZ Camera", "p2pType": 4},
			map[string]any{"category": "dj", "deviceId": "x", "deviceName": "Sijalica"},
		}}})
	}))
	http.HandleFunc("/api/new/playback/shareList", authed(func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"securityWebCShareInfoList": []any{}})
	}))
	http.HandleFunc("/api/jarvis/mqtt", authed(func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"msid": msid, "password": "p"})
	}))
	http.HandleFunc("/api/jarvis/config", authed(func(w http.ResponseWriter, r *http.Request) {
		if in(r)["devId"] != dev {
			bad(w, "NO_DEVICE", "no device")
			return
		}
		ok(w, map[string]any{"motoId": "moto1", "auth": "auth1", "localKey": localKey, "supportsPtz": true, "supportsWebrtc": true,
			"protocolVersion": "2.2", "p2pConfig": map[string]any{"ices": []any{}},
			"skill": `{"webrtc":63,"lowPower":1,"videos":[{"streamType":2,"codecType":2,"width":2304,"height":1296},{"streamType":4,"codecType":2,"width":640,"height":360}]}`})
	}))
	http.HandleFunc("/api/jarvis/ptz/start", authed(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("csrf-token") != "csrf1" {
			bad(w, "CSRF", "csrf")
			return
		}
		m := in(r)
		log.Printf("kamera: okretanje %v", m["direction"])
		ok(w, true)
	}))
	http.HandleFunc("/api/jarvis/ptz/end", authed(func(w http.ResponseWriter, r *http.Request) {
		cam.mu.Lock()
		cam.rule("ptz")
		cam.mu.Unlock()
		log.Print("kamera: stani")
		ok(w, true)
	}))
	log.Printf("lažni server na %s, kamera: pravilo %s, spava nakon %d s, najviše %d s", *fHTTP, *fRule, *fIdle, *fCap)
	log.Fatal(http.ListenAndServe(*fHTTP, nil))
}
