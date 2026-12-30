// Lažna Dahua kamera ili snimač, za testove bez prave kamere: javlja se na upit „ko si",
// prima web prijavu (RPC2) i šalje sliku preko RTSP-a.
//
//	go run ./fake -dahua -video mala.h264 -big velika.h264 -rtsp :554 -web :8880 -ch 4
//
// Poslije 5 pogrešnih šifara nalog se zaključa, kao na pravoj.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

var (
	dOn     = flag.Bool("dahua", false, "lažna Dahua kamera umjesto Tuya servera")
	dBig    = flag.String("big", "", "snimak velike slike (H264 ili H265)")
	dRTSP   = flag.String("rtsp", ":554", "")
	dWeb    = flag.String("web", ":80", "web prijava; prazno = isključena")
	dIP     = flag.String("ip", "", "adresa koju uređaj javlja; prazno = adresa s koje odgovara")
	dCh     = flag.Int("ch", 1, "broj kanala")
	dSerial = flag.String("serial", "9F0E2B1PAK00042", "")
	dModel  = flag.String("model", "IPC-HFW2431T-ZS", "")
	dName   = flag.String("name", "Dvorište", "")
	dPass   = flag.String("dpass", "Tajna@#1/%2?", "")
	dLock   = flag.Int("lock", 30, "nalog je zaključan toliko sekundi")
	dMute   = flag.Bool("mute", false, "ne odgovara na upit „ko si\"")
	dMulti  = flag.Bool("multi", false, "odgovara svima u grupi, ne samo onome ko pita")
	dNoSub  = flag.Bool("nosub", false, "mala slika je isključena")
	dExtra  = flag.Bool("extra", false, "javi i kameru iz druge mreže i jednu bez šifre")
)

type clip struct {
	hevc bool
	pics [][][]byte // slike, svaka od jednog ili više NAL-ova
	fmtp string
}

func loadClip(path string) *clip {
	all, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	c := &clip{hevc: strings.HasSuffix(path, "265")}
	var pic [][]byte
	sets := map[byte]string{}
	for _, n := range bytes.Split(bytes.ReplaceAll(all, []byte{0, 0, 0, 1}, []byte{0, 0, 1}), []byte{0, 0, 1}) {
		if len(n) < 3 {
			continue
		}
		t, vcl := n[0]&0x1f, false
		if c.hevc {
			t = n[0] >> 1 & 0x3f
			vcl = t < 32
		} else {
			vcl = t == 1 || t == 5
		}
		if c.hevc && t == 39 || !c.hevc && t == 6 { // bez SEI
			continue
		}
		if !vcl {
			sets[t] = base64.StdEncoding.EncodeToString(n)
		}
		pic = append(pic, n)
		if vcl {
			c.pics = append(c.pics, pic)
			pic = nil
		}
	}
	if c.hevc {
		c.fmtp = "a=rtpmap:98 H265/90000\r\na=fmtp:98 profile-id=1;sprop-sps=" + sets[33] + ";sprop-pps=" + sets[34] + ";sprop-vps=" + sets[32]
	} else {
		c.fmtp = "a=rtpmap:96 H264/90000\r\na=fmtp:96 packetization-mode=1;profile-level-id=4D4028;sprop-parameter-sets=" + sets[7] + "," + sets[8]
	}
	return c
}

func (c *clip) pt() uint8 {
	if c.hevc {
		return 98
	}
	return 96
}

type dahua struct {
	small, big *clip
	realm      string

	mu     sync.Mutex
	pass   string
	wrong  int
	locked time.Time
	frozen time.Time
	conns  map[net.Conn]bool
}

func up(s string) string {
	h := md5.Sum([]byte(s))
	return strings.ToUpper(hex.EncodeToString(h[:]))
}

func low(s string) string { return strings.ToLower(up(s)) }

// try provjeri otisak i broji promašaje.
func (d *dahua) try(good bool, how string) (ok bool, left, lock int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w := time.Until(d.locked); w > 0 {
		log.Printf("dahua: %s, nalog je zaključan", how)
		return false, 0, int(w.Seconds()) + 1
	}
	if good {
		d.wrong = 0
		log.Printf("dahua: %s, prijavljen", how)
		return true, 0, 0
	}
	d.wrong++
	log.Printf("dahua: %s, POGREŠNA ŠIFRA (%d)", how, d.wrong)
	if d.wrong >= 5 {
		d.wrong, d.locked = 0, time.Now().Add(time.Duration(*dLock)*time.Second)
		return false, 0, *dLock
	}
	return false, 5 - d.wrong, 0
}

// ---------- javljanje na mreži ----------

func dhFrame(v any) []byte {
	body, _ := json.Marshal(v)
	b := make([]byte, 32, 32+len(body))
	b[0] = 32
	copy(b[4:], "DHIP")
	binary.LittleEndian.PutUint32(b[16:], uint32(len(body)))
	binary.LittleEndian.PutUint32(b[24:], uint32(len(body)))
	return append(b, body...)
}

func (d *dahua) announce(ip, serial, model, name string, init int, web int) []byte {
	class, local, remote := "IPC", *dCh, 0
	if *dCh > 1 {
		class, local, remote = "NVR", 0, *dCh
	}
	return dhFrame(map[string]any{"mac": "3c:ef:8c:41:6c:ce", "method": "client.notifyDevInfo", "params": map[string]any{"deviceInfo": map[string]any{
		"DeviceClass": class, "DeviceType": model, "MachineName": name, "SerialNo": serial, "Vendor": "General", "Version": "2.800.0000000.16.R",
		"HttpPort": web, "Port": 37777, "Init": init, "Find": "BD", "VideoInputChannels": local, "RemoteVideoInputChannels": remote,
		"IPv4Address": map[string]any{"IPAddress": ip, "SubnetMask": "255.255.255.0", "DefaultGateway": "", "DhcpEnable": true}}}})
}

func (d *dahua) discovery(web int) {
	group := [4]byte{239, 255, 255, 251}
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		return c.Control(func(fd uintptr) {
			_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, 0xf, 1)
			if all, err := net.InterfaceAddrs(); err == nil {
				for _, a := range all {
					if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
						_ = syscall.SetsockoptIPMreq(int(fd), syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, &syscall.IPMreq{Multiaddr: group, Interface: [4]byte(n.IP.To4())})
					}
				}
			}
		})
	}}
	p, err := lc.ListenPacket(context.Background(), "udp4", ":37810")
	if err != nil {
		log.Fatal(err)
	}
	c := p.(*net.UDPConn)
	b := make([]byte, 64<<10)
	for {
		n, from, err := c.ReadFromUDPAddrPort(b)
		if err != nil {
			return
		}
		// Kao prave: na goli JSON ili pogrešno zaglavlje nema odgovora.
		if n < 40 || b[0] != 32 || string(b[4:8]) != "DHIP" || int(binary.LittleEndian.Uint32(b[16:])) != n-32 || !bytes.Contains(b[:n], []byte("DHDiscover.search")) {
			continue
		}
		to := from
		if *dMulti {
			to = netip.AddrPortFrom(netip.AddrFrom4(group), 37810)
		}
		send := func(b []byte) { _, _ = c.WriteToUDPAddrPort(b, to) }
		send(d.announce(*dIP, *dSerial, *dModel, *dName, 150, web))
		if *dExtra {
			// Ova dva uređaja ne postoje, pa se javljaju s adrese lažne kamere: test pravi razliku po serijskom.
			send(d.announce("192.168.1.108", "7A01C3EPAG11111", "SD49225XA-HNR", "7A01C3EPAG11111", 1, 80))
		}
	}
}

// ---------- RTSP ----------

func (d *dahua) rtsp(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		d.mu.Lock()
		d.conns[c] = true
		d.mu.Unlock()
		go func() {
			d.session(c)
			c.Close()
			d.mu.Lock()
			delete(d.conns, c)
			d.mu.Unlock()
		}()
	}
}

func (d *dahua) session(c net.Conn) {
	r := bufio.NewReader(c)
	tp := textproto.NewReader(r)
	nonce := low(fmt.Sprint(time.Now().UnixNano()))
	var wr sync.Mutex
	inside := false
	stop := make(chan struct{})
	defer close(stop)
	var play *clip
	for {
		if b, err := r.Peek(1); err != nil {
			return
		} else if b[0] == '$' { // RTCP od aplikacije
			h := make([]byte, 4)
			if _, err = ioReadFull(r, h); err != nil {
				return
			}
			_, _ = r.Discard(int(binary.BigEndian.Uint16(h[2:])))
			continue
		}
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		h, err := tp.ReadMIMEHeader()
		if err != nil {
			return
		}
		f := strings.Fields(line)
		if len(f) != 3 {
			return
		}
		say := func(status string, extra ...string) {
			body := ""
			s := "RTSP/1.0 " + status + "\r\nCSeq: " + h.Get("CSeq") + "\r\n"
			for _, e := range extra {
				if strings.HasPrefix(e, "v=0") {
					body = e
					s += "Content-Type: application/sdp\r\nContent-Length: " + strconv.Itoa(len(e)) + "\r\n"
				} else {
					s += e + "\r\n"
				}
			}
			wr.Lock()
			_, _ = c.Write([]byte(s + "\r\n" + body))
			wr.Unlock()
		}
		if a := h.Get("Authorization"); a == "" {
			say("401 Unauthorized", `WWW-Authenticate: Digest realm="`+d.realm+`", nonce="`+nonce+`"`)
			continue
		} else if !inside {
			get := func(k string) string {
				_, s, _ := strings.Cut(a, k+`="`)
				s, _, _ = strings.Cut(s, `"`)
				return s
			}
			d.mu.Lock()
			pass := d.pass
			d.mu.Unlock()
			want := low(low("admin:"+d.realm+":"+pass) + ":" + nonce + ":" + low(f[0]+":"+f[1]))
			good := strings.HasPrefix(a, "Digest ") && get("username") == "admin" && get("nonce") == nonce && get("response") == want
			if inside, _, _ = d.try(good, "RTSP"); !inside {
				say("401 Unauthorized", `WWW-Authenticate: Digest realm="`+d.realm+`", nonce="`+nonce+`"`)
				continue
			}
		}
		switch f[0] {
		case "OPTIONS", "GET_PARAMETER":
			say("200 OK", "Server: Rtsp Server/3.0", "Public: OPTIONS, DESCRIBE, SETUP, PLAY, TEARDOWN, GET_PARAMETER")
		case "DESCRIBE":
			u, err := url.Parse(f[1])
			if err != nil {
				return
			}
			ch, _ := strconv.Atoi(u.Query().Get("channel"))
			if u.Path != "/cam/realmonitor" || ch < 1 || ch > *dCh || *dCh > 1 && ch == 3 {
				say("404 Not Found")
				continue
			}
			if *dNoSub && u.Query().Get("subtype") == "1" {
				say("404 Not Found")
				continue
			}
			play = d.small
			if u.Query().Get("subtype") == "0" {
				play = d.big
			}
			say("200 OK", "Content-Base: "+f[1]+"/", "Cache-Control: must-revalidate", "X-Accept-Dynamic-Rate: 1",
				"v=0\r\no=- 2251938202 2251938202 IN IP4 0.0.0.0\r\ns=Media Server\r\nc=IN IP4 0.0.0.0\r\nt=0 0\r\na=control:*\r\na=packetization-supported:DH\r\na=rtppayload-supported:DH\r\na=range:npt=now-\r\n"+
					"m=video 0 RTP/AVP "+strconv.Itoa(int(play.pt()))+"\r\na=control:trackID=0\r\na=framerate:15.000000\r\n"+play.fmtp+"\r\na=recvonly\r\n"+
					"m=audio 0 RTP/AVP 8\r\na=control:trackID=1\r\na=rtpmap:8 PCMA/8000\r\na=recvonly\r\n")
		case "SETUP":
			if !strings.HasSuffix(f[1], "/trackID=0") || !strings.Contains(h.Get("Transport"), "interleaved=0-1") {
				say("461 Unsupported Transport")
				continue
			}
			say("200 OK", "Session: 7685360505;timeout=60", "Transport: RTP/AVP/TCP;unicast;interleaved=0-1;ssrc=0C3139A6", "X-Dynamic-Rate: 1")
		case "PLAY":
			say("200 OK", "Session: 7685360505", "Range: npt=0.000000-", "RTP-Info: url=trackID=0;seq=14758;rtptime=14758")
			if play != nil {
				go d.send(c, &wr, play, stop)
				play = nil
			}
		case "TEARDOWN":
			say("200 OK", "Session: 7685360505")
			return
		default:
			say("405 Method Not Allowed")
		}
	}
}

func ioReadFull(r *bufio.Reader, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		k, err := r.Read(b[n:])
		if err != nil {
			return n, err
		}
		n += k
	}
	return n, nil
}

func (d *dahua) send(c net.Conn, wr *sync.Mutex, k *clip, stop chan struct{}) {
	log.Printf("dahua: šaljem sliku na %s (h265=%v)", c.RemoteAddr(), k.hevc)
	tick := time.NewTicker(time.Second / time.Duration(*fFPS))
	defer tick.Stop()
	var h4 codecs.H264Payloader
	var h5 codecs.H265Payloader
	seq, ts := uint16(14758), uint32(14758)
	for i := 0; ; i = (i + 1) % len(k.pics) {
		select {
		case <-stop:
			log.Printf("dahua: prikaz zatvoren")
			return
		case <-tick.C:
		}
		d.mu.Lock()
		cold := time.Now().Before(d.frozen)
		d.mu.Unlock()
		if cold {
			continue
		}
		var parts [][]byte
		for _, n := range k.pics[i] {
			if k.hevc {
				parts = append(parts, h5.Payload(1400, append([]byte{0, 0, 0, 1}, n...))...)
			} else {
				parts = append(parts, h4.Payload(1400, append([]byte{0, 0, 0, 1}, n...))...)
			}
		}
		ts += uint32(90000 / *fFPS)
		var out []byte
		for j, p := range parts {
			seq++
			b, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: k.pt(), SSRC: 0x0C3139A6, SequenceNumber: seq, Timestamp: ts, Marker: j == len(parts)-1}, Payload: p}).Marshal()
			out = append(append(out, '$', 0, byte(len(b)>>8), byte(len(b))), b...)
		}
		wr.Lock()
		_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
		_, err := c.Write(out)
		wr.Unlock()
		if err != nil {
			return
		}
	}
}

// ---------- web prijava ----------

func (d *dahua) web() http.Handler {
	mux := http.NewServeMux()
	type req struct {
		Method  string
		ID      int
		Params  map[string]any
		Session any
		Object  int
	}
	read := func(r *http.Request) (q req) { _ = json.NewDecoder(r.Body).Decode(&q); return }
	say := func(w http.ResponseWriter, q req, result, params any, code int, msg string) {
		m := map[string]any{"id": q.ID, "session": "5e2b0c1d9f", "result": result, "params": params}
		if code != 0 {
			m["error"] = map[string]any{"code": code, "message": msg}
		}
		_ = json.NewEncoder(w).Encode(m)
	}
	mux.HandleFunc("POST /RPC2_Login", func(w http.ResponseWriter, r *http.Request) {
		q := read(r)
		pw, _ := q.Params["password"].(string)
		user, _ := q.Params["userName"].(string)
		if pw == "" {
			say(w, q, false, map[string]any{"encryption": "Default", "random": "1853014148", "realm": d.realm, "mac": "3cef8c416cce"}, 268632079, "Component error: login challenge!")
			return
		}
		d.mu.Lock()
		pass := d.pass
		d.mu.Unlock()
		ok, left, lock := d.try(pw == up(user+":1853014148:"+up("admin:"+d.realm+":"+pass)) && q.Session == "5e2b0c1d9f", "web")
		switch {
		case ok:
			say(w, q, true, map[string]any{"keepAliveInterval": 60}, 0, "")
		case lock > 0:
			say(w, q, false, map[string]any{"remainLockSecond": lock, "remainLoginTimes": 0}, 268632081, "")
		default:
			say(w, q, false, map[string]any{"remainLockSecond": 0, "remainLoginTimes": left}, 268632085, "Component error: password not valid!")
		}
	})
	mux.HandleFunc("POST /RPC2", func(w http.ResponseWriter, r *http.Request) {
		q := read(r)
		if q.Session != "5e2b0c1d9f" {
			say(w, q, false, nil, 287637505, "Invalid session in request data!")
			return
		}
		switch q.Method {
		case "magicBox.getDeviceType":
			say(w, q, true, map[string]any{"type": *dModel}, 0, "")
		case "magicBox.getSerialNo":
			say(w, q, true, map[string]any{"sn": *dSerial}, 0, "")
		case "configManager.getConfig":
			switch q.Params["name"] {
			case "ChannelTitle":
				var t []any
				for i := range *dCh {
					n := []string{"Ulaz", "Garaža", "Channel3", "Bašta"}[i%4]
					if *dCh == 1 {
						n = *dName
					}
					t = append(t, map[string]any{"Name": n})
				}
				say(w, q, true, map[string]any{"table": t}, 0, "")
			case "RemoteDevice":
				if *dCh == 1 {
					say(w, q, false, nil, 268959743, "Unknown error!")
					return
				}
				t := map[string]any{}
				for i := range *dCh {
					t[fmt.Sprintf("uuid:System_CONFIG_NETCAMERA_INFO_%d", i)] = map[string]any{"Enable": i != 2, "ProtocolType": "Private"}
				}
				say(w, q, true, map[string]any{"table": t}, 0, "")
			case "RTSP":
				_, p, _ := net.SplitHostPort(*dRTSP)
				n, _ := strconv.Atoi(p)
				say(w, q, true, map[string]any{"table": map[string]any{"Enable": true, "Port": n}}, 0, "")
			default:
				say(w, q, false, nil, 268959743, "Unknown error!")
			}
		case "ptz.getCurrentProtocolCaps":
			say(w, q, true, map[string]any{"caps": map[string]any{"Pan": strings.HasPrefix(*dModel, "SD") || *dCh == 1, "Tile": true, "Zoom": true}}, 0, "")
		case "ptz.factory.instance":
			ch, _ := q.Params["channel"].(float64)
			say(w, q, 1000+int(ch), nil, 0, "")
		case "ptz.start", "ptz.stop":
			log.Printf("dahua: %s %v kanal %d", q.Method, q.Params["code"], q.Object-1000)
			say(w, q, q.Object >= 1000, nil, 0, "")
		case "global.logout":
			say(w, q, true, nil, 0, "")
		default:
			say(w, q, false, nil, 268894210, "Method not found!")
		}
	})
	mux.HandleFunc("GET /test/{what}", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		v := r.URL.Query().Get("v")
		switch r.PathValue("what") {
		case "drop":
			for c := range d.conns {
				c.Close()
			}
		case "freeze":
			n, _ := strconv.Atoi(v)
			d.frozen = time.Now().Add(time.Duration(n) * time.Second)
		case "pass":
			d.pass = v
			for c := range d.conns {
				c.Close()
			}
		}
		log.Printf("dahua: test %s %s", r.PathValue("what"), v)
	})
	return mux
}

func runDahua() {
	d := &dahua{small: loadClip(*fVideo), pass: *dPass, realm: "Login to " + low(*dSerial), conns: map[net.Conn]bool{}}
	d.big = d.small
	if *dBig != "" {
		d.big = loadClip(*dBig)
	}
	ln, err := net.Listen("tcp", *dRTSP)
	if err != nil {
		log.Fatal(err)
	}
	go d.rtsp(ln)
	web := 80
	if *dWeb != "" {
		w, err := net.Listen("tcp", *dWeb)
		if err != nil {
			log.Fatal(err)
		}
		web = w.Addr().(*net.TCPAddr).Port
		go http.Serve(w, d.web())
	}
	if !*dMute {
		go d.discovery(web)
	}
	log.Printf("lažna Dahua %s, RTSP %s, web %s, kanala %d", *dModel, *dRTSP, *dWeb, *dCh)
	select {}
}
