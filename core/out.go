// Izlaz prema aplikaciji: [vrsta 1 B][dužina 4 B][podaci] na standardni izlaz.
package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"time"
)

const (
	outEvent = 1 // JSON
	outVideo = 2 // [1 B: 1=puna slika, 2=H265][8 B: vrijeme µs][Annex B]
)

type packet struct {
	b   []byte
	ack chan struct{}
}

type Out struct {
	ch   chan packet
	skip bool // čeka se puna slika jer aplikacija ne stiže čitati
}

func NewOut(w io.Writer) *Out {
	o := &Out{ch: make(chan packet, 240)}
	go func() {
		for p := range o.ch {
			if p.ack != nil {
				close(p.ack)
				continue
			}
			if _, err := w.Write(p.b); err != nil {
				return
			}
		}
	}()
	return o
}

func pack(typ byte, head, data []byte) []byte {
	b := make([]byte, 5+len(head)+len(data))
	b[0] = typ
	binary.BigEndian.PutUint32(b[1:], uint32(len(head)+len(data)))
	copy(b[5:], head)
	copy(b[5+len(head):], data)
	return b
}

func (o *Out) Event(ev string, kv ...any) {
	m := map[string]any{"ev": ev}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	b, err := json.Marshal(m)
	if err == nil {
		o.ch <- packet{b: pack(outEvent, nil, b)}
	}
}

// Video se zove iz jedne niti. Kad aplikacija zaostane, preskače do sljedeće pune slike.
func (o *Out) Video(f Frame) {
	if len(o.ch) > 160 {
		o.skip = true
	}
	if o.skip {
		if !f.Key || len(o.ch) > 20 {
			return
		}
		o.skip = false
	}
	var h [9]byte
	if f.Key {
		h[0] |= 1
	}
	if f.HEVC {
		h[0] |= 2
	}
	binary.BigEndian.PutUint64(h[1:], uint64(f.Micros))
	select {
	case o.ch <- packet{b: pack(outVideo, h[:], f.Data)}:
	default:
		o.skip = true
	}
}

func (o *Out) Flush() {
	ack := make(chan struct{})
	select {
	case o.ch <- packet{ack: ack}:
		select {
		case <-ack:
		case <-time.After(time.Second):
		}
	case <-time.After(time.Second):
	}
}
