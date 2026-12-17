# Hardware Panic Key Mapping

Mycelium ships a software panic gesture (tray menu, double-tap to
confirm). For SOF tactical deploys we recommend ALSO mapping a
hardware key on the operator device so a single physical press
fires the wipe -- usable in the dark, with NVGs, or while the
operator is moving.

## Why a hardware key

Software gestures are great for normal use. Under stress, an
operator may not be able to:

- See the tray icon (low light, NVGs, sun glare on Toughbook screen)
- Click two menu items in 3 seconds (gloves, fatigue, vibration)
- Reach the trackpad (one-handed because they're carrying a weapon
  or a teammate)

A hardware key the operator already knows the location of solves all
of these. Pre-mapped during install, drilled in train-up.

## Recommended platform mappings

### Panasonic Toughbook 55 (FZ-55)
- **Recommended key:** "A1" Application Launch button (top-right of
  the keyboard). Configurable via the Panasonic Hotkey Settings
  utility shipped on the OEM image.
- **Alternative:** "A2" or "A3" if A1 is already mapped to a unit
  SOP (e.g. KVM swap).

### Panasonic Toughbook 40 (FZ-40)
- **Recommended key:** "User Defined" hotkey (factory unmapped).
  Configure via Panasonic Hotkey Settings.
- **Fallback:** Fn + F12 chord (if no user-defined key available).

### Getac B360
- **Recommended key:** "P1" programmable key on the front bezel.
  Configure via Getac Utility (preinstalled on OEM image).

### Generic Linux laptop (no rugged-OEM utility)
- Use a system-wide hotkey via `xbindkeys` (X11) or
  `gnome-settings-daemon` custom shortcut (Wayland).
- Recommended chord: `Ctrl + Alt + Pause` (rare, deliberate).

### Generic Windows laptop
- Use Microsoft PowerToys "Keyboard Manager" to remap a
  rarely-used key (e.g. ScrollLock) to a launcher.

## Configuration steps

The hardware key invokes the same CLI the tray fires:

```bash
# Linux / macOS
sudo systemctl stop mycelium-node && sudo mycelium-node zeroize

# Windows
Stop-Service MyceliumNode; mycelium-node zeroize
```

### Toughbook 55 example (Panasonic Hotkey Settings)

1. Launch "Panasonic Hotkey Settings" from Start menu.
2. Select the "A1" tab.
3. Set "Action" to "Launch program".
4. Set "Program path" to:
   `C:\Program Files\Mycelium\Panic.bat`
5. Click Save. No reboot required.

Where `C:\Program Files\Mycelium\Panic.bat` (created by the MSI
installer) contains:

```bat
@echo off
REM Mycelium Mycelium v1.0 hardware panic launcher.
sc stop MyceliumNode > NUL 2>&1
"C:\Program Files\Mycelium\mycelium-node.exe" zeroize
```

### Linux xbindkeys example

`~/.xbindkeysrc`:

```
"sudo /usr/local/bin/mycelium-node-panic.sh"
    Control + Alt + Pause
```

Where `/usr/local/bin/mycelium-node-panic.sh` is:

```bash
#!/bin/bash
systemctl stop mycelium-node
/usr/local/bin/mycelium-node zeroize
```

## Sudo / privilege handling

Zeroize must run as root (or LocalSystem on Windows) to remove the
config files owned by `mycelium` user. Two acceptable patterns:

1. **NOPASSWD sudo entry for the panic launcher.** Add a line to
   `/etc/sudoers.d/mycelium-panic`:
   ```
   %wheel ALL=(root) NOPASSWD: /usr/local/bin/mycelium-node-panic.sh
   ```
2. **Service-account elevation via systemd "ExecStop" trigger.** A
   helper service that the operator user can `systemctl start
   mycelium-panic.service` without sudo. The service's ExecStart runs
   the wipe.

For Mycelium v1.0 we recommend pattern 1 for simplicity. v1.1 will
ship a signed `mycelium-panic` setuid helper.

## Audio confirmation

The tray app plays a distinct system sound on panic fire (Windows
SystemSounds.Hand, macOS Sosumi, Linux dialog-warning). Operators
hear the wipe fire even if their eyes are elsewhere. The hardware-
key path does NOT play this sound by default; the script can pipe
to `paplay` / `afplay` / PowerShell `[System.Media.SystemSounds]`
to add it.

## Testing the gesture

Before deploying:

1. Configure the key per platform.
2. With Mycelium installed but in a TEST config dir
   (`--config /tmp/mycelium-test/node-config.yaml`), press the key.
3. Verify the test config dir is empty afterwards.
4. Verify audio cue played.
5. Reset the test config + repeat 3 times.

Document the gesture in unit SOPs. Drill in train-up. A panic key
the operator hesitates to press is a panic key that fails.

## Operational considerations

- **Train operators** that the panic key is one-press-fires. There
  is no "are you sure" dialog because typing under fire is not
  viable. The operator must learn the key location well enough to
  not accidentally fire.
- **Position the key** away from frequently-used keys. Toughbook
  A1-A3 buttons are deliberately separated from the typing area
  for this reason.
- **Pair the key with a physical cover** if the unit SOP requires
  (3D-printed shroud over A1 button). Operator removes cover
  before mission, replaces after; physical impedance prevents
  accidental fire in routine office use.
- **Audit the gesture.** Mycelium audit log will record the
  zeroize event with a timestamp + a marker
  ("panic_source=hardware_key" if the script sets the env var
  `MYCELIUM_PANIC_SOURCE=hardware`). Useful for AAR.
