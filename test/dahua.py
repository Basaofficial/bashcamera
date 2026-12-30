"""Pokrene jezgro protiv lažne Dahua kamere i provjeri cijeli put: pretraga, prijava, slika, prekidi.

python3 test/dahua.py JEZGRO LAŽNA MALA.h264 VELIKA.h265 ADRESA/24 [PROBE...]
"""
import json, os, struct, subprocess, sys, threading, time, urllib.parse, urllib.request

core, fake, small, big, net = sys.argv[1:6]
only = sys.argv[6:]
me = net.split("/")[0]
GOOD = "Tajna@#1/%2?"


class Fake:
    def __init__(self, *args, rtsp=8554, web=8880, wait=True):
        cmd = [fake, "-dahua", "-video", small, "-big", big, "-rtsp", ":%d" % rtsp, "-web", ":%d" % web if web else "", *args]
        self.web, self.log = web, []
        self.p = subprocess.Popen(cmd, stderr=subprocess.PIPE, text=True)
        threading.Thread(target=lambda: [self.log.append(s.strip()) for s in self.p.stderr], daemon=True).start()
        time.sleep(0.4)

    def test(self, what, v=""):
        urllib.request.urlopen("http://127.0.0.1:%d/test/%s?v=%s" % (self.web, what, urllib.parse.quote(v))).read()

    def count(self, text):
        return sum(text in s for s in self.log)

    def close(self):
        self.p.kill()
        self.p.wait()


class Core:
    def __init__(self):
        self.p = subprocess.Popen([core], stdin=subprocess.PIPE, stdout=subprocess.PIPE, env=dict(os.environ, BASHCAM_HURRY="1"))
        self.events, self.frames, self.t0 = [], [], time.time()
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        while len(h := self.p.stdout.read(5)) == 5:
            b = self.p.stdout.read(struct.unpack(">I", h[1:])[0])
            now = time.time() - self.t0
            if h[0] == 1:
                e = json.loads(b)
                e["at"] = round(now, 2)
                self.events.append(e)
                if os.environ.get("V") and e["ev"] not in ("stat",):
                    print("    %6.2f %s" % (now, json.dumps(e, ensure_ascii=False)[:300]))
            else:
                self.frames.append((now, b[0], len(b)))

    def send(self, cmd, **k):
        self.p.stdin.write((json.dumps(dict(k, cmd=cmd)) + "\n").encode())
        self.p.stdin.flush()

    def wait(self, ev, secs=10, since=0, ok=lambda e: True):
        end = time.time() + secs
        while time.time() < end:
            for e in self.events[since:]:
                if e["ev"] == ev and ok(e):
                    return e
            time.sleep(0.02)
        raise AssertionError("nema događaja %s za %d s" % (ev, secs))

    def login(self, host, password=GOOD, user="admin"):
        n = len(self.events)
        self.send("login", kind="dahua", host=host, user=user, **{"pass": password})
        return self.wait("login", 25, n)

    def add(self, host, pick=0):
        """Prijava, izbor i prikaz, kako to radi aplikacija."""
        e = self.login(host)
        assert e["ok"], e
        n = len(self.events)
        self.send("pick", dev=e["cams"][pick]["id"])
        a = self.wait("added", 5, n)
        cam = next(c for c in a["cams"] if c["id"] == a["id"])
        return cam

    def show(self, cam, q="sd"):
        n = len(self.events)
        self.send("camera", cam=cam, q=q, on=True, nets=[net])
        self.wait("state", 15, n, lambda e: e["s"] == "live")

    def gaps(self, over=1.0, since=0.0):
        f = [x[0] for x in self.frames if x[0] >= since]
        return [(round(a, 1), round(b - a, 1)) for a, b in zip(f, f[1:]) if b - a > over]

    def now(self):
        return time.time() - self.t0

    def close(self):
        self.p.stdin.close()
        self.p.wait(8)


def find():
    """Kamera se sama javi na upit, s imenom i brojem kanala."""
    f, c = Fake(), Core()
    try:
        c.send("setup", on=True, nets=[net])
        e = c.wait("found", 6, ok=lambda e: e["cams"])
        d = e["cams"][0]
        assert (d["ip"], d["name"], d["serial"], d["http"], d["ch"]) == (me, "Dvorište", "9F0E2B1PAK00042", 8880, 1), d
        assert not d.get("other") and not d.get("fresh"), d
        s = c.wait("setup", 2)
        assert me in s["url"] and len(s["qr"]) > 20
        end = c.wait("found", 25, ok=lambda e: not e["busy"])
        assert len(end["cams"]) == 1, end
        return "nađena za %.2f s, pretraga gotova za %.1f s" % (e["at"], end["at"])
    finally:
        c.close(); f.close()


def group():
    """Neke kamere odgovore svima u grupi, ne onome ko je pitao."""
    f, c = Fake("-multi"), Core()
    try:
        c.send("setup", on=True, nets=[net])
        d = c.wait("found", 8, ok=lambda e: e["cams"])["cams"][0]
        assert d["ip"] == me and d["serial"], d
        return "nađena " + d["name"]
    finally:
        c.close(); f.close()


def silent():
    """Kamera kojoj je javljanje isključeno nađe se po RTSP portu."""
    f, c = Fake("-mute", rtsp=554), Core()
    try:
        c.send("setup", on=True, nets=["127.0.0.1/29"])  # lažna kamera ovdje sjedi na svim adresama osim naše
        e = c.wait("found", 25, ok=lambda e: not e["busy"])
        assert [(d["ip"], d["name"]) for d in e["cams"]] and all(d["name"] == "Dahua kamera" for d in e["cams"]), e
        assert f.count("POGREŠNA") == 0, "pretraga ne smije trošiti pokušaje prijave"
        return "nađeno %d za %.1f s" % (len(e["cams"]), e["at"])
    finally:
        c.close(); f.close()


def login():
    """Pogrešna šifra košta tačno jedan pokušaj i kaže koliko ih je ostalo; zaključan nalog kaže koliko čekati."""
    f, c = Fake("-lock", "90"), Core()
    try:
        e = c.login(me + ":8554")
        assert e["ok"] and e["cams"] == [{"id": "9F0E2B1PAK00042#1", "name": "Dvorište"}], e
        for left in (4, 3, 2, 1):
            e = c.login(me, "pogrešna")
            assert not e["ok"] and "Ostalo pokušaja: %d" % left in e["msg"], e
        assert f.count("POGREŠNA") == 4, f.log
        e = c.login(me, "pogrešna")
        assert "zaključala nalog" in e["msg"] and "2 min" in e["msg"], e
        e = c.login(me)
        assert not e["ok"] and "zaključala" in e["msg"], e
        return e["msg"]
    finally:
        c.close(); f.close()


def picture():
    """Mala slika se prikazuje u omjeru velike; prekid veze, tišina i okretanje."""
    f, c = Fake(), Core()
    try:
        cam = c.add(me)
        assert cam["ptz"] and cam["rtsp"] == 8554 and cam["http"] == 8880, cam
        t = c.now()
        c.show(cam)
        first = c.frames[0][0] - t
        v = c.wait("video", 2)
        assert (v["w"], v["h"], v["dw"], v["dh"], v["hevc"]) == (704, 576, 1024, 576, False), v
        assert c.wait("save", 5)["set"]["ratio"] == 1.778
        assert c.frames[0][1] & 1, "prva slika mora biti puna"
        time.sleep(4)
        c.send("ptz", dir="ready"); time.sleep(0.6)
        c.send("ptz", dir="LEFT"); time.sleep(0.8)
        c.send("ptz", dir=""); time.sleep(0.5)
        turns = [s.split("dahua: ")[1] for s in f.log if "ptz." in s]
        assert turns == ["ptz.start Left kanal 0", "ptz.stop Left kanal 0"], turns
        assert not c.gaps(), c.gaps()
        t = c.now(); f.test("drop"); time.sleep(5)
        drop = c.gaps(since=t - 1)
        assert len(drop) == 1 and drop[0][1] < 3.5, drop
        t = c.now(); f.test("freeze", "8"); time.sleep(14)
        cold = c.gaps(since=t - 1)
        assert len(cold) == 1 and cold[0][1] < 13, cold
        assert f.count("POGREŠNA") == 0
        return "prva slika za %.1f s, poslije prekida %.1f s, poslije tišine %.1f s" % (first, drop[0][1], cold[0][1])
    finally:
        c.close(); f.close()


def sharp():
    """Oštra slika je H265 1920×1080."""
    f, c = Fake(), Core()
    try:
        cam = c.add(me)
        c.show(cam, "hd")
        v = c.wait("video", 3)
        assert (v["w"], v["h"], v["dw"], v["dh"], v["hevc"]) == (1920, 1080, 1920, 1080, True), v
        n = len(c.events)
        time.sleep(3)
        t = c.now()
        c.send("quality", q="sd")
        v = c.wait("video", 8, n)
        assert (v["w"], v["h"], v["dw"]) == (704, 576, 1024), v
        time.sleep(1)
        return "prelaz na malu sliku za %.1f s" % (v["at"] - t)
    finally:
        c.close(); f.close()


def recorder():
    """Snimač: kanali s imenima, prazan kanal se ne nudi, okretanje ide na pravi kanal."""
    f, c = Fake("-ch", "4", "-model", "NVR4104-4KS2", "-name", "Snimac"), Core()
    try:
        e = c.login(me)
        names = [x["name"] for x in e["cams"]]
        assert names == ["Ulaz", "Garaža", "Bašta"], e
        cam = c.add(me, 2)
        assert cam["ch"] == 4 and cam["name"] == "Bašta", cam
        c.show(cam)
        c.send("ptz", dir="UP"); time.sleep(0.6); c.send("ptz", dir=""); time.sleep(0.6)
        assert f.count("ptz.start Up kanal 3") == 1, f.log
        return ", ".join(names)
    finally:
        c.close(); f.close()


def changed():
    """Kad se šifra na kameri promijeni, app stane prije nego što zaključa nalog."""
    f, c = Fake(), Core()
    try:
        cam = c.add(me)
        c.show(cam)
        f.test("pass", "nova")
        c.wait("state", 10, ok=lambda e: e["s"] == "retry" and "šifru" in e["msg"])
        e = c.wait("state", 10, ok=lambda e: e["s"] == "error")
        assert c.wait("save", 10, ok=lambda e: e["set"].get("bad"))
        for _ in range(3):
            c.send("ptz", dir="LEFT"); time.sleep(0.4); c.send("ptz", dir=""); time.sleep(0.4)
        time.sleep(4)
        assert f.count("POGREŠNA") == 4, f.log  # tri puta slika i jednom okretanje, manje od pet
        return e["msg"]
    finally:
        c.close(); f.close()


def nosmall():
    """Kamera bez male slike: prelazi na veliku, i pri prijavi i u prikazu."""
    f, c = Fake("-nosub"), Core()
    try:
        c.show(c.add(me))
        v = c.wait("video", 3)
        assert (v["w"], v["h"]) == (1920, 1080), v
        return "%dx%d" % (v["w"], v["h"])
    finally:
        c.close(); f.close()


def plain():
    """Kamera bez web prijave: provjera ide preko RTSP-a, adresa je upisana rukom."""
    f, c = Fake("-mute", web=0), Core()
    try:
        e = c.login(me + ":8554", "pogrešna")
        assert not e["ok"] and e["msg"].startswith("Korisnik ili šifra"), e
        assert f.count("POGREŠNA") == 1, f.log
        cam = c.add(me + ":8554")
        assert cam["name"] == "Dahua kamera" and cam["id"] == me + "#1", cam
        c.show(cam)
        e = c.login(me + ":8555")
        assert not e["ok"] and "isključen RTSP" in e["msg"], e
        return cam["name"]
    finally:
        c.close(); f.close()


def moved():
    """Ruter je kameri dao drugu adresu: app je nađe po serijskom broju."""
    f, c = Fake(rtsp=8554), Core()
    try:
        cam = c.add(me)
        cam["host"] = me.rsplit(".", 1)[0] + ".77"  # adresa koju je imala jučer
        c.send("camera", cam=cam, q="sd", on=True, nets=[net])
        s = c.wait("save", 60, ok=lambda e: "host" in e["set"])
        assert s["set"]["host"] == me and s["serial"] == cam["serial"], s
        c.wait("state", 40, ok=lambda e: e["s"] == "live")
        return "nova adresa za %.0f s" % s["at"]
    finally:
        c.close(); f.close()


ALL = [find, group, silent, login, picture, sharp, recorder, changed, nosmall, plain, moved]
bad = 0
for t in ALL:
    if only and t.__name__ not in only:
        continue
    try:
        print("OK   %-9s %s" % (t.__name__, t()), flush=True)
    except AssertionError as e:
        bad += 1
        print("PALO %-9s %s" % (t.__name__, str(e)[:900]), flush=True)
sys.exit(1 if bad else 0)
