# Windows setup (WSL)

There are two ways to use ttypal on Windows:

- **Native** — download the `windows_amd64` archive. `ttypal client`,
  `ttypal bridge` and `ttypal launch` run directly on the COM port.
- **WSL2 + usbipd-win** — the Linux binary runs inside WSL with the USB device
  bridged from Windows. Use this when you want the same environment as a Linux
  workstation.

This page covers the WSL route. For the native route, unzip the archive and run
`ttypal.exe` from a terminal.

## Prerequisites

- Windows 10 (21H2+) or Windows 11
- WSL2 with a Linux distribution (Ubuntu 22.04+ recommended)

## 1. Install usbipd-win

In **PowerShell (Administrator)**:

```powershell
winget install usbipd
```

Restart the computer.

## 2. Install USB support in WSL

```bash
sudo apt update
sudo apt install linux-tools-generic hwdata
sudo update-alternatives --install /usr/local/bin/usbip usbip /usr/lib/linux-tools/*-generic/usbip 20
```

## 3. Install ttypal

```bash
version=0.10.0
curl -LO "https://github.com/jpwong/ttypal-ai/releases/download/v${version}/ttypal_${version}_linux_amd64.tar.gz"
tar xzf "ttypal_${version}_linux_amd64.tar.gz"
sudo install -m 0755 ttypal /usr/local/bin/
```

Or `go install github.com/jpwong/ttypal-ai/cmd/ttypal@latest`.

## 4. Bridge the USB serial device

### 4.1 Plug in the adapter

### 4.2 List devices

In **PowerShell (Administrator)**:

```powershell
usbipd list
```

```text
Connected:
BUSID  VID:PID    DEVICE                           STATE
1-3    1a86:7523  USB-SERIAL CH340 (COM3)          Not shared
2-1    0403:6001  USB Serial Converter (COM5)      Not shared
```

Note the BUSID (for example `1-3`).

### 4.3 Bind once

```powershell
usbipd bind --busid 1-3
```

### 4.4 Attach to WSL

```powershell
usbipd attach --wsl --busid 1-3
```

### 4.5 Confirm in WSL

```bash
ls /dev/ttyUSB* /dev/ttyACM*
```

### 4.6 Permissions

```bash
sudo chmod 666 /dev/ttyUSB0
# or permanently:
sudo usermod -aG dialout "$USER"
```

## 5. Use ttypal

```bash
ttypal client --port /dev/ttyUSB0 --baud 115200
ttypal send -S _dev_ttyUSB0 --wait --prompt '# ' 'uname -a'
ttypal tail -S _dev_ttyUSB0 --last 4096
```

## Re-attach after replugging

```powershell
usbipd attach --wsl --busid 1-3
```

A PowerShell script for Task Scheduler:

```powershell
$busid = "1-3"  # your device
usbipd attach --wsl --busid $busid
```

## Troubleshooting

### `usbipd list` shows nothing

- Check the cable.
- Confirm Windows Device Manager sees a COM port.
- Install the adapter driver (CH340 needs
  [CH341SER](http://www.wch.cn/downloads/CH341SER_EXE.html)).

### `usbipd attach` fails

- Run PowerShell as Administrator.
- Confirm `usbipd bind` was executed.
- Check WSL2: `wsl --status`.

### No /dev/ttyUSB* in WSL

- `usbipd list` should show `Attached`.
- `dmesg | tail -20` inside WSL.
- Update the WSL kernel: `wsl --update`.

### Permission denied

```bash
sudo chmod 666 /dev/ttyUSB0
```

The permission resets on re-attach. A udev rule makes it permanent:

```bash
sudo tee /etc/udev/rules.d/99-serial.rules << 'EOF'
SUBSYSTEM=="tty", MODE="0666"
EOF
sudo udevadm control --reload-rules
```

## Known limitations

1. Re-attach after every replug.
2. usbipd adds roughly 1-2 ms of latency; serial debugging is unaffected.
3. Each USB serial device must be bound and attached separately.
