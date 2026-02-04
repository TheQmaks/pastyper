# PasTyper

[![Release](https://img.shields.io/github/v/release/TheQmaks/pastyper?style=flat-square)](../../releases)
[![License](https://img.shields.io/github/license/TheQmaks/pastyper?style=flat-square)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat-square&logo=go)](https://go.dev)

Windows utility that types clipboard content character by character. Useful when regular paste (Ctrl+V) doesn't work — terminals, remote desktops, virtual machines, protected input fields.

**[Русская версия](README_RU.md)**

## Features

- **Character-by-character typing** — emulates key presses, works everywhere
- **Customizable hotkey** — default `Ctrl+Shift+V`
- **Clipboard history** — stores recent entries, accessible from tray
- **Escape to cancel** — stop typing at any moment
- **Notifications** — shows how many characters were typed
- **Portable** — config and history stored next to exe

## Installation

### Download

Go to [Releases](../../releases) and download the latest version.

### Build from source

```bash
go build -ldflags="-H=windowsgui" -o pastyper.exe
```

## Usage

1. Run `pastyper.exe` — tray icon appears
2. Copy text as usual (Ctrl+C)
3. Press `Ctrl+Shift+V` — text will be typed character by character
4. Press `Escape` to cancel

## Configuration

On first run, `config.json` is created:

```json
{
  "hotkey": {
    "ctrl": true,
    "shift": true,
    "alt": false,
    "key": "V"
  },
  "history_size": 5,
  "notifications": true,
  "type_delay_ms": 10
}
```

| Parameter | Description |
|-----------|-------------|
| `hotkey` | Key combination to trigger typing |
| `history_size` | Number of history entries (1-20) |
| `notifications` | Show notifications after typing |
| `type_delay_ms` | Delay between characters in ms (affects cancel speed) |

## License

MIT
