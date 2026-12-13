# Desktop Audio Mic

`desktop-audio-mic` is a small, self-contained cross-platform Go CLI that turns the audio playing on an output device (speakers or headphones) into a virtual microphone selectable in OBS, browsers, Discord, Zoom, and other call apps.

No flags, config files, GUI, or subcommands — just run it, pick an output, and press Enter or Ctrl+C when done.

## Requirements

### Linux (PipeWire)
- PipeWire running for your user session.
- PipeWire CLI tools on `PATH`: `pw-dump` and `pw-loopback`.
  - Debian / Ubuntu: `sudo apt install pipewire-bin`
  - Fedora / Arch: `sudo dnf install pipewire-utils` / `sudo pacman -S pipewire`
- No root privileges or cgo/libpipewire headers required.

### Windows 10 / 11
- A third-party virtual audio cable driver installed (this tool does not ship or install kernel drivers and never requires administrator rights).
- Supported out of the box (auto-detected by friendly name):
  - **VB-Audio Virtual Cable** (`CABLE Input`) — <https://vb-audio.com/Cable/>
  - **VB-Audio Hi-Fi Cable** (`Hi-Fi Cable`)
  - **Virtual Audio Cable** (`Virtual Audio Cable`)
  - **VoiceMeeter** (`VoiceMeeter Input`, `VoiceMeeter Aux Input`)

## Usage

```text
$ desktop-audio-mic

Which output do you want to share?

  1) Built-in Audio Analog Stereo   (default)
  2) HDMI / DisplayPort 1
  3) Sony WH-1000XM4

Enter number [1]: 3

Sharing "Sony WH-1000XM4" -> "Desktop Audio Mic"
In OBS or your call app, select "Desktop Audio Mic" as the microphone.
Press Enter or Ctrl+C to stop sharing.

^C
Stopped. Virtual microphone removed.
```

- Press **Enter** at the prompt to accept the `(default)` output.
- Enter **`q`** (or press Ctrl+D / EOF) at the prompt to exit without sharing.
- **Windows:** Virtual cables are automatically excluded from the output list. If one virtual cable is installed, it is chosen automatically; if multiple virtual cables are installed, you will be asked `Which virtual cable?`. The tool prints the real recording endpoint name (for example `"CABLE Output (VB-Audio Virtual Cable)"`) to select in your app.

## Renaming the Windows Microphone to "Desktop Audio Mic"

On Windows, the virtual microphone name comes from the installed virtual cable driver. To rename it to **Desktop Audio Mic**:

1. Press `Win + R`, run `mmsys.cpl`, and switch to the **Recording** tab.
2. Select your virtual cable's recording endpoint (e.g., **CABLE Output**), then click **Properties**.
3. On the **General** tab, replace the name text box with `Desktop Audio Mic` and click **OK**.
4. Restart any browser or call app that caches audio device lists so the updated name appears.

## Building

Requires Go 1.23+ (or 1.22+). All builds use `CGO_ENABLED=0`:

```sh
# Build Linux (amd64) and Windows (amd64) binaries into dist/
make build

# Build Linux arm64
make build-linux-arm64

# Run unit tests with race detector
make test

# Run go vet for Linux and Windows
make vet
```

Direct `go build` commands:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o desktop-audio-mic ./cmd/desktop-audio-mic
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o desktop-audio-mic-arm64 ./cmd/desktop-audio-mic
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o desktop-audio-mic.exe ./cmd/desktop-audio-mic
```

## Troubleshooting

- **`pw-dump` or `pw-loopback` not found (Linux):** Install `pipewire-bin` (Debian/Ubuntu) or `pipewire-utils` (Fedora/Arch) and ensure they are on `PATH`.
- **Virtual mic `desktop_audio_mic` already exists (Linux):** A previous process exited abnormally before cleanup. Run `pkill -f desktop_audio_mic` (or `systemctl --user restart pipewire`) and run `desktop-audio-mic` again.
- **No virtual cable found (Windows):** Install [VB-Audio Virtual Cable](https://vb-audio.com/Cable/) (no admin rights needed to run `desktop-audio-mic` afterward).
- **Audio app does not list the microphone (Windows / Linux):** Some browsers (Chrome, Firefox) and Electron call apps cache the audio device list at launch—reload the page or restart the app after starting `desktop-audio-mic`.
- **Device in exclusive mode (Windows):** If an app holds your speakers/cable in exclusive mode, close that app or uncheck *"Allow applications to take exclusive control of this device"* under **Sound -> Playback/Recording -> Properties -> Advanced**.
- **Windows switched default playback to `CABLE Input`:** If Windows sets the virtual cable as your default playback device, you won't hear audio or may create a loop. Switch Windows' default output device back to your speakers or headphones.
