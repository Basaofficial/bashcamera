#!/bin/bash
# Proba na emulatoru Android TV-a, s lažnom kamerom na računaru domaćinu.
set -x
OUT=$PWD/out; mkdir -p "$OUT"
P=com.basa.bashcamera
shot() { sleep "${2:-1}"; adb exec-out screencap -p > "$OUT/$1.png"; }
key() { for k in "$@"; do adb shell input keyevent "$k"; sleep 0.4; done; }

/tmp/fake -video test.h264 -rule wake -idle 15 -cap 100 -boot 4 -host 10.0.2.2 > "$OUT/kamera.log" 2>&1 &
adb wait-for-device
adb shell settings put global window_animation_scale 0
adb install -r "$1"
adb logcat -c

# 1. prvi ekran: povezivanje telefonom
adb shell am start -W -n $P/.MainActivity --es api http://10.0.2.2:8787
shot 1-povezivanje 6
# 2. prijava daljinskim: pogrešna pa ispravna lozinka
key DPAD_CENTER; sleep 1
adb shell input text 'test@primjer.ba'; key ENTER; sleep 1; adb shell input text 'pogresna'; key BACK
shot 2-prijava 1
key DPAD_DOWN DPAD_CENTER; shot 3-pogresna 4
adb shell am force-stop $P; sleep 1

# 3. spremljen nalog, bez dozvole za prozor
PASS=$(printf 'tajna#1' | md5sum | cut -d' ' -f1)
adb shell am start -W -n $P/.MainActivity --es api http://10.0.2.2:8787 --es user test@primjer.ba --es pass "$PASS" --es dev bf0000testcam
shot 4-dozvola 4
adb shell am force-stop $P
adb shell appops set $P SYSTEM_ALERT_WINDOW allow; sleep 1
adb shell am start -W -n $P/.MainActivity --es api http://10.0.2.2:8787
shot 5-budjenje 3
shot 6-uzivo 12
# položaj i veličina
key DPAD_DOWN DPAD_CENTER; shot 7-dolje-lijevo 2
key DPAD_CENTER DPAD_DOWN DPAD_CENTER; shot 8-gore-lijevo-velika 2
# puni ekran i okretanje
key DPAD_DOWN DPAD_DOWN DPAD_CENTER; shot 9-puni 3
adb shell input keyevent --longpress DPAD_LEFT; sleep 1; key DPAD_UP; sleep 1
key BACK; sleep 2
# dijagnostika
key DPAD_DOWN DPAD_DOWN DPAD_CENTER; shot 10-dijagnostika 12
# prozor preko drugih aplikacija
adb shell am start -a android.settings.SETTINGS; shot 11-preko-postavki 4
key HOME; shot 12-preko-pocetne 4
sleep 45; shot 13-poslije-minute 1
adb shell dumpsys meminfo $P | head -40 > "$OUT/memorija.txt"
adb shell ps -A -o PID,RSS,NAME | grep -E "bashcam" >> "$OUT/memorija.txt"
# pripravnost: kamera smije zaspati, a slika se vrati kad se TV upali
key SLEEP; sleep 25; key WAKEUP; shot 14-poslije-pripravnosti 12
adb shell dumpsys window windows | tee "$OUT/prozori-svi.txt" | grep -A3 -i "bash camera" | head -20 > "$OUT/prozor.txt"
# TV bez dozvole za prozor: isti prozor kroz pristupačnost
adb shell am force-stop $P
adb shell appops set $P SYSTEM_ALERT_WINDOW deny
adb shell settings put secure enabled_accessibility_services $P/$P.AccessService
adb shell settings put secure accessibility_enabled 1
shot 15-kroz-pristupacnost 14
adb shell settings delete secure enabled_accessibility_services
# poslije ažuriranja se prozor sam vrati, bez otvaranja aplikacije
adb shell appops set $P SYSTEM_ALERT_WINDOW allow
adb install -r "$1"; shot 16-poslije-azuriranja 16
adb logcat -d > "$OUT/logcat-sve.txt"
rm -f "$OUT/prozori-svi.txt"
grep -E "BashCamera|AndroidRuntime|FATAL|c2.android|OMX.google" "$OUT/logcat-sve.txt" > "$OUT/logcat.txt"
tail -40 "$OUT/kamera.log"; cat "$OUT/logcat.txt" | tail -60
true
