<div align="center">

<br/>
<br/>

<img src=".github/logo.png" alt="Takt app icon" width="200" />

### A Native YouTube Music Client

<br/>

[![Latest release](https://img.shields.io/github/v/release/miukyo/takt?style=for-the-badge&labelColor=0d1117)](https://github.com/miukyo/takt/releases/latest)
[![License](https://img.shields.io/github/license/miukyo/takt?style=for-the-badge&labelColor=0d1117)](https://github.com/miukyo/takt/blob/master/LICENSE)
<!-- [![Downloads](https://img.shields.io/github/downloads/miukyo/takt/total?style=for-the-badge&labelColor=0d1117)](https://github.com/miukyo/takt/releases) -->
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux%20%7C%20Android-24292f?style=for-the-badge&labelColor=0d1117)](#download)

<br/>

[**Download**](#download) · [**Features**](#features) · [**Build from Source**](#build) · [**Disclaimer**](#disclaimer) · [**License**](#license)

<br/>

</div>

> [!IMPORTANT]
> Takt is not affiliated with, endorsed by, or connected to YouTube, Google, or Spotify in any way. Use it at your own discretion.

---

<div align="center">

<img src=".github/banner.png" alt="Takt on desktop and Android" width="100%" />

<h1><a id="features"></a>Features</h1>

<table>
  <tr>
    <td width="50%" valign="top">

#### Playback & Library
- **YouTube Music** — search, browse, and stream songs, albums, artists, charts, moods, and genres.
- **Lossless audio** — FLAC playback powered by **[Monochrome](https://monochrome.st)**, with automatic YouTube Music fallback.
- **Google account sign-in** — access synced playlists, Liked Music, and listening history.
- **Local library** — favorites, playlists, recently played, albums, artists, and songs.
- **Queue controls** — shuffle, repeat, next/previous, volume, and mute.
- **Spotify integration** — connect Spotify, sync your library, and import public playlists into YouTube Music.

#### Connectivity
- **Discord Rich Presence** — configurable activity type and status display on desktop, with an optional "Listen on YT Music" button.
- **Automatic updates** — signed desktop updates and in-app Android APK updates delivered through GitHub Releases, with manual checks from the menu and Settings.
- **Local caches** — artwork and lyrics caches plus recent search history.

    </td>
    <td width="50%" valign="top">

#### Experience
- **Immersive Full View** — large artwork, synced lyrics, and a blurred cover backdrop.
- **Synced lyrics** — word- and line-synced lyrics with translations, romanization, and optional blur on unfocused lines.
- **Lyrics providers** — lrc.red, BetterLyrics, BiniLyrics, LyricsPlus, SimpMusic, Unison, LRCLIB, KuGou, Megalobiz, Genius, and YouTube Music fallback.
- **Themes** — light, dark, or follow the system appearance.

#### Native Cross-Platform Experience
- **Built with Go and MyGo** — fast native UI with no webview required.
- **Cross-platform** — Windows, macOS, Linux, and Android (phones & tablets).
- **Android mobile shell** — touch-first floating navigation, full-bleed Now Playing with swipe gestures, keep-screen-on lyrics, and USB/Bluetooth high-res audio output controls.
- **Keyboard shortcuts** — desktop menu accelerators for navigation, search, playback, and volume.

    </td>
  </tr>
</table>

</div>

---

<div align="center">

<h1><a id="download"></a>Download</h1>

<h3>Windows</h3>
<p><sub>Windows 10+</sub></p>
<p>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt-setup-0.1.7-amd64.exe"><img alt="Download the Windows x64 installer" src=".github/badges/windows-x64.svg"></a>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt-setup-0.1.7-arm64.exe"><img alt="Download the Windows ARM64 installer" src=".github/badges/windows-arm64.svg"></a>
</p>

<h3>macOS</h3>
<p><sub>macOS 15+ · unsigned, so you need to trust it on first launch</sub></p>
<p>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt-0.1.7-arm64.dmg"><img alt="Download the macOS DMG for Apple silicon" src=".github/badges/macos-apple-silicon.svg"></a>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt-0.1.7-amd64.dmg"><img alt="Download the macOS DMG for Intel" src=".github/badges/macos-intel.svg"></a>
</p>

<h3>Linux</h3>
<p><sub>.deb, .rpm, and .tar.gz</sub></p>
<p>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt_0.1.7_amd64.deb"><img alt="Download the Linux x64 .deb " src=".github/badges/linux-x64-deb.svg"></a>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt_0.1.7_arm64.deb"><img alt="Download the Linux arm64 .deb " src=".github/badges/linux-arm64-deb.svg"></a>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt-0.1.7-1.x86_64.rpm"><img alt="Download the Linux x64 .rpm " src=".github/badges/linux-x64-rpm.svg"></a>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt-0.1.7-1.aarch64.rpm"><img alt="Download the Linux arm64 .rpm " src=".github/badges/linux-arm64-rpm.svg"></a>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt-0.1.7-linux-amd64.tar.gz"><img alt="Download the Linux x64 .tar.gz " src=".github/badges/linux-x64-tar.svg"></a>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt-0.1.7-linux-arm64.tar.gz"><img alt="Download the Linux arm64 .tar.gz " src=".github/badges/linux-arm64-tar.svg"></a>
</p>
<br/>

<h3>Android</h3>
<p><sub>Android 8.0+, Most modern android are arm64, so you'll be fine.</sub></p>
<p>
  <a href="https://github.com/miukyo/takt/releases/download/v0.1.7/takt-0.1.7.apk"><img alt="Download the Android APK" src=".github/badges/android-arm64.svg"></a>
</p>

Grab the latest build for **Windows, macOS, Linux, or Android** from the [latest release](https://github.com/miukyo/takt/releases/latest).

</div>

---

<div align="center">

<h1><a id="build"></a>Build from Source</h1>

Requires **Go 1.27.5 or newer**.

```sh
# Run locally
go run .

# Build for desktop
go tool mygo build

# Build for Android (requires Android SDK/NDK and JDK 21)
go tool mygo build -platform android/arm64
```

Builds are written to `build/`. Pushing a version tag such as `v0.1.7` starts the signed release workflow.

</div>

---

<div align="center">

<h1><a id="disclaimer"></a>Disclaimer & Legal Notice</h1>

Takt is an independent, community-driven client. It is **not** associated with Google LLC, YouTube, YouTube Music, Spotify, or any of their parent companies.

* **No Media Hosting:** Takt does not host, upload, or store copyrighted music files. It operates as an interface to stream media from public or user-authenticated APIs.
* **Fair Use & API Usage:** This software is provided for personal use. Users are responsible for ensuring their usage complies with local copyright laws and the terms of service of any third-party platform.
* **No Affiliation:** All product names, logos, and brands are property of their respective owners.

</div>

---

<div align="center">

<h1><a id="license"></a>License</h1>

This project is licensed under the **GNU General Public License v3.0 (GPLv3)**. See the [LICENSE](LICENSE) file for details.

</div>
