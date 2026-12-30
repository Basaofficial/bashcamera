package main

import (
	"time"

	"github.com/pion/rtp"
)

// reorder vraća pakete u pravi red i kratko čeka one koji kasne (kamera ih na zahtjev ponovo pošalje).
type reorder struct {
	out  func(*rtp.Packet)
	lost func() // paket nije stigao ni nakon čekanja

	started bool
	next    uint16
	buf     map[uint16]*rtp.Packet
	since   time.Time
}

const reorderWait = 220 * time.Millisecond

func newReorder(out func(*rtp.Packet), lost func()) *reorder {
	return &reorder{out: out, lost: lost, buf: map[uint16]*rtp.Packet{}}
}

func (r *reorder) drain() {
	for p := r.buf[r.next]; p != nil; p = r.buf[r.next] {
		delete(r.buf, r.next)
		r.next++
		r.out(p)
	}
	if len(r.buf) == 0 {
		r.since = time.Time{}
	} else {
		r.since = time.Now()
	}
}

func (r *reorder) push(p *rtp.Packet) {
	seq := p.SequenceNumber
	d := int16(seq - r.next)
	switch {
	case !r.started, d > 3000, d < -3000: // početak ili skok u brojanju
		r.started = true
		clear(r.buf)
		r.next = seq + 1
		r.since = time.Time{}
		r.out(p)
		return
	case d < 0: // duplikat ili prekasno
		return
	case d == 0:
		r.next++
		r.out(p)
		r.drain()
		return
	}
	r.buf[seq] = p
	if r.since.IsZero() {
		r.since = time.Now()
	}
	if time.Since(r.since) < reorderWait && len(r.buf) < 600 {
		return
	}
	best := int16(32767)
	for s := range r.buf {
		best = min(best, int16(s-r.next))
	}
	r.next += uint16(best)
	r.lost()
	r.drain()
}
