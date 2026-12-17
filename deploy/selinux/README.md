# SELinux policy module for Mycelium

Confines the `mycelium-node` daemon to its config / state / log dirs and
its mesh port. Gates everything else with SELinux's default-deny.

## Build

```bash
sudo dnf install -y selinux-policy-devel
make -f /usr/share/selinux/devel/Makefile mycelium.pp
```

Produces `mycelium.pp` (the compiled policy module).

## Install

```bash
sudo semodule -i mycelium.pp
sudo semanage fcontext -a -t mycelium_exec_t '/usr/local/bin/mycelium-node'
sudo semanage fcontext -a -t mycelium_etc_t '/etc/mycelium(/.*)?'
sudo semanage fcontext -a -t mycelium_var_lib_t '/var/lib/mycelium(/.*)?'
sudo semanage fcontext -a -t mycelium_log_t '/var/log/mycelium(/.*)?'
sudo semanage port -a -t mycelium_port_t -p tcp 8092
sudo semanage port -a -t mycelium_port_t -p tcp 8443
sudo restorecon -Rv /usr/local/bin/mycelium-node /etc/mycelium /var/lib/mycelium /var/log/mycelium
sudo systemctl restart mycelium-node
```

## Verify

```bash
ls -lZ /usr/local/bin/mycelium-node
ls -lZ /etc/mycelium
ps -eZ | grep mycelium
```

Expected: `mycelium_exec_t` on the binary, `mycelium_etc_t` on the
config dir, the running process under `mycelium_t`.

## Troubleshoot

If the daemon is denied something we did not anticipate:

```bash
sudo ausearch -m avc -ts recent | grep mycelium
sudo audit2allow -a -M mycelium-local
sudo semodule -i mycelium-local.pp
```

Then file an issue with the audit2allow output so we can fold the rule
into upstream `mycelium.te` for the next release.

## Uninstall

```bash
sudo semodule -r mycelium
sudo semanage fcontext -d '/usr/local/bin/mycelium-node'
sudo semanage fcontext -d '/etc/mycelium(/.*)?'
sudo semanage fcontext -d '/var/lib/mycelium(/.*)?'
sudo semanage fcontext -d '/var/log/mycelium(/.*)?'
sudo restorecon -Rv /usr/local/bin/mycelium-node /etc/mycelium /var/lib/mycelium /var/log/mycelium
```
