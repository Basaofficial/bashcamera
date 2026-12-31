package main

import (
	"encoding/json"
	"errors"
	"net/netip"
	"testing"
)

// Odgovor koji je zaista poslao Dahua VTO2000A (iz projekta rroller/dahua, MIT).
const vto = `{"mac":"3c:ef:8c:41:6c:ce","method":"client.notifyDevInfo","params":{"deviceInfo":{"AlarmInputChannels":8,"AlarmOutputChannels":0,"DeviceClass":"VTO","DeviceType":"VTO2000A","Find":"BC","HttpPort":80,"Init":150,"IPv4Address":{"IPAddress":"192.168.0.232","SubnetMask":"255.255.255.0","DefaultGateway":"192.168.0.4","DhcpEnable":false},"MachineName":"3C06520PAN00001","Manufacturer":"General","Port":37777,"RemoteVideoInputChannels":0,"SerialNo":"3C06520PAN00001","Vendor":"General","Version":"3.120.0000.0.R","VideoInputChannels":1,"VideoOutputChannels":16}}}`

func TestReply(t *testing.T) {
	head := append([]byte{32, 0, 0, 0, 'D', 'H', 'I', 'P'}, make([]byte, 24)...)
	d, ok := dhParse(append(append(head, vto...), 0, '\n'), netip.MustParseAddr("192.168.0.232"))
	want := Device{IP: "192.168.0.232", Name: "VTO2000A", Model: "VTO2000A", Serial: "3C06520PAN00001", Class: "VTO", HTTP: 80, Channels: 1, Local: 1}
	if !ok || d != want {
		t.Fatalf("%+v", d)
	}
	if d, _ = dhParse(append(head, vto...), dhGroup); d.IP != "192.168.0.232" {
		t.Fatalf("adresa iz odgovora svima: %+v", d)
	}
	if _, ok = dhParse(dhProbe(), netip.MustParseAddr("192.168.0.5")); ok {
		t.Fatal("tuđi upit nije kamera")
	}
}

// Odgovori pravih uređaja na prijavu (matlab22/vto2mqtt#1 i rroller/dahua).
func TestRefusal(t *testing.T) {
	for in, want := range map[string]error{
		`{"error":{"code":268632081,"message":""},"id":3,"params":{"remainLockSecond":133,"remainLoginTimes":0},"result":false,"session":516506726}`: errLocked{133},
		`{"error":{"code":268632085,"message":"Component error: password not valid!"},"id":3,"result":false}`:                                        errWrong{},
		`{"error":{"code":268632081,"message":"User locked!"},"id":2,"result":false}`:                                                                errLocked{},
	} {
		var r rpcReply
		if err := json.Unmarshal([]byte(in), &r); err != nil {
			t.Fatal(err)
		}
		if got := r.refusal(); got != want {
			t.Errorf("%v, a treba %v", got, want)
		}
	}
	if s := (errLocked{133}).Error(); s != "Kamera je zaključala nalog zbog previše pogrešnih pokušaja. Probaj opet za 3 min." {
		t.Error(s)
	}
}

func TestShape(t *testing.T) {
	for _, x := range []struct {
		w, h  int
		ratio float64
		dw    int
	}{
		{704, 576, 0, 1024},            // omjer velike još nije poznat
		{704, 576, 16.0 / 9, 1024},     // kadar 16:9
		{704, 480, 16.0 / 9, 853},      // NTSC
		{640, 480, 16.0 / 9, 853},      // VGA
		{704, 576, 4.0 / 3, 768},       // kamera 5 MP, 4:3
		{640, 480, 4.0 / 3, 640},       // već tačno
		{640, 360, 4.0 / 3, 640},       // mala slika je već široka
		{1280, 720, 0, 1280},           // ništa za ispravljati
		{576, 704, 1080.0 / 1920, 396}, // kamera okrenuta uspravno
	} {
		if w, h := (&Cam{Ratio: x.ratio}).shape(x.w, x.h); w != x.dw || h != x.h {
			t.Errorf("%dx%d uz omjer %.2f: %dx%d", x.w, x.h, x.ratio, w, h)
		}
	}
}

func TestHost(t *testing.T) {
	for _, x := range []struct {
		in, host    string
		web, stream int
	}{
		{" 192.168.1.108 ", "192.168.1.108", 0, 0},
		{"192.168.1.108:5554", "192.168.1.108", 0, 5554},
		{"192.168.1.108:80", "192.168.1.108", 80, 0},
		{"http://192.168.1.108/", "192.168.1.108", 0, 0},
		{"http://192.168.1.108:8081/index.html", "192.168.1.108", 8081, 0},
		{"https://192.168.1.108", "192.168.1.108", 443, 0},
		{"rtsp://admin:a@b@192.168.1.108:554/cam/realmonitor?channel=1", "192.168.1.108", 0, 554},
	} {
		if h, w, s, err := parseHost(x.in); h != x.host || w != x.web || s != x.stream || err != nil {
			t.Errorf("%q: %q %d %d %v", x.in, h, w, s, err)
		}
	}
	for _, in := range []string{"", "http://", "192.168.1.108:99999", "192.168.1 108"} {
		if _, _, _, err := parseHost(in); err == nil {
			t.Errorf("%q je prošlo", in)
		}
	}
}

func TestNets(t *testing.T) {
	if h := hosts(netip.MustParsePrefix("192.168.1.20/24")); len(h) != 253 || h[0].String() != "192.168.1.1" || h[252].String() != "192.168.1.254" {
		t.Error(len(h), h[0])
	}
	if h := hosts(netip.MustParsePrefix("10.0.5.20/8")); len(h) != 253 || h[0].String() != "10.0.5.1" {
		t.Error(len(h), h[0])
	}
	if b := broadcast(netip.MustParsePrefix("192.168.1.20/22")); b.String() != "192.168.3.255" {
		t.Error(b)
	}
}

func TestScanMerge(t *testing.T) {
	s := &Scan{log: func(string, ...any) {}, out: func([]Device, bool) {}}
	s.add(Device{IP: "192.168.1.5", Name: "Dahua kamera"})
	s.add(Device{IP: "192.168.1.5", Name: "IPC-X", Serial: "A"})
	s.add(Device{IP: "192.168.1.5", Name: "Dahua kamera"})
	s.add(Device{IP: "10.1.1.1", Name: "IPC-X", Serial: "A", Other: true})
	s.add(Device{IP: "192.168.1.9", Name: "IPC-X", Serial: "A"}) // ista kamera i preko druge adrese
	s.add(Device{IP: "192.168.1.5", Name: "druga na istoj adresi", Serial: "B"})
	if len(s.list) != 2 || s.list[0] != (Device{IP: "192.168.1.5", Name: "IPC-X", Serial: "A"}) {
		t.Errorf("%+v", s.list)
	}
	if !s.has("192.168.1.9") || s.has("192.168.1.10") {
		t.Error("druga adresa istog uređaja mora biti poznata")
	}
}

func TestMessages(t *testing.T) {
	if m := human(kindDahua, errors.New("connection reset by peer")); m != "Kamera nije odgovorila kako treba (connection reset by peer)." {
		t.Error(m)
	}
	if m := human(kindDahua, errRTSP); m != errRTSP.Error() {
		t.Error(m)
	}
}
