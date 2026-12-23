# RWC (任我存)

**A self-hosted home for your photos, recordings, documents and AI conversations, on computers you own.**

RWC backs up your phone to your own Mac or Windows PC, lets you browse everything from the desktop or the phone, and gives AI assistants controlled access to that data through the [Model Context Protocol](https://modelcontextprotocol.io) (MCP). Your files stay as ordinary files on your own drive.

> The app's interface is currently in Chinese only.

## Features

- **Phone backup** – photos and videos from iOS and Android to your own computer, with checksums, thumbnails, and an optional second copy on another drive.
- **Reaches home from anywhere** – the phone tries the local network first, then a peer-to-peer connection (WebRTC), then an HTTPS relay. No VPN or network setup on the phone.
- **Library** – timeline, albums, shared albums, map, and optional on-device face grouping on macOS.
- **Recordings** – record on the phone, back up automatically, and transcribe.
- **Documents and materials** – search documents by content; keep the images, video and audio you work with apart from personal photos.
- **AI access over MCP** – assistants can search photos, documents, recordings, calendars and notes. AI tools never delete or edit photos.
- **AI workbench** – run and follow Claude Code conversations on each of your computers, from the desktop or the phone.
- **Host mesh** – a private WireGuard-based network between your own computers.
- **Multiple users** – each person sees their own library by default.
- **Plugins** – backup is the core; features such as transcription, face recognition, document search and WeChat history import are built-in plugins that can be turned off.

## Architecture

```text
Phone app / desktop app (Flutter)
  ├─ Registry (Go): accounts, pairing, node discovery, P2P signaling, relay
  └─ Storage node (Go): backup, browsing, search, plugins, MCP
       phone transport: LAN → peer-to-peer (WebRTC) → HTTPS relay
```

| Directory | What it is |
|---|---|
| `app/` | Flutter client. Desktop (macOS, Windows) and phone (iOS, Android) from one codebase |
| `server/` | Storage node. The desktop app bundles it and starts it for you |
| `registry/` | Account, pairing and signaling service, usually run on a small public server |

## Requirements

- Go 1.26 or later
- Flutter 3.44 or later
- Xcode for macOS and iOS, Visual Studio with the C++ desktop workload for Windows, the Android SDK for Android
- `ffmpeg` and `ffprobe` on the `PATH` of the computer that stores the files, for video covers and playback conversion

## Build and run

The desktop app bundles the storage node, so build the node first.

**macOS**

```bash
cd server
go build -o ../app/server_binaries/rwc-server .
./cmd/rwc-vision/build.sh
cd ../app
flutter pub get
flutter run -d macos
```

`build-mac.sh` makes a signed release build and needs `DEVELOPER_ID` set to your signing identity.

**Windows**

```bat
build-windows.bat
```

**Phone**

```bash
cd app
flutter pub get
flutter run
```

To build for iOS, replace the bundle identifiers, team and provisioning profiles with your own.

**Storage node only**

```bash
cd server
go run .
```

## Run your own registry

There is no public registry to sign up with. The apps point to `registry.example.com`, so run your own before you build them:

```bash
cd registry
cp docker-compose.example.yml docker-compose.yml
export APP_KEY=your-app-key JWT_SECRET="$(openssl rand -hex 32)"
docker compose up -d --build
```

Put it behind HTTPS, with a proxy that sets `X-Forwarded-For`. Then point the clients at it:

- Address: replace `registry.example.com` in `app/lib/` and `server/`
- App key: replace `change-me-app-key` in `app/lib/services/` and `server/registry/client.go` to match `APP_KEY`

The app key only tells your apps from other callers. It ships inside the apps, so do not treat it as a secret.

Sign-in codes are sent by SMS through Tencent Cloud (`TENCENT_*` variables), to mainland China numbers. Without those variables, codes are printed to the registry's log, which is handy for development. Codes are limited per phone number, per address and per day (see `registry/database/sms_codes.go`).

## Configuration

The storage node reads `rwc-config.json`:

```json
{
  "data_dir": "./data",
  "port": 18081,
  "registry_url": "https://registry.example.com"
}
```

The node also stores its identity and account tokens in this file. Never commit or share a real one. Set `RWC_ENFORCE_AUTH=1` to refuse every request that has no credential; this is recommended for any node reachable from outside your home.

## Tests

```bash
(cd server && go test ./...)
(cd registry && go test ./...)
(cd app && flutter analyze && flutter test)
```

## Contributing

Issues and pull requests are welcome. Please keep these rules in mind:

- The core must work with every plugin turned off, and must not import plugins.
- Phone apps connect at the application layer only: no VPN or network extension.
- Never commit secrets, real configuration files or personal data.
- Run `gofmt` and `dart format`, and add focused tests for behavior you change.

## License

RWC is free software under the [GNU Affero General Public License v3.0](LICENSE). If you run a modified version as a network service, you must offer its source code to its users.

Third-party code in `server/vendor/` keeps its own licenses. WeChat, Claude, RustDesk and other names are trademarks of their respective owners. This project is not affiliated with or endorsed by them.
