// bashcam: jezgro aplikacije Bash Camera. Prijavi se na Tuya račun, drži kameru budnom i šalje sliku aplikaciji.
//
// Ulaz su JSON komande, jedna po redu. Kad se ulaz zatvori, program se ugasi.
package main

import (
	"bufio"
	"encoding/json"
	"os"
	"runtime/debug"
)

type Cmd struct {
	Cmd    string `json:"cmd"`
	Region string `json:"region"`
	User   string `json:"user"`
	Pass   string `json:"pass"`
	Dev    string `json:"dev"`
	Q      string `json:"q"`
	Dir    string `json:"dir"`
	IP     string `json:"ip"`
	Stage  int    `json:"stage"`
	Known  bool   `json:"known"`
	On     bool   `json:"on"`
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
		case "account": // spremljeni račun; prazan znači odjavu
			m.Set(func() {
				m.acc, m.dev = nil, ""
				if c.User != "" && c.Dev != "" {
					m.acc, m.dev = NewAccount(c.Region, c.User, c.Pass), c.Dev
				}
				if c.Q != "" {
					m.quality = c.Q
				}
				m.stage, m.known, m.good = min(max(c.Stage, 0), stageRelay), c.Known, -1
				m.want = c.On
			})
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
				s.Start(c.IP)
			} else {
				s.Stop()
			}
		case "login": // upisano daljinskim na samom TV-u
			go func() {
				cams, err := s.Login(c.User, c.Pass)
				msg := ""
				if err != nil {
					msg = human(err)
				}
				out.Event("login", "ok", err == nil, "msg", msg, "cams", cams)
			}()
		case "pick":
			if err := s.Pick(c.Dev); err != nil {
				out.Event("login", "ok", false, "msg", err.Error())
			}
		}
	}
	m.Set(func() { m.want = false })
	out.Flush()
}
