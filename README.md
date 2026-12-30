# Bash Camera

Kamera iz aplikacije LSC Smart Connect (Tuya) uvijek u ćošku televizora, preko svega što gledaš.

`BashCamera.apk` ide na Android TV / Google TV (Android 5.0+). Na kameri se ništa ne mijenja.

1. Otvori Bash Camera na TV-u i telefonom skeniraj QR kod.
2. Prijavi se nalogom iz aplikacije LSC Smart Connect.
3. Dozvoli prikaz preko drugih aplikacija.

Puni ekran: strelice na daljinskom okreću kameru. Baterijska kamera mora stalno biti na punjaču.

Ako TV nema dozvolu „prikaz preko drugih aplikacija", može i s računara:

```
adb shell appops set com.basa.bashcamera SYSTEM_ALERT_WINDOW allow
```

## Kako radi

- `core/` je jezgro u Gou (`libbashcam.so`): prijava na Tuya nalog, buđenje kamere, WebRTC i ponovno spajanje. Baterijska kamera zaspi i usred prikaza, pa je jezgro održava budnom i samo je probudi kad ipak zaspi.
- `app/` je Android dio: prozor preko drugih aplikacija, puni ekran i postavke.
- `core/fake` je lažni server i lažna kamera za testove, `test/tv.sh` je proba na emulatoru Android TV-a.

Rad s Tuya kamerama preuzet je iz projekta [go2rtc](https://github.com/AlexxIT/go2rtc) (MIT, © 2022 Alexey Khit). Koriste se i [Pion WebRTC](https://github.com/pion/webrtc) (MIT), [Paho MQTT](https://github.com/eclipse/paho.mqtt.golang) (EPL 2.0), [go-qrcode](https://github.com/skip2/go-qrcode) (MIT) i [TweetNaCl.js](https://github.com/dchest/tweetnacl-js) (javno vlasništvo).
