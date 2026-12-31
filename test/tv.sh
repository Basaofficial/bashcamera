#!/bin/bash
# Proba na emulatoru Android TV-a, s lažnom Dahua i lažnom LSC kamerom na računaru domaćinu.
set -x
OUT=$PWD/out; mkdir -p "$OUT"
P=com.basa.bashcamera
shot() { sleep "${2:-1}"; adb exec-out screencap -p > "$OUT/$1.png"; }
key() { for k in "$@"; do adb shell input keyevent "$k"; sleep 0.4; done; }
prefs() { adb shell run-as $P cat shared_prefs/bashcamera.xml; }

sudo sysctl -qw net.ipv4.ip_unprivileged_port_start=0
/tmp/fake -dahua -video mala.h264 -big velika.h264 -rtsp :554 -web :8880 -ch 4 -model NVR4104-4KS2 -name Snimac -dpass Tajna2026 -extra > "$OUT/dahua.log" 2>&1 &
/tmp/fake -video test.h264 -rule wake -idle 15 -cap 100 -boot 4 -host 10.0.2.2 > "$OUT/kamera.log" 2>&1 &
adb wait-for-device
adb shell settings put global window_animation_scale 0
adb install -r "$1"
adb logcat -c

# 1. prvi ekran sam nađe Dahua uređaj; izbor, pogrešna pa ispravna šifra, izbor kanala
adb shell am start -W -n $P/.MainActivity --es api http://10.0.2.2:8787
shot 1-pretraga 7
key DPAD_CENTER; shot 2-sifra 2
if [ "$(adb shell getprop ro.build.version.sdk | tr -d '\r')" -lt 30 ]; then # ovaj emulator je iza svog rutera: adresa se upisuje
  adb shell input text '10.0.2.2'; key ENTER ENTER
fi
adb shell input text 'pogresna'; key ENTER; shot 3-pogresna 4
for i in 1 2 3 4 5 6 7 8; do adb shell input keyevent DEL; done
adb shell input text 'Tajna2026'; key ENTER; shot 4-kanali 5
key DPAD_CENTER; shot 5-dozvola 3
adb shell am force-stop $P
adb shell appops set $P SYSTEM_ALERT_WINDOW allow; sleep 1
adb shell am start -W -n $P/.MainActivity
shot 6-dahua-uzivo 6
# prozirnost, veličina i položaj
key DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_CENTER DPAD_DOWN DPAD_CENTER DPAD_CENTER; shot 7-velika-prozirna 2
key DPAD_CENTER DPAD_CENTER DPAD_UP DPAD_CENTER DPAD_CENTER
# spremljene kamere: druga kamera pa puni ekran, oštra slika, okretanje i sljedeća kamera
key DPAD_UP DPAD_UP DPAD_CENTER; shot 8-kamere 2
key DPAD_DOWN DPAD_CENTER; sleep 3
key DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_CENTER; shot 9-puni-ostra 5
adb shell input keyevent --longpress DPAD_LEFT; sleep 1
key DPAD_CENTER; shot 10-sljedeca 1
key BACK; sleep 3
# prozor preko drugih aplikacija
adb shell am start -a android.settings.SETTINGS; shot 11-preko-postavki 4
key HOME; shot 12-preko-pocetne 4
adb shell dumpsys window windows | grep -A12 -i "bash camera" | head -40 > "$OUT/prozor.txt"
sleep 30; shot 13-poslije-pola-minute 1
adb shell dumpsys meminfo $P | head -40 > "$OUT/memorija.txt"
adb shell ps -A -o PID,RSS,NAME | grep -E "bashcam" >> "$OUT/memorija.txt"
# pripravnost: prikaz se zatvori, a slika se vrati kad se TV upali
key SLEEP; sleep 15; key WAKEUP; shot 14-poslije-pripravnosti 8
# prekid mreže s kamerom
curl -s http://127.0.0.1:8880/test/drop; shot 15-poslije-prekida 5
# dijagnostika
adb shell am start -n $P/.MainActivity; sleep 2
key DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_CENTER; shot 16-dijagnostika 11
# uklanjanje kamere dugim pritiskom
key BACK; sleep 2; key DPAD_DOWN DPAD_CENTER; sleep 2
adb shell input keyevent --longpress DPAD_CENTER; shot 16b-ukloni 1
key DPAD_CENTER; shot 16c-uklonjena 3
prefs > "$OUT/postavke.txt"

# 2. nadogradnja s verzije 1.0.7: stari zapis s LSC kamerom mora nastaviti raditi
adb shell am force-stop $P
PASS=$(printf 'tajna#1' | md5sum | cut -d' ' -f1)
cat > old.xml <<XML
<?xml version='1.0' encoding='utf-8' standalone='yes' ?>
<map>
    <string name="api">http://10.0.2.2:8787</string>
    <string name="region">eu-central</string>
    <string name="user">test@primjer.ba</string>
    <string name="pass">$PASS</string>
    <string name="dev">bf0000testcam</string>
    <string name="name">Outdoor Battery Solar PTZ Camera</string>
    <int name="stage" value="0" />
    <boolean name="known" value="true" />
    <int name="corner" value="1" />
</map>
XML
adb push old.xml /data/local/tmp/old.xml
adb shell "run-as $P cp /data/local/tmp/old.xml shared_prefs/bashcamera.xml"
adb shell am start -W -n $P/.MainActivity
shot 17-stara-lsc 16
prefs > "$OUT/postavke-lsc.txt"
# dodavanje LSC naloga na TV-u: s liste kamera do prijave
key DPAD_DOWN DPAD_CENTER DPAD_DOWN DPAD_CENTER; sleep 5
key DPAD_DOWN DPAD_DOWN DPAD_DOWN DPAD_CENTER; shot 18-lsc-prijava 2
# TV bez dozvole za prozor: isti prozor kroz pristupačnost
adb shell am force-stop $P
adb shell appops set $P SYSTEM_ALERT_WINDOW deny
adb shell settings put secure enabled_accessibility_services $P/$P.AccessService
adb shell settings put secure accessibility_enabled 1
shot 19-kroz-pristupacnost 14
adb shell settings delete secure enabled_accessibility_services
# poslije ažuriranja se prozor sam vrati, bez otvaranja aplikacije
adb shell appops set $P SYSTEM_ALERT_WINDOW allow
adb install -r "$1"; shot 20-poslije-azuriranja 16
adb logcat -d > "$OUT/logcat-sve.txt"
grep -E " BashCamera|AndroidRuntime|FATAL|ANR in" "$OUT/logcat-sve.txt" > "$OUT/logcat.txt"
tail -30 "$OUT/dahua.log"; tail -20 "$OUT/kamera.log"; tail -80 "$OUT/logcat.txt"
true
