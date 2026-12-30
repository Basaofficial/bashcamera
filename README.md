# Bash Camera

Kamera uvijek u ćošku televizora, preko svega što gledaš, kao obična slika bez okvira.

Radi s Dahua kamerama i snimačima na kućnoj mreži i s kamerama iz aplikacije LSC Smart Connect (Tuya).

`BashCamera.apk` ide na Android TV / Google TV (Android 5.0+). Na kameri se ništa ne mijenja.

**Dahua**

1. Otvori Bash Camera na TV-u. Sama nađe Dahua kamere na mreži na kojoj je i TV.
2. Izaberi kameru i upiši korisnika i šifru, daljinskim ili na telefonu preko QR koda.
3. Dozvoli prikaz preko drugih aplikacija.

**LSC Smart Connect**: na istom ekranu izaberi „LSC Smart Connect" i prijavi se nalogom iz te aplikacije. Baterijska kamera mora stalno biti na punjaču.

Puni ekran: strelice na daljinskom okreću kameru (ako se može okretati), OK prelazi na sljedeću spremljenu kameru.

Ako TV nema dozvolu „prikaz preko drugih aplikacija", može i s računara:

```
adb shell appops set com.basa.bashcamera SYSTEM_ALERT_WINDOW allow
```

## Kako radi

- `core/` je jezgro u Gou (`libbashcam.so`).
  - Dahua: pretraga preko UDP porta 37810 (kao ConfigTool), a za kamere koje na to ćute provjera RTSP porta. Prijava ide kao na web stranici kamere, slika preko RTSP-a. Pogrešna šifra se ne ponavlja u krug, jer kamera poslije nekoliko promašaja zaključa nalog. Kad ruter kameri promijeni adresu, app je nađe po serijskom broju.
  - LSC: prijava na Tuya nalog, buđenje kamere, WebRTC i ponovno spajanje. Baterijska kamera zaspi i usred prikaza, pa je jezgro održava budnom i samo je probudi kad ipak zaspi.
- Šifra Dahua kamere stoji u podacima aplikacije na TV-u i ide samo kameri.
- `app/` je Android dio: prozor preko drugih aplikacija, puni ekran i postavke.
- `core/fake` su lažna Dahua i lažna LSC kamera za testove, `test/dahua.py` i `test/drive.py` provjeravaju jezgro, a `test/tv.sh` cijelu aplikaciju na emulatoru Android TV-a.

RTSP i rad s Tuya kamerama preuzeti su iz projekta [go2rtc](https://github.com/AlexxIT/go2rtc) (MIT, © 2022 Alexey Khit). Kako se Dahua uređaji javljaju i prijavljuju opisali su [rroller/dahua](https://github.com/rroller/dahua) i [DahuaConsole](https://github.com/mcw0/DahuaConsole) (oba MIT). Koriste se i [Pion WebRTC](https://github.com/pion/webrtc) (MIT), [Paho MQTT](https://github.com/eclipse/paho.mqtt.golang) (EPL 2.0), [go-qrcode](https://github.com/skip2/go-qrcode) (MIT) i [TweetNaCl.js](https://github.com/dchest/tweetnacl-js) (javno vlasništvo).
