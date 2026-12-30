// bashcam: jezgro aplikacije Bash Camera. Nađe kamere na mreži, prijavi se, drži sliku živom i šalje je aplikaciji.
//
// Ulaz su JSON komande, jedna po redu. Kad se ulaz zatvori, program se ugasi.
package main

import (
	"bufio"
	"encoding/json"
	"net/netip"
	"os"
	"runtime/debug"
)

type Cmd struct {
	Cmd  string         `json:"cmd"`
	Cam  *Cam           `json:"cam"`
	Kind string         `json:"kind"`
	Host string         `json:"host"`
	User string         `json:"user"`
	Pass string         `json:"pass"`
	Dev  string         `json:"dev"`
	Q    string         `json:"q"`
	Dir  string         `json:"dir"`
	Nets []netip.Prefix `json:"nets"` // adrese TV-a s dužinom mreže, npr. 192.168.1.20/24
	On   bool           `json:"on"`
	N    int            `json:"n"` // broj prijave, vraća se u odgovoru
}

func main() {
	debug.SetGCPercent(50)
	debug.SetMemoryLimit(96 << 20)

	out := NewOut(os.Stdout)
	m := NewManager(out)
	s := &Setup{m: m, out: out}
	out.Event("ready")

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 16<<10), 1<<20)
	for in.Scan() {
		var c Cmd
		if json.Unmarshal(in.Bytes(), &c) != nil {
			continue
		}
		switch c.Cmd {
		case "camera": // izabrana kamera; bez nje je sve ugašeno
			m.Set(func() {
				m.Use(c.Cam, c.Nets)
				if c.Q != "" {
					m.quality = c.Q
				}
				m.want = c.On
			})
		case "nets":
			m.Nets(c.Nets)
		case "play":
			m.Set(func() { m.want = c.On })
		case "quality":
			m.Set(func() { m.quality = c.Q })
		case "key":
			m.Keyframe()
		case "ptz":
			m.PTZ(c.Dir)
		case "setup":
			if c.On {
				s.Start(c.Nets)
			} else {
				s.Stop()
			}
		case "login": // upisano daljinskim na samom TV-u
			go func() {
				cams, err := s.Login(c.Kind, c.Host, c.User, c.Pass)
				msg := ""
				if err != nil {
					msg = human(c.Kind, err)
				}
				out.Event("login", "n", c.N, "ok", err == nil, "msg", msg, "cams", cams)
			}()
		case "pick":
			if err := s.Pick(c.Dev); err != nil {
				out.Event("login", "n", c.N, "ok", false, "msg", err.Error())
			}
		}
	}
	m.Set(func() { m.want = false })
	out.Flush()
}
