"""Pokrene jezgro protiv lažne kamere i mjeri zastoje u slici.

python3 test/drive.py JEZGRO SEKUNDI [POČETNA_FAZA] [NAJVIŠE_ZASTOJA]
"""
import hashlib, json, os, struct, subprocess, sys, threading, time

exe, secs = sys.argv[1], float(sys.argv[2])
stage = int(sys.argv[3]) if len(sys.argv) > 3 else 0
allowed = int(sys.argv[4]) if len(sys.argv) > 4 else 99
env = dict(os.environ, BASHCAM_API=os.environ.get("API", "http://127.0.0.1:8787"))
p = subprocess.Popen([exe], stdin=subprocess.PIPE, stdout=subprocess.PIPE, env=env)


def send(**k):
    p.stdin.write((json.dumps(k) + "\n").encode())
    p.stdin.flush()


t0, frames, ptz = time.time(), [], []
dump = open(os.environ["DUMP"], "wb") if "DUMP" in os.environ else None  # za provjeru slike s ffmpeg


def read():
    while len(h := p.stdout.read(5)) == 5:
        n = struct.unpack(">I", h[1:])[0]
        b, now = p.stdout.read(n), time.time() - t0
        if h[0] == 1:
            e = json.loads(b)
            if e["ev"] == "ptz":
                ptz.append(e["ok"])
            if e["ev"] != "stat":
                print("%6.1f %s" % (now, json.dumps(e, ensure_ascii=False)), flush=True)
        else:
            frames.append((now, b[0]))
            if dump:
                dump.write(b[9:])


threading.Thread(target=read, daemon=True).start()
send(cmd="camera", q="sd", on=True, cam={"id": "bf0000testcam", "kind": "tuya", "region": "eu-central", "user": "test@primjer.ba",
                                         "stage": stage, "pass": hashlib.md5(b"tajna#1").hexdigest()})
time.sleep(secs)
send(cmd="ptz", dir="LEFT")
time.sleep(0.8)
send(cmd="ptz", dir="")
time.sleep(0.6)
p.stdin.close()
p.wait(8)
gaps = [(round(a[0], 1), round(b[0] - a[0], 1)) for a, b in zip(frames, frames[1:]) if b[0] - a[0] > 1]
print("slika:", len(frames), " prva:", round(frames[0][0], 1) if frames else None, " zastoji:", gaps, " okretanje:", ptz)
if not frames or len(gaps) > allowed or ptz != [True]:
    sys.exit("PALO")
