// Spremljena kamera, onako kako je aplikacija pamti i šalje jezgru.
package main

import (
	"math"
	"net"
	"net/url"
	"strconv"
)

const (
	kindDahua = "dahua"
	kindTuya  = "tuya"
)

type Cam struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	User string `json:"user"`
	Pass string `json:"pass"` // za Tuya nalog samo MD5

	// Dahua
	Host   string  `json:"host,omitempty"`
	RTSP   int     `json:"rtsp,omitempty"`
	HTTP   int     `json:"http,omitempty"`
	Ch     int     `json:"ch,omitempty"` // kanal, od 1
	Serial string  `json:"serial,omitempty"`
	Model  string  `json:"model,omitempty"`
	Ratio  float64 `json:"ratio,omitempty"` // omjer velike slike
	PTZ    bool    `json:"ptz,omitempty"`

	// Tuya
	Region string `json:"region,omitempty"`
	Stage  int    `json:"stage,omitempty"`
	Known  bool   `json:"known,omitempty"`
}

// address je adresa toka; mala slika je subtype=1, velika subtype=0.
func (c *Cam) address(sub int) string {
	port := c.RTSP
	if port == 0 {
		port = 554
	}
	u := url.URL{
		Scheme:   "rtsp",
		User:     url.UserPassword(c.User, c.Pass),
		Host:     net.JoinHostPort(c.Host, strconv.Itoa(port)),
		Path:     "/cam/realmonitor",
		RawQuery: "channel=" + strconv.Itoa(max(c.Ch, 1)) + "&subtype=" + strconv.Itoa(sub),
	}
	return u.String()
}

// shape vraća dimenzije u kojima sliku treba prikazati. Mala slika s Dahua kamera je
// spljoštena (704×576 za kadar 16:9), pa se pravi omjer uzima s velike.
func (c *Cam) shape(w, h int) (int, int) {
	own := float64(w) / float64(h)
	if own > 1.7 && own < 1.8 {
		return w, h
	}
	r := c.Ratio
	if r == 0 {
		switch w {
		case 704, 352, 720:
			r = 16.0 / 9
		default:
			return w, h
		}
	}
	if math.Abs(own-r)/r < 0.03 {
		return w, h
	}
	return int(math.Round(float64(h) * r)), h
}
