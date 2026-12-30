// Drži sliku stalno živom: prijava, buđenje, održavanje budnosti i ponovno spajanje.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// Kamera na bateriji zaspi čim zaključi da je niko ne gleda, i to usred prikaza.
// Budnost se zato održava u fazama, od najlakše prema najtežoj. Prvi put se kreće od
// faze 2 (sve poruke), pa se spušta dok slika drži; najlakša faza koja radi se pamti.
const (
	stageWake   = 0 // poruka za buđenje svakih 8 s
	stageRes    = 1 // + ponovljen zahtjev za kvalitet slike
	stagePTZ    = 2 // + prazna komanda „stani s okretanjem"
	stageRelay  = 3 // + nova veza prije nego stara zaspi
	beatEvery   = 8 * time.Second
	frozenAfter = 4 * time.Second
	trialFor    = 90 * time.Second // toliko slika mora držati da se proba lakša faza
	tooShort    = 50 * time.Second // kraće od ovoga znači da je kamera sama zaspala
)

type Manager struct {
	out *Out

	mu      sync.Mutex
	cam     *Cam
	acc     *Account // samo za Tuya kamere
	dev     string
	web     *rpc // samo za Dahua kamere, za okretanje
	nets    []netip.Prefix
	quality string
	want    bool
	stage   int
	known   bool      // faza je već isprobana na ovoj kameri
	good    int       // zadnja faza koja je držala, -1 dok se ne zna
	trial   time.Time // od kad traje trenutna faza
	relay   time.Duration
	cancel  context.CancelFunc
	done    chan struct{}

	sinkMu       sync.Mutex
	active, next *Live
	swap         chan *Live
	vw, vh       int
	dw, dh       int
	vhevc        bool
	key          func() // traži punu sliku od Dahua kamere

	ptz      chan string
	beatFail atomic.Int32 // koliko je praznih komandi zaredom odbijeno
}

func NewManager(out *Out) *Manager {
	m := &Manager{out: out, quality: "sd", good: -1, relay: 10 * time.Second, swap: make(chan *Live, 1), ptz: make(chan string, 8)}
	go m.ptzLoop()
	return m
}

func (m *Manager) log(format string, a ...any) {
	m.out.Event("log", "t", time.Now().Unix(), "m", fmt.Sprintf(format, a...))
}

func (m *Manager) state(s, msg string) { m.out.Event("state", "s", s, "msg", msg) }

// Set mijenja postavke i po potrebi ponovo pokreće prikaz.
func (m *Manager) Set(f func()) {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f()
	if !m.want || m.cam == nil {
		m.state("off", "")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.done = cancel, make(chan struct{})
	if m.cam.Kind == kindDahua {
		go m.watch(ctx, m.done, m.cam, m.quality)
	} else {
		go m.loop(ctx, m.done, m.acc, m.dev, m.quality)
	}
}

// Nets javi nove adrese TV-a, npr. kad se Wi-Fi spoji poslije paljenja.
func (m *Manager) Nets(n []netip.Prefix) {
	m.mu.Lock()
	m.nets = n
	m.mu.Unlock()
}

// Use bira kameru. Zove se unutar Set.
func (m *Manager) Use(c *Cam, nets []netip.Prefix) {
	m.cam, m.acc, m.dev, m.web, m.nets = c, nil, "", nil, nets
	switch {
	case c == nil:
	case c.Kind == kindDahua:
		m.web = newRPC(c.Host, c.HTTP, c.User, c.Pass)
	default:
		m.acc, m.dev = NewAccount(c.Region, c.User, c.Pass), c.ID
		m.stage, m.known, m.good = min(max(c.Stage, 0), stageRelay), c.Known, -1
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (m *Manager) loop(ctx context.Context, done chan struct{}, acc *Account, dev, q string) {
	defer close(done)
	var hub *Hub
	var cam *Camera
	defer func() { hub.Close() }()
	fails, short, denied := 0, 0, 0

	failed := func(err error) {
		if ctx.Err() != nil {
			return
		}
		var bad errLogin
		if errors.As(err, &bad) {
			denied++
			m.log("prijava odbijena: %v", err)
			m.state("error", err.Error())
			if denied >= 3 { // ne nabrajaj pogrešne prijave, račun se može zaključati
				<-ctx.Done()
				return
			}
			sleep(ctx, 15*time.Minute)
			return
		}
		fails++
		wait := time.Second << min(fails, 5)
		m.log("greška: %v (opet za %d s)", err, int(wait.Seconds()))
		m.state("retry", err.Error())
		sleep(ctx, wait)
	}

	for ctx.Err() == nil {
		if !hub.Alive() {
			hub.Close()
			hub = nil
			if fails == 0 {
				m.state("login", "")
			}
			h, err := OpenHub(ctx, acc)
			if err != nil {
				failed(err)
				continue
			}
			hub, denied = h, 0
			m.log("prijavljen na server")
		}
		if cam == nil || time.Since(cam.loaded) > 20*time.Minute {
			c, err := acc.Camera(ctx, dev, newSID())
			if err != nil {
				failed(err)
				continue
			}
			if cam == nil {
				typ, hevc := c.stream(q)
				m.log("kamera: baterija=%v okretanje=%v stream=%d h265=%v", c.lowPower(), c.PTZ, typ, hevc)
				for _, v := range c.Skill.Videos {
					m.log("nudi %dx%d (stream %d, kodek %d)", v.Width, v.Height, v.StreamType, v.CodecType)
				}
				m.out.Event("cam", "ptz", c.PTZ, "battery", c.lowPower())
				m.begin(c)
			}
			cam = c
		}
		if fails == 0 {
			m.state("wake", "")
		}
		t0 := time.Now()
		life, err := m.play(ctx, hub, cam, q, func(l *Live) {
			fails = 0
			m.log("slika za %.1f s, %dx%d, %s, faza %d", time.Since(t0).Seconds(), l.w, l.h, l.Via(), m.getStage())
			m.state("live", "")
		})
		if ctx.Err() != nil {
			return
		}
		if life == 0 {
			cam = nil
			failed(err)
			continue
		}
		m.log("slika stala nakon %d s: %v", int(life.Seconds()), err)
		m.state("stall", "")
		if cam.lowPower() {
			short = m.judge(cam, life, short)
		}
		if life < 3*time.Second {
			sleep(ctx, 2*time.Second)
		}
	}
}

func (m *Manager) getStage() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stage
}

// has kaže da li kamera uopšte podržava poruke te faze.
func (c *Camera) has(stage int) bool {
	switch stage {
	case stageRes:
		return c.Skill.WebRTC&(1<<5) != 0
	case stagePTZ:
		return c.PTZ
	}
	return true
}

func (m *Manager) setStage(n int) { // pod m.mu
	m.stage, m.trial = n, time.Now()
	how := "proba"
	if m.known {
		how = "zapamćena"
	}
	m.log("faza %d, %s", n, how)
	m.out.Event("save", "id", m.dev, "set", map[string]any{"stage": n, "known": m.known})
}

// begin postavi početnu fazu za kameru koja još nije isprobana.
func (m *Manager) begin(cam *Camera) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.known && m.stage < stageRelay {
		m.stage = stagePTZ
		for !cam.has(m.stage) {
			m.stage--
		}
	}
	m.trial = time.Now()
}

// ease proba lakšu fazu kad trenutna dovoljno dugo drži sliku.
func (m *Manager) ease(cam *Camera) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.known || time.Since(m.trial) < trialFor {
		return
	}
	m.good = m.stage
	n := m.stage - 1
	if m.stage == stageRelay {
		n = -1 // do nje se došlo jer ostale ne drže
	}
	for n > 0 && !cam.has(n) {
		n--
	}
	if n < 0 {
		m.known = true
		m.setStage(m.stage)
		return
	}
	m.setStage(n)
}

// judge poslije prekida odluči da li je faza bila preslaba. Vraća broj kratkih prikaza zaredom.
func (m *Manager) judge(cam *Camera, life time.Duration, short int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.known && m.good >= 0 && time.Since(m.trial) < trialFor { // lakša faza nije izdržala
		m.known = true
		m.setStage(m.good)
		return 0
	}
	if life >= tooShort {
		return 0
	}
	if short++; short < 2 || m.stage >= stageRelay {
		return short
	}
	n := m.stage + 1
	for !cam.has(n) {
		n++
	}
	if n == stageRelay {
		m.relay = min(max(life-6*time.Second, 6*time.Second), 40*time.Second)
	}
	m.setStage(n)
	return 0
}

// play drži jedan prikaz dok slika ne stane i vraća koliko je slika trajala.
func (m *Manager) play(ctx context.Context, hub *Hub, cam *Camera, q string, live func(*Live)) (time.Duration, error) {
	awake := make(chan struct{}, 1)
	hub.onAwake(func() {
		select {
		case awake <- struct{}{}:
		default:
		}
	})
	defer hub.onAwake(nil)
	select {
	case <-m.swap:
	default:
	}

	cur := NewLive(hub, cam, q, m.frame)
	var next *Live
	m.sinks(cur, nil)
	defer func() {
		m.sinks(nil, nil)
		cur.Close()
		if next != nil {
			next.Close()
		}
	}()
	if err := cur.Open(ctx, awake); err != nil {
		return 0, err
	}
	live(cur)

	start, since := time.Now(), time.Now()
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	beat := time.NewTicker(beatEvery)
	defer beat.Stop()
	stat := time.NewTicker(10 * time.Second)
	defer stat.Stop()
	nextErr := make(chan error, 1)
	m.mu.Lock()
	relay := m.relay
	m.mu.Unlock()
	var frames, bytes int64
	frozen := false
	died := cur.done

	for {
		select {
		case <-ctx.Done():
			return time.Since(start), ctx.Err()

		case <-died:
			if next == nil {
				return time.Since(start), cur.err
			}
			died = nil // čeka se nova veza koja je već u toku
			frozen = true
			m.state("stall", "")

		case <-beat.C:
			if cam.lowPower() {
				m.beat(hub, cam, cur)
			}

		case l := <-m.swap:
			old := cur
			cur, next, since = l, nil, time.Now()
			died = cur.done
			frames, bytes = 0, 0
			old.Close()
			if frozen {
				frozen = false
				m.state("live", "")
			}

		case err := <-nextErr:
			if err != nil && next != nil {
				m.log("rezervna veza nije uspjela: %v", err)
				next = nil
				m.sinks(cur, nil)
				if frozen {
					return time.Since(start), err
				}
				since = time.Now().Add(-relay / 2)
			}

		case <-tick.C:
			if idle := cur.Idle(); idle > frozenAfter && !frozen {
				if next == nil {
					return time.Since(start) - idle, errStopped
				}
				frozen = true
				m.state("stall", "")
			}
			if next == nil && cam.lowPower() && m.getStage() >= stageRelay && time.Since(since) > relay {
				n := NewLive(hub, cam, q, m.frame)
				next = n
				m.sinks(cur, n)
				go func() { nextErr <- n.Open(ctx, nil) }()
			}

		case <-stat.C:
			f, b := cur.frames.Load(), cur.bytes.Load()
			m.out.Event("stat", "fps", float64(f-frames)/10, "kbps", (b-bytes)*8/10000,
				"lost", cur.lost.Load(), "live", int(time.Since(start).Seconds()), "stage", m.getStage(), "via", cur.Via(), "w", cur.w, "h", cur.h)
			frames, bytes = f, b
			if cam.lowPower() && !frozen {
				m.ease(cam)
			}
		}
	}
}

// beat kameri kaže da je neko još gleda.
func (m *Manager) beat(hub *Hub, cam *Camera, cur *Live) {
	stage := m.getStage()
	go func() {
		_ = hub.Wake(cam)
		if stage >= stageRes && cam.has(stageRes) {
			cur.Resolution()
		}
	}()
	if stage >= stagePTZ && cam.PTZ && m.beatFail.Load() < 3 {
		select {
		case m.ptz <- "beat":
		default:
		}
	}
}

func (m *Manager) sinks(active, next *Live) {
	m.sinkMu.Lock()
	m.active, m.next = active, next
	m.sinkMu.Unlock()
}

func (m *Manager) frame(l *Live, f Frame) {
	m.sinkMu.Lock()
	defer m.sinkMu.Unlock()
	if l == m.next && f.Key {
		m.active, m.next = l, nil
		select {
		case m.swap <- l:
		default:
		}
	}
	if l != m.active {
		return
	}
	m.show(f)
}

// show šalje sliku aplikaciji; prije toga javi novu veličinu ili omjer. Zove se pod m.sinkMu.
func (m *Manager) show(f Frame) {
	if f.DW == 0 {
		f.DW, f.DH = f.W, f.H
	}
	if f.W != m.vw || f.H != m.vh || f.HEVC != m.vhevc {
		m.vw, m.vh, m.vhevc, m.dw, m.dh = f.W, f.H, f.HEVC, f.DW, f.DH
		m.out.Event("video", "w", f.W, "h", f.H, "dw", f.DW, "dh", f.DH, "hevc", f.HEVC)
	} else if f.DW != m.dw || f.DH != m.dh {
		m.dw, m.dh = f.DW, f.DH
		m.out.Event("aspect", "dw", f.DW, "dh", f.DH)
	}
	m.out.Video(f)
}

// seen je veličina zadnje slike.
func (m *Manager) seen() (int, int) {
	m.sinkMu.Lock()
	defer m.sinkMu.Unlock()
	return m.vw, m.vh
}

func (m *Manager) setKey(f func()) {
	m.sinkMu.Lock()
	m.key = f
	m.sinkMu.Unlock()
}

// Keyframe traži punu sliku, npr. kad se dekoder tek upalio.
func (m *Manager) Keyframe() {
	m.sinkMu.Lock()
	l, key := m.active, m.key
	m.sinkMu.Unlock()
	if key != nil {
		go key()
	} else if l != nil && l.pc != nil {
		l.keyframe()
	}
}

func (m *Manager) PTZ(dir string) {
	select {
	case m.ptz <- dir:
	default:
	}
}

func (m *Manager) isDahua() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.web != nil
}

func (m *Manager) ptzLoop() {
	moving, last := false, ""
	var began time.Time
	guard := time.NewTimer(time.Hour)
	send := func(dir string) error {
		m.mu.Lock()
		cam, acc, web := m.cam, m.acc, m.web
		m.mu.Unlock()
		if cam == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if web != nil { // Dahua traži da se zaustavi baš onaj smjer koji je pokrenut
			if dir != "" {
				last = dir
				return web.turn(ctx, cam.Ch-1, dir, true)
			}
			return web.turn(ctx, cam.Ch-1, last, false)
		}
		return acc.PTZ(ctx, cam.ID, dir)
	}
	tell := func(dir string, err error) {
		if err != nil {
			m.log("okretanje %q: %v", dir, err)
			m.out.Event("ptz", "ok", false, "msg", err.Error())
		} else if dir != "" {
			m.out.Event("ptz", "ok", true, "msg", "")
		}
	}
	for {
		select {
		case dir := <-m.ptz:
			switch {
			case dir == "ready": // otvoren je puni ekran: prijavi se unaprijed
				last = ""
				if m.isDahua() {
					_ = send("")
				}
			case dir == "beat":
				if moving {
					break
				}
				if err := send(""); err == nil {
					m.beatFail.Store(0)
				} else if m.beatFail.Add(1) == 3 {
					m.log("kamera ne prima praznu komandu za okretanje: %v", err)
				}
			case dir != "":
				tell(dir, send(dir))
				moving, began = true, time.Now()
				guard.Reset(8 * time.Second)
			case moving:
				if d := 300*time.Millisecond - time.Since(began); d > 0 {
					time.Sleep(d)
				}
				tell("", send(""))
				moving = false
			}
		case <-guard.C: // ako „stani" nikad ne stigne
			if moving {
				tell("", send(""))
				moving = false
			}
		}
	}
}
