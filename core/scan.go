// Traženje Dahua kamera na kućnoj mreži.
//
// Dahua uređaji na UDP portu 37810 odgovaraju na upit „ko si" bez ikakve prijave; tako ih
// nalazi i zvanični ConfigTool. Uređaj koji na to ćuti nađe se po otvorenom RTSP portu.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const dhPort = 37810

var dhGroup = netip.MustParseAddr("239.255.255.251")

// Device je uređaj nađen na mreži.
type Device struct {
	IP       string `json:"ip"`
	Name     string `json:"name"`
	Model    string `json:"model,omitempty"`
	Serial   string `json:"serial,omitempty"`
	Class    string `json:"class,omitempty"` // IPC, NVR, SD…
	HTTP     int    `json:"http,omitempty"`
	Channels int    `json:"ch"`
	Local    int    `json:"-"`               // koliko je kanala na samom uređaju, bez mrežnih
	Other    bool   `json:"other,omitempty"` // adresa nije iz mreže u kojoj je TV
	Fresh    bool   `json:"fresh,omitempty"` // još nema šifru, treba je prvo podesiti
}

// dhProbe je upit iza zaglavlja od 32 bajta; na goli JSON uređaji ne odgovaraju.
func dhProbe() []byte {
	body := []byte(`{"method":"DHDiscover.search","params":{"mac":"","uni":1}}`)
	b := make([]byte, 32, 32+len(body))
	b[0] = 32
	copy(b[4:], "DHIP")
	binary.LittleEndian.PutUint32(b[16:], uint32(len(body)))
	binary.LittleEndian.PutUint32(b[24:], uint32(len(body)))
	return append(b, body...)
}

func dhParse(b []byte, from netip.Addr) (d Device, ok bool) {
	i := bytes.IndexByte(b, '{')
	if i < 0 {
		return d, false
	}
	var m struct {
		Params struct {
			Info map[string]any `json:"deviceInfo"`
		} `json:"params"`
	}
	if json.NewDecoder(bytes.NewReader(b[i:])).Decode(&m) != nil || m.Params.Info == nil {
		return d, false
	}
	str := func(k string) string { s, _ := m.Params.Info[k].(string); return strings.TrimSpace(s) }
	num := func(k string) int { f, _ := m.Params.Info[k].(float64); return int(f) }
	d = Device{IP: from.String(), Model: str("DeviceType"), Serial: str("SerialNo"), Class: str("DeviceClass"),
		HTTP: num("HttpPort"), Channels: num("VideoInputChannels") + num("RemoteVideoInputChannels"),
		Local: num("VideoInputChannels"), Fresh: num("Init")&3 == 1}
	if !from.IsValid() || from.IsMulticast() {
		four, _ := m.Params.Info["IPv4Address"].(map[string]any)
		d.IP, _ = four["IPAddress"].(string)
	}
	d.Name = deviceName(str("MachineName"), d.Model, d.Serial)
	return d, d.IP != ""
}

// deviceName: vlasnikovo ime ako ga je dao, inače model. Tvorničko ime je često serijski broj.
func deviceName(machine, model, serial string) string {
	if machine != "" && !strings.EqualFold(machine, serial) && !dullName(machine) {
		return machine
	}
	if model != "" && !dullName(model) {
		return model
	}
	return "Dahua kamera"
}

func dullName(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	switch strings.TrimRight(s, " 0123456789") {
	case "", "ipc", "ip camera", "ipcamera", "ip ptz camera", "camera", "cam", "channel", "kanal", "nvr", "xvr", "dvr", "hcvr", "ip dome", "private", "通道":
		return true
	}
	return false
}

func dhListen(ip netip.Addr, port int) *net.UDPConn {
	host := ip.String()
	lc := net.ListenConfig{}
	if port != 0 { // odgovori koji idu svima u grupi stižu na stalni port
		host = "0.0.0.0"
		lc.Control = func(_, _ string, c syscall.RawConn) error {
			return c.Control(func(fd uintptr) {
				const reusePort = 0xf
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, reusePort, 1)
				_ = syscall.SetsockoptIPMreq(int(fd), syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP,
					&syscall.IPMreq{Multiaddr: dhGroup.As4(), Interface: ip.As4()})
			})
		}
	}
	c, err := lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil
	}
	return c.(*net.UDPConn)
}

// hosts nabraja adrese mreže osim adrese TV-a; veliku mrežu svede na okolinu TV-a.
func hosts(n netip.Prefix) []netip.Addr {
	if n.Bits() < 23 {
		n = netip.PrefixFrom(n.Addr(), 24)
	}
	var all []netip.Addr
	for a := n.Masked().Addr(); n.Contains(a); a = a.Next() {
		all = append(all, a)
	}
	if len(all) > 2 { // bez adrese mreže i adrese „svima"
		all = all[1 : len(all)-1]
	}
	for i, a := range all {
		if a == n.Addr() {
			return append(all[:i:i], all[i+1:]...)
		}
	}
	return all
}

func broadcast(n netip.Prefix) netip.Addr {
	a := n.Addr().As4()
	v := binary.BigEndian.Uint32(a[:]) | (1<<(32-n.Bits()) - 1)
	binary.BigEndian.PutUint32(a[:], v)
	return netip.AddrFrom4(a)
}

// discover pita sve uređaje na mreži i javlja one koji odgovore, dok traje ctx.
func discover(ctx context.Context, n netip.Prefix, got func(Device)) {
	var socks []*net.UDPConn
	for _, port := range []int{0, dhPort} {
		if c := dhListen(n.Addr(), port); c != nil {
			socks = append(socks, c)
			go func() {
				b := make([]byte, 64<<10)
				for {
					k, from, err := c.ReadFromUDPAddrPort(b)
					if errors.Is(err, net.ErrClosed) {
						return
					} else if err != nil {
						continue
					}
					ip := from.Addr().Unmap()
					if ip == broadcast(n) { // odgovor preko mosta: vrijedi adresa koju uređaj sam navodi
						ip = netip.Addr{}
					}
					if d, ok := dhParse(b[:k], ip); ok {
						if a, err := netip.ParseAddr(d.IP); err == nil {
							d.Other = !n.Contains(a)
						}
						got(d)
					}
				}
			}()
		}
	}
	defer func() {
		for _, c := range socks {
			c.Close()
		}
	}()
	if len(socks) == 0 {
		return
	}
	probe := dhProbe()
	send := func(c *net.UDPConn, to netip.Addr) {
		_, _ = c.WriteToUDPAddrPort(probe, netip.AddrPortFrom(to, dhPort))
	}
	everyone := func() {
		for _, c := range socks {
			send(c, dhGroup)
			send(c, netip.AddrFrom4([4]byte{255, 255, 255, 255}))
			send(c, broadcast(n))
		}
	}
	everyone()
	// Ruteri često ne prosljeđuju ovakve poruke između kabla i Wi-Fi-ja: pitaj i svakog posebno.
	list := hosts(n)
	for round := 0; ctx.Err() == nil; round++ {
		if round < 2 {
			for _, a := range list {
				send(socks[0], a)
				time.Sleep(3 * time.Millisecond)
				if ctx.Err() != nil {
					return
				}
			}
		}
		sleep(ctx, time.Duration(min(round+1, 5))*time.Second)
		everyone()
	}
}

// ---------- RTSP bez prijave ----------

type rtspInfo struct {
	code          int
	realm, server string
	digest        bool
}

func (r rtspInfo) dahua() bool {
	return strings.HasPrefix(r.realm, "Login to ") || strings.HasPrefix(r.server, "Rtsp Server/")
}

// rtspAsk pita za sliku bez šifre: po odgovoru se vidi čija je kamera i traži li prijavu.
func rtspAsk(ctx context.Context, host string, port int, wait time.Duration) (r rtspInfo, err error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d := net.Dialer{Timeout: wait}
	c, err := d.DialContext(ctx, "tcp4", addr)
	if err != nil {
		return r, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	_, err = fmt.Fprintf(c, "DESCRIBE rtsp://%s/cam/realmonitor?channel=1&subtype=1 RTSP/1.0\r\nCSeq: 1\r\nUser-Agent: %s\r\nAccept: application/sdp\r\n\r\n", addr, agent)
	if err != nil {
		return r, err
	}
	tp := textproto.NewReader(bufio.NewReader(c))
	line, err := tp.ReadLine()
	if err != nil {
		return r, err
	}
	if f := strings.Fields(line); len(f) > 1 && strings.HasPrefix(f[0], "RTSP/") {
		r.code, _ = strconv.Atoi(f[1])
	}
	h, _ := tp.ReadMIMEHeader()
	r.server = h.Get("Server")
	for _, v := range h.Values("Www-Authenticate") {
		if strings.HasPrefix(v, "Digest") {
			r.digest = true
		}
		if _, s, ok := strings.Cut(v, `realm="`); ok && r.realm == "" {
			r.realm, _, _ = strings.Cut(s, `"`)
		}
	}
	return r, nil
}

// ---------- cijela pretraga ----------

// Scan traži kamere dok je otvoren ekran za dodavanje.
type Scan struct {
	log func(string, ...any)
	out func([]Device, bool) // cijela lista i traje li još prva pretraga

	mu   sync.Mutex
	list []Device
	seen map[string]bool // sve adrese koje su se javile; isti uređaj ih može imati više
	busy bool
}

func (s *Scan) add(d Device) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	s.seen[d.IP] = true
	for i, o := range s.list {
		same := o.Serial != "" && o.Serial == d.Serial || o.IP == d.IP && (o.Serial == "" || d.Serial == "")
		if !same {
			continue
		}
		better := d.Serial != "" && (o.Serial == "" || o.Other && !d.Other || o.IP == d.IP)
		if better && o != d {
			s.list[i] = d
			s.tell()
		}
		return
	}
	s.list = append(s.list, d)
	s.log("nađeno: %s %s na %s", d.Class, d.Name, d.IP)
	s.tell()
}

func (s *Scan) tell() { s.out(append([]Device{}, s.list...), s.busy) } // pod s.mu

func (s *Scan) has(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[ip]
}

func (s *Scan) find(ip string) Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.list {
		if d.IP == ip {
			return d
		}
	}
	return Device{IP: ip}
}

func (s *Scan) Run(ctx context.Context, nets []netip.Prefix) {
	s.mu.Lock()
	s.busy = true
	s.tell()
	s.mu.Unlock()
	var all sync.WaitGroup
	for _, n := range nets {
		go discover(ctx, n, s.add)
		all.Add(1)
		go func() {
			defer all.Done()
			sleep(ctx, 2*time.Second)
			s.ports(ctx, n)
		}()
	}
	all.Wait()
	if ctx.Err() == nil {
		s.mu.Lock()
		s.busy = false
		s.tell()
		s.mu.Unlock()
	}
}

// ports provjeri RTSP port na adresama koje se nisu same javile.
func (s *Scan) ports(ctx context.Context, n netip.Prefix) {
	slots := make(chan struct{}, 40)
	var all sync.WaitGroup
	for _, a := range hosts(n) {
		ip := a.String()
		if ctx.Err() != nil {
			break
		}
		if s.has(ip) {
			continue
		}
		slots <- struct{}{}
		all.Add(1)
		go func() {
			defer all.Done()
			defer func() { <-slots }()
			r, err := rtspAsk(ctx, ip, 554, 900*time.Millisecond)
			if err != nil || r.code == 0 {
				return
			}
			if r.dahua() {
				s.add(Device{IP: ip, Name: "Dahua kamera", Channels: 1})
			} else {
				s.log("kamera druge marke na %s (%s %s)", ip, r.realm, r.server)
			}
		}()
	}
	all.Wait()
}

// follow nađe novu adresu uređaja po serijskom broju, kad mu je ruter promijeni.
func follow(ctx context.Context, nets []netip.Prefix, serial string) string {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	got := make(chan string, 1)
	for _, n := range nets {
		go discover(ctx, n, func(d Device) {
			if d.Serial == serial && !d.Other {
				select {
				case got <- d.IP:
				default:
				}
			}
		})
	}
	select {
	case ip := <-got:
		return ip
	case <-ctx.Done():
		return ""
	}
}
