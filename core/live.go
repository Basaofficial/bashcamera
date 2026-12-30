// Jedan živi prikaz: WebRTC veza s kamerom i slaganje video paketa u cijele slike.
//
// Tok veze je preuzet iz go2rtc (pkg/tuya, MIT, © 2022 Alexey Khit) i usklađen s
// ponašanjem zvaničnog web plejera (ponavljanje ponude dok kamera ne odgovori).
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/h265"
	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	pion "github.com/pion/webrtc/v4"
)

type Frame struct {
	Key    bool
	HEVC   bool
	W, H   int
	DW, DH int    // omjer za prikaz, 0 kad je isti kao W×H
	Data   []byte // Annex B, cijela slika
	Micros int64
}

var (
	errNoVideo = errors.New("kamera nije poslala sliku")
	errStopped = errors.New("kamera je prekinula prikaz")
	errBusy    = errors.New("kamera ima previše gledalaca")
)

var reExtmap = regexp.MustCompile(`\r\na=extmap[^\r\n]*`)

type Live struct {
	hub  *Hub
	cam  *Camera
	sid  string
	typ  int
	hevc bool
	sink func(*Live, Frame)

	conn *webrtc.Conn
	pc   *pion.PeerConnection
	dc   *pion.DataChannel

	mu       sync.Mutex
	offer    string
	mine     []string // moji kandidati
	theirs   []string // kandidati kamere koji su stigli prije odgovora
	answered bool

	first     chan struct{}
	firstOnce sync.Once
	done      chan struct{}
	doneOnce  sync.Once
	err       error

	opened  time.Time
	lastPkt atomic.Int64
	frames  atomic.Int64
	bytes   atomic.Int64
	via     atomic.Value
	ssrc    atomic.Uint32
	w, h    int

	// samo iz niti koja prima video
	broken, asked time.Time
	deaf          bool // kamera ne šalje punu sliku na zahtjev
	lost          atomic.Int64

	dcMu    sync.Mutex
	dcVideo uint32
	dcRecv  func(*rtp.Packet)
}

func newSID() string {
	const hex = "0123456789abcdef"
	b := make([]byte, 32)
	for i := range b {
		b[i] = hex[rand.IntN(16)]
	}
	return string(b)
}

func NewLive(hub *Hub, cam *Camera, quality string, sink func(*Live, Frame)) *Live {
	l := &Live{hub: hub, cam: cam, sid: newSID(), sink: sink,
		first: make(chan struct{}), done: make(chan struct{}), opened: time.Now()}
	l.typ, l.hevc = cam.stream(quality)
	return l
}

func (l *Live) close(err error) {
	l.doneOnce.Do(func() {
		l.err = err
		close(l.done)
		l.hub.attach(l.sid, nil)
		go func() {
			_ = l.hub.Send(l.cam, l.sid, 302, "disconnect", "", map[string]any{"mode": "webrtc"})
			if l.pc != nil {
				_ = l.pc.Close()
			}
		}()
	})
}

func (l *Live) Close() { l.close(context.Canceled) }

// Idle je koliko dugo nije stigao nijedan video paket.
func (l *Live) Idle() time.Duration {
	t := l.lastPkt.Load()
	if t == 0 {
		return 0
	}
	return time.Since(time.Unix(0, t))
}

func (l *Live) Via() string { s, _ := l.via.Load().(string); return s }

// Open otvara prikaz i vraća se kad stigne prva slika.
func (l *Live) Open(ctx context.Context, awake <-chan struct{}) error {
	if err := l.setup(); err != nil {
		l.close(err)
		return err
	}
	if l.cam.lowPower() {
		if err := l.hub.Wake(l.cam); err != nil {
			l.close(err)
			return err
		}
	}
	l.sendOffer()

	again := time.NewTicker(3 * time.Second)
	defer again.Stop()
	limit := time.NewTimer(35 * time.Second)
	defer limit.Stop()
	for n := 1; ; {
		select {
		case <-ctx.Done():
			l.close(ctx.Err())
			return ctx.Err()
		case <-l.done:
			return l.err
		case <-l.first:
			return nil
		case <-limit.C:
			l.close(errNoVideo)
			return errNoVideo
		case <-awake: // kamera javlja da je budna: odmah ponovi ponudu
			if !l.isAnswered() {
				l.sendOffer()
			}
		case <-again.C:
			n++
			if l.isAnswered() {
				l.keyframe()
				continue
			}
			if n%3 == 0 && l.cam.lowPower() {
				go l.hub.Wake(l.cam)
			}
			l.sendOffer()
		}
	}
}

func (l *Live) isAnswered() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.answered
}

func (l *Live) setup() error {
	conf := pion.Configuration{BundlePolicy: pion.BundlePolicyMaxBundle}
	for _, s := range l.cam.Ices {
		if strings.HasPrefix(s.Urls, "stun:") || strings.HasPrefix(s.Urls, "turn:") || strings.HasPrefix(s.Urls, "turns:") {
			conf.ICEServers = append(conf.ICEServers, pion.ICEServer{
				URLs: []string{s.Urls}, Username: s.Username, Credential: s.Credential,
			})
		}
	}
	api, err := webrtc.NewAPI()
	if err != nil {
		return err
	}
	if l.pc, err = api.NewPeerConnection(conf); err != nil {
		return err
	}
	l.conn = webrtc.NewConn(l.pc)
	l.conn.Mode = core.ModeActiveProducer

	l.pc.OnICECandidate(func(c *pion.ICECandidate) {
		if c == nil {
			return
		}
		s := "a=" + c.ToJSON().Candidate
		l.mu.Lock()
		l.mine = append(l.mine, s)
		sent := l.offer != ""
		l.mu.Unlock()
		if sent {
			_ = l.sendCandidate(s)
		}
	})
	l.pc.OnTrack(l.track)
	l.pc.OnConnectionStateChange(func(s pion.PeerConnectionState) {
		switch s {
		case pion.PeerConnectionStateConnected:
			if p, err := l.pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair(); err == nil && p != nil {
				l.via.Store(fmt.Sprintf("%s %s", p.Remote.Typ, p.Remote.Address))
			}
			if !l.hevc && (l.cam.Skill.WebRTC&(1<<5)) != 0 {
				go l.Resolution()
			}
		case pion.PeerConnectionStateFailed, pion.PeerConnectionStateClosed:
			l.close(errStopped)
		}
	})
	if l.hevc {
		if err = l.dataChannel(); err != nil {
			return err
		}
	}

	// Zvuk mora biti prvi, inače kamera vrati neispravan odgovor.
	offer, err := l.conn.CreateOffer([]*core.Media{
		{Kind: core.KindAudio, Direction: core.DirectionSendRecv},
		{Kind: core.KindVideo, Direction: core.DirectionRecvonly},
	})
	if err != nil {
		return err
	}
	l.hub.attach(l.sid, func(typ string, msg json.RawMessage) { go l.signal(typ, msg) })
	l.mu.Lock()
	l.offer = reExtmap.ReplaceAllString(offer, "") // kamera prima najviše 8 KB
	l.mu.Unlock()
	return nil
}

func (l *Live) sendOffer() {
	typ := l.typ
	switch typ {
	case 2:
		typ = 0
	case 4:
		typ = 1
	}
	l.mu.Lock()
	offer, mine := l.offer, append([]string(nil), l.mine...)
	l.mu.Unlock()
	ices := l.cam.RawIces
	if len(ices) == 0 {
		ices = json.RawMessage("[]")
	}
	err := l.hub.Send(l.cam, l.sid, 302, "offer", "", map[string]any{
		"mode": "webrtc", "sdp": offer, "stream_type": typ, "auth": l.cam.Auth,
		"datachannel_enable": l.hevc, "token": ices, "replay": map[string]any{"is_replay": 0},
	})
	if err != nil {
		return
	}
	for _, c := range mine {
		_ = l.sendCandidate(c)
	}
}

func (l *Live) sendCandidate(c string) error {
	return l.hub.Send(l.cam, l.sid, 302, "candidate", "", map[string]any{"mode": "webrtc", "candidate": c})
}

// Resolution ponovo traži isti kvalitet slike; kamera to broji kao aktivnog gledaoca.
func (l *Live) Resolution() {
	v := 0
	if l.typ == 4 {
		v = 1
	}
	_ = l.hub.Send(l.cam, l.sid, 312, "resolution", newSID(), map[string]any{"mode": "webrtc", "cmdValue": v})
}

func (l *Live) signal(typ string, msg json.RawMessage) {
	switch typ {
	case "answer":
		var m struct {
			SDP string `json:"sdp"`
		}
		if json.Unmarshal(msg, &m) != nil || m.SDP == "" {
			return
		}
		l.mu.Lock()
		if l.answered {
			l.mu.Unlock()
			return
		}
		l.answered = true
		l.mu.Unlock()
		if err := l.pc.SetRemoteDescription(pion.SessionDescription{Type: pion.SDPTypePranswer, SDP: m.SDP}); err != nil {
			l.close(err)
			return
		}
		if err := l.conn.SetAnswer(m.SDP); err != nil {
			l.close(err)
			return
		}
		l.mu.Lock()
		early := l.theirs
		l.theirs = nil
		l.mu.Unlock()
		for _, c := range early {
			_ = l.conn.AddCandidate(c)
		}
	case "candidate":
		var m struct {
			Candidate string `json:"candidate"`
		}
		if json.Unmarshal(msg, &m) != nil {
			return
		}
		c := strings.TrimSpace(strings.TrimPrefix(m.Candidate, "a="))
		if c == "" {
			return
		}
		l.mu.Lock()
		if !l.answered || l.pc.RemoteDescription() == nil {
			l.theirs = append(l.theirs, c)
			l.mu.Unlock()
			return
		}
		l.mu.Unlock()
		_ = l.conn.AddCandidate(c)
	case "disconnect":
		var m struct {
			Code int    `json:"sdk_code"`
			Info string `json:"info"`
		}
		_ = json.Unmarshal(msg, &m)
		if m.Code == 12 || m.Info == "refused" {
			l.close(errBusy)
		} else {
			l.close(errStopped)
		}
	}
}

func (l *Live) keyframe() {
	if s := l.ssrc.Load(); s != 0 {
		_ = l.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: s}})
	}
}

func (l *Live) track(remote *pion.TrackRemote, recv *pion.RTPReceiver) {
	go func() { // izvještaji kamere, trebaju za ispravne RTCP odgovore
		b := make([]byte, 1500)
		for {
			if _, _, err := recv.Read(b); err != nil {
				return
			}
		}
	}()
	video := remote.Kind() == pion.RTPCodecTypeVideo
	var feed func(*rtp.Packet)
	if video {
		l.ssrc.Store(uint32(remote.SSRC()))
		c := remote.Codec()
		feed = l.depay(strings.EqualFold(c.MimeType, pion.MimeTypeH265), c.SDPFmtpLine)
		l.keyframe()
	}
	for {
		b := make([]byte, 1600)
		n, _, err := remote.Read(b)
		if err != nil {
			return
		}
		if !video {
			continue
		}
		p := &rtp.Packet{}
		if p.Unmarshal(b[:n]) != nil || len(p.Payload) == 0 {
			continue
		}
		l.bytes.Add(int64(n))
		feed(p)
	}
}

// depay slaže RTP pakete u cijele slike i šalje ih dalje.
func (l *Live) depay(hevc bool, fmtp string) func(*rtp.Packet) {
	codec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, FmtpLine: fmtp}
	out := func(p *rtp.Packet) { l.picture(p.Payload, hevc) }
	var f core.HandlerFunc
	if hevc {
		codec.Name = core.CodecH265
		f = h265.RTPDepay(codec, out)
	} else {
		f = h264.RTPDepay(codec, out)
	}
	r := newReorder(f, l.gap)
	return func(p *rtp.Packet) {
		l.lastPkt.Store(time.Now().UnixNano())
		r.push(p)
	}
}

// gap: dio slike je izgubljen. Umjesto izlomljene slike nakratko stane i traži novu punu sliku.
// Ako kamera na taj zahtjev ne reaguje, slika ide dalje, jer bi čekanje smetalo više od mrlja.
func (l *Live) gap() {
	l.lost.Add(1)
	if l.broken.IsZero() && !l.deaf {
		l.broken = time.Now()
	}
	if time.Since(l.asked) > 400*time.Millisecond {
		l.asked = time.Now()
		go l.keyframe()
	}
}

func (l *Live) picture(avcc []byte, hevc bool) {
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
		if w, h := size(avcc, hevc); w > 0 {
			l.w, l.h = w, h
		} else if l.w == 0 { // nečitljivo zaglavlje: vjeruj onome što kaže server
			l.w, l.h = 640, 360
			for _, v := range l.cam.Skill.Videos {
				if v.StreamType == l.typ && v.Width > 0 && v.Height > 0 {
					l.w, l.h = v.Width, v.Height
				}
			}
		}
	}
	if l.w == 0 { // bez prve pune slike dekoder nema od čega početi
		return
	}
	if !l.broken.IsZero() {
		if !key && time.Since(l.broken) < 700*time.Millisecond {
			return
		}
		l.deaf = !key
		l.broken = time.Time{}
	}
	data := annexb.DecodeAVCC(avcc, true)
	l.frames.Add(1)
	l.firstOnce.Do(func() { close(l.first) })
	l.sink(l, Frame{Key: key, HEVC: hevc, W: l.w, H: l.h, Data: data, Micros: time.Now().UnixMicro()})
}

// size čita dimenzije iz SPS dijela pune slike.
func size(avcc []byte, hevc bool) (int, int) {
	for len(avcc) > 5 {
		n := int(binary.BigEndian.Uint32(avcc))
		if n <= 0 || n > len(avcc)-4 {
			return 0, 0
		}
		nal := avcc[4 : 4+n]
		if hevc && (nal[0]>>1)&0x3f == h265.NALUTypeSPS {
			if s := h265.DecodeSPS(nal); s != nil {
				w, h := s.Size()
				return int(w), int(h)
			}
		} else if !hevc && nal[0]&0x1f == h264.NALUTypeSPS {
			if s := h264.DecodeSPS(nal); s != nil {
				w, h := s.Size()
				return int(w), int(h)
			}
		}
		avcc = avcc[4+n:]
	}
	return 0, 0
}

// dataChannel je put kojim kamere s H265 šalju sliku.
func (l *Live) dataChannel() error {
	retr, ordered := uint16(5), true
	dc, err := l.pc.CreateDataChannel("fmp4Stream", &pion.DataChannelInit{MaxRetransmits: &retr, Ordered: &ordered})
	if err != nil {
		return err
	}
	l.dc = dc
	say := func(typ, msg string) {
		b, _ := json.Marshal(map[string]string{"type": typ, "msg": msg})
		_ = dc.Send(b)
	}
	dc.OnOpen(func() { say("codec", "") })
	dc.OnClose(func() { l.close(errStopped) })
	dc.OnMessage(func(m pion.DataChannelMessage) {
		if !m.IsString {
			p := &rtp.Packet{}
			if p.Unmarshal(m.Data) != nil {
				return
			}
			l.dcMu.Lock()
			f, id := l.dcRecv, l.dcVideo
			l.dcMu.Unlock()
			if f != nil && p.SSRC == id && len(p.Payload) > 0 {
				l.bytes.Add(int64(len(m.Data)))
				f(p)
			}
			return
		}
		var t struct{ Type, Msg string }
		if json.Unmarshal(m.Data, &t) != nil {
			return
		}
		switch t.Type {
		case "codec":
			say("start", "frame")
		case "recv":
			var r struct {
				Video struct {
					SSRC uint32 `json:"ssrc"`
				} `json:"video"`
			}
			if json.Unmarshal([]byte(t.Msg), &r) != nil {
				return
			}
			f := l.depay(true, "")
			l.dcMu.Lock()
			l.dcVideo, l.dcRecv = r.Video.SSRC, f
			l.dcMu.Unlock()
			say("complete", "")
		}
	})
	return nil
}
