// Veza za poruke (MQTT): buđenje kamere i dogovor o videu.
//
// Protokol je preuzet iz go2rtc (pkg/tuya, MIT, © 2022 Alexey Khit).
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type header struct {
	Type      string `json:"type"`
	From      string `json:"from"`
	To        string `json:"to"`
	SubDevID  string `json:"sub_dev_id"`
	SessionID string `json:"sessionid"`
	MotoID    string `json:"moto_id"`
	TID       string `json:"tid"`
	Seq       int    `json:"seq"`
	Rtx       int    `json:"rtx"`
}

type envelope struct {
	Protocol int    `json:"protocol"`
	Pv       string `json:"pv"`
	T        int64  `json:"t"`
	Data     struct {
		Header header          `json:"header"`
		Msg    json.RawMessage `json:"msg"`
	} `json:"data"`
}

type Hub struct {
	msid string
	cli  mqtt.Client

	mu    sync.Mutex
	on    map[string]func(typ string, msg json.RawMessage)
	awake func()
	topic string
}

func OpenHub(ctx context.Context, a *Account) (*Hub, error) {
	var r struct {
		Msid     string `json:"msid"`
		Password string `json:"password"`
	}
	if err := a.do(ctx, "/api/jarvis/mqtt", nil, &r); err != nil {
		return nil, err
	}
	if r.Msid == "" {
		return nil, errors.New("server nije dao vezu za poruke")
	}
	h := &Hub{msid: r.Msid, on: map[string]func(string, json.RawMessage){}}
	id := "web_" + r.Msid
	opts := mqtt.NewClientOptions().AddBroker(a.mqttURL).
		SetClientID(id).SetUsername(id).SetPassword(r.Password).
		SetAutoReconnect(true).SetMaxReconnectInterval(20 * time.Second).
		SetConnectTimeout(20 * time.Second).SetKeepAlive(45 * time.Second).SetPingTimeout(15 * time.Second).
		SetOrderMatters(true).
		SetOnConnectHandler(func(c mqtt.Client) {
			c.Subscribe("/av/u/"+h.msid, 1, h.message)
			h.mu.Lock()
			topic := h.topic
			h.mu.Unlock()
			if topic != "" {
				c.Subscribe(topic, 1, h.status)
			}
		})
	h.cli = mqtt.NewClient(opts)
	t := h.cli.Connect()
	select {
	case <-t.Done():
		if t.Error() != nil {
			return nil, t.Error()
		}
	case <-ctx.Done():
		h.Close()
		return nil, ctx.Err()
	case <-time.After(25 * time.Second):
		h.Close()
		return nil, errors.New("server za poruke se ne javlja")
	}
	return h, nil
}

func (h *Hub) Alive() bool { return h != nil && h.cli != nil && h.cli.IsConnectionOpen() }

func (h *Hub) Close() {
	if h != nil && h.cli != nil {
		h.cli.Disconnect(150)
	}
}

func (h *Hub) message(_ mqtt.Client, m mqtt.Message) {
	var e envelope
	if json.Unmarshal(m.Payload(), &e) != nil {
		return
	}
	h.mu.Lock()
	f := h.on[e.Data.Header.SessionID]
	h.mu.Unlock()
	if f != nil {
		f(e.Data.Header.Type, e.Data.Msg)
	}
}

// status prima stanje kamere; podatak 149 znači da se probudila.
func (h *Hub) status(_ mqtt.Client, m mqtt.Message) {
	var s struct {
		Protocol int `json:"protocol"`
		Data     struct {
			Dps map[string]any `json:"dps"`
		} `json:"data"`
	}
	if json.Unmarshal(m.Payload(), &s) != nil || s.Protocol != 4 {
		return
	}
	if on, _ := s.Data.Dps["149"].(bool); on {
		h.mu.Lock()
		f := h.awake
		h.mu.Unlock()
		if f != nil {
			go f()
		}
	}
}

func (h *Hub) attach(sid string, f func(string, json.RawMessage)) {
	h.mu.Lock()
	if f == nil {
		delete(h.on, sid)
	} else {
		h.on[sid] = f
	}
	h.mu.Unlock()
}

func (h *Hub) onAwake(f func()) {
	h.mu.Lock()
	h.awake = f
	h.mu.Unlock()
}

func (h *Hub) publish(topic string, payload []byte) error {
	t := h.cli.Publish(topic, 1, false, payload)
	if !t.WaitTimeout(8 * time.Second) {
		return errors.New("poruka nije otišla na vrijeme")
	}
	return t.Error()
}

// Wake budi kameru na bateriji. Dok je budna, ista poruka joj produžava budnost.
func (h *Hub) Wake(c *Camera) error {
	topic := "smart/decrypt/in/" + c.To
	h.mu.Lock()
	first := h.topic != topic
	h.topic = topic
	h.mu.Unlock()
	if first {
		h.cli.Subscribe(topic, 1, h.status)
	}
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], crc32.ChecksumIEEE([]byte(c.LocalKey)))
	return h.publish("m/w/"+c.ID, b[:])
}

func (h *Hub) Send(c *Camera, sid string, protocol int, typ, tid string, msg any) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	var e envelope
	e.Protocol, e.Pv, e.T = protocol, c.Protocol, time.Now().UnixMilli()
	e.Data.Header = header{Type: typ, From: h.msid, To: c.To, SubDevID: c.SubID, SessionID: sid, MotoID: c.MotoID, TID: tid}
	e.Data.Msg = raw
	b, err := json.Marshal(&e)
	if err != nil {
		return err
	}
	return h.publish("/av/moto/"+c.MotoID+"/u/"+c.To, b)
}
