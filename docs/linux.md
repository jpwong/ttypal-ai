# Linux setup

ttypal runs natively on Linux and is the primary development platform.

## Install

```bash
# GitLab Releases (pin the version you need)
version=0.10.0
curl -LO "https://gitlab.gz.cvte.cn/lubo/system/ttypal/-/releases/v${version}/downloads/ttypal_${version}_linux_amd64.tar.gz"
tar xzf "ttypal_${version}_linux_amd64.tar.gz"
sudo install -m 0755 ttypal ttypal-launcher /usr/local/bin/
sha256sum -c checksums.txt --ignore-missing
```

```bash
# Or with the Go toolchain
GOPRIVATE=gitlab.gz.cvte.cn go install gitlab.gz.cvte.cn/lubo/system/ttypal/cmd/ttypal@latest

# Or from a checkout
make build
sudo make install
```

Debian and RPM packages are published with each release. They install
`ttypal` to `/usr/bin`, the example configs to `/etc/ttypal/` and an
(installed but disabled) `ttypal-relay.service`.

Verify:

```bash
ttypal version
```

## Serial devices

```bash
ls /dev/ttyUSB* /dev/ttyACM*
```

| Chip | Device |
|------|--------|
| CH340/CH341 | `/dev/ttyUSB0` |
| CP2102/CP2104 | `/dev/ttyUSB0` |
| FTDI | `/dev/ttyUSB0` |
| CDC ACM (native USB) | `/dev/ttyACM0` |

```bash
dmesg | grep -i tty          # kernel log
udevadm info /dev/ttyUSB0    # device details
```

## Permissions

```bash
# Permanent (log out and back in)
sudo usermod -aG dialout "$USER"

# Temporary
sudo chmod 666 /dev/ttyUSB0
```

A udev rule avoids repeating `chmod`:

```bash
sudo tee /etc/udev/rules.d/99-serial.rules << 'EOF'
SUBSYSTEM=="tty", ATTRS{idVendor}=="1a86", MODE="0666"   # CH340
SUBSYSTEM=="tty", ATTRS{idVendor}=="10c4", MODE="0666"   # CP2102
SUBSYSTEM=="tty", ATTRS{idVendor}=="0403", MODE="0666"   # FTDI
EOF
sudo udevadm control --reload-rules
sudo udevadm trigger
```

## Use

```bash
# Raw console (default in a terminal; Ctrl-] quits)
ttypal client --port /dev/ttyUSB0 --baud 115200

# Detached background session (returns immediately)
ttypal client --port /dev/ttyUSB0 --baud 115200 --session board --headless

# Send and wait for a prompt
ttypal send -S _dev_ttyUSB0 --wait --prompt '# ' 'uname -a'

# Follow the log
ttypal tail -S _dev_ttyUSB0 --last 4096
```

Logs default to `$XDG_STATE_HOME/ttypal/logs`, or
`~/.local/state/ttypal/logs`. Override with `--log-dir`; rotation is controlled
by `--log-rotate-mb` and `--log-keep`.

## Fixed device names

`ttyUSB0` / `ttyUSB1` numbering changes across replugs. Create a stable symlink:

```bash
udevadm info -a /dev/ttyUSB0 | grep -E "idVendor|idProduct|serial"

sudo tee /etc/udev/rules.d/99-ttypal.rules << 'EOF'
SUBSYSTEM=="tty", ATTRS{idVendor}=="1a86", ATTRS{idProduct}=="7523", SYMLINK+="ttypal-myboard"
EOF
sudo udevadm control --reload-rules
sudo udevadm trigger
```

Use `/dev/ttypal-myboard` as `--port`.

## Troubleshooting

### Device missing from /dev

1. Check the cable (some cables are charge-only).
2. `dmesg | tail -20`.
3. `lsusb` to confirm USB enumeration.
4. `lsmod | grep ch341` and similar.

### Permission denied

```bash
groups                       # is dialout present?
sudo usermod -aG dialout "$USER"
```

### No output after connecting

- Check the baud rate (common: 9600, 115200, 1500000).
- Check that no other program owns the port:

```bash
fuser /dev/ttyUSB0
lsof /dev/ttyUSB0
```

- Check for a disconnect: `dmesg | tail`.

### brltty conflict (Ubuntu)

Ubuntu's brltty can claim CP2102 and FTDI adapters as soon as they appear.

```bash
dmesg | grep -i brltty
sudo systemctl stop brltty
sudo systemctl disable brltty
# or: sudo apt remove brltty
```

### A second client does not fail fast

The OS rejects the second open, but the client retries in the background, so
the session looks empty instead of erroring. Check for an existing session
first:

```bash
ttypal status -S _dev_ttyUSB0
```
