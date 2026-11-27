# WhatsApp Police (Android)

A minimal WhatsApp client for Android with the same dark glass look as Telegram Police.

- Links to your WhatsApp account with a **pairing code** (no QR scan): enter your phone number in the app, get an 8-character code, then on your phone go to WhatsApp > Settings > Linked devices > Link a device > Link with phone number instead.
- Private chats and groups, text messages in and out.
- Dark translucent glass theme over a background image you pick (Background button).
- Log out from the top bar to unlink the device.

Unofficial client, built on [whatsmeow](https://github.com/tulir/whatsmeow). Using it can get the linked number banned by WhatsApp - test with a number you do not care about.

## Build

GitHub Actions (`build-android` workflow) compiles the Go bridge (`wabridge/`, whatsmeow via gomobile) into an AAR, unpacks it into `app/wa/`, builds the APK, and publishes it to the `latest` release on manual dispatch.
