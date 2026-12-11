# macOS setup

ttypal runs natively on macOS.

## Install

```bash
# GitLab Releases
version=0.10.0
curl -LO "https://gitlab.gz.cvte.cn/lubo/system/ttypal/-/releases/v${version}/downloads/ttypal_${version}_darwin_arm64.tar.gz"
tar xzf "ttypal_${version}_darwin_arm64.tar.gz"
sudo install -m 0755 ttypal ttypal-launcher /usr/local/bin/
```

```bash
# Or with the Go toolchain
GOPRIVATE=gitlab.gz.cvte.cn go install gitlab.gz.cvte.cn/lubo/system/ttypal/cmd/ttypal@latest

# Or from a checkout
make build
sudo make install
```

Use the `darwin_amd64` archive on Intel Macs.

## Desktop app

The desktop shell ships as `ttypal.app`. It cross-compiles from any host because
the macOS backend is pure Go (no cgo, no Xcode):

```bash
make macapp                # both architectures, into build/macos
scripts/build-macos-app.sh --arch arm64 --version 0.10.0
```

Each bundle is written to `build/macos/<arch>/ttypal.app`, with the shell and the
matching `ttypal` core in `Contents/MacOS/`; a release zip is written next to it
as `build/macos/ttypal_<version>_darwin_<arch>.zip`. The bundle is unsigned, so a
downloaded copy needs `xattr -dr com.apple.quarantine ttypal.app` before the
first launch.

## Serial devices

```bash
ls /dev/cu.* /dev/tty.*
```

| Chip | Device |
|------|--------|
| CH340 | `/dev/cu.usbserial-*` |
| CP2102 | `/dev/cu.SLAB_USBtoUART` |
| FTDI | `/dev/cu.usbserial-*` |
| CDC ACM (native USB) | `/dev/cu.usbmodem*` |

`cu.*` and `tty.*` point at the same device. Use `cu.*`: it does not wait for
the DCD signal.

## Drivers

macOS 12+ includes drivers for most adapters. If a device is not detected:

| Chip | Driver |
|------|--------|
| CH340/CH341 | [WCH](http://www.wch.cn/downloads/CH341SER_MAC_ZIP.html) |
| CP2102 | [Silicon Labs](https://www.silabs.com/developers/usb-to-uart-bridge-vcp-drivers) |
| FTDI | built-in AppleUSBFTDI |

Third-party drivers must be allowed in **System Settings -> Privacy & Security**.

## Use

```bash
# Raw console (default in a terminal; Ctrl-] quits)
ttypal client --port /dev/cu.usbserial-XXXX --baud 115200

# Detached background session (returns immediately)
ttypal client --port /dev/cu.usbserial-XXXX --session board --headless

# Send and wait
ttypal send -S _dev_cu.usbserial-XXXX --wait --prompt '# ' 'uname -a'

# Follow the log
ttypal tail -S _dev_cu.usbserial-XXXX --last 4096
```

Logs default to `~/Library/Logs/ttypal`.

## Permissions

macOS normally lets the logged-in user open `/dev/cu.*`. If access is denied:

```bash
sudo chmod 666 /dev/cu.usbserial-XXXX
```

## Troubleshooting

### Device missing from /dev

1. Check the cable.
2. **Apple menu -> About This Mac -> System Report -> USB**.
3. Install the chip driver.
4. Restart after installing a driver on Ventura or newer.

### System Extension Blocked

1. Open **System Settings -> Privacy & Security**.
2. Allow the blocked extension.
3. Reboot.

### No output after connecting

- Check the baud rate (common: 9600, 115200, 1500000).
- Use `cu.*`, not `tty.*`.
- Close other programs that own the port (`screen`, `minicom`):
  `lsof /dev/cu.usbserial-XXXX`.
