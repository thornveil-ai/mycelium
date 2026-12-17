# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""mDNS / Zeroconf service discovery for the AI mesh.

Workers advertise themselves on the local network as
`_mycelium-mesh._tcp.local.` services with TXT records carrying the
slice they own. The coordinator browses that service type and builds
its MeshRouter from the discovered list -- no hand-configured `peers:`
in mesh.yaml required for typical SOF Toughbook deployment where every
team member's device is on the same WiFi-mesh radio.

TXT record layout (all values UTF-8 strings; mDNS limit is 255 bytes
per record, plenty for our schema):
    node_id     stable identifier (matches mesh_config.node_id)
    layer_start first MoE layer this worker owns (inclusive)
    layer_end   last MoE layer this worker owns (exclusive)
    n_experts   number of experts hosted (= experts_per_layer * span)
    tls         "1" if the worker serves over HTTPS, "0" otherwise
    proto_ver   wire-protocol version, currently "1"

Backwards-compat: static `peers:` from mesh.yaml are MERGED with
discovered services. Operators on a network without working mDNS (some
locked-down LANs filter UDP 5353) can still hand-configure peers and
disable discovery.
"""
from __future__ import annotations

import socket
import threading
import time
from dataclasses import dataclass, field
from typing import Callable, Dict, List, Optional


SERVICE_TYPE = "_mycelium-mesh._tcp.local."
PROTO_VERSION = "1"
DEFAULT_BROWSE_INTERVAL_S = 30.0


@dataclass
class DiscoveredWorker:
    """One worker observed via mDNS."""
    node_id: str
    host: str          # IP address (preferred) or hostname
    port: int
    tls: bool
    layer_start: int = 0
    layer_end: int = 0
    n_experts: int = 0

    @property
    def base_url(self) -> str:
        scheme = "https" if self.tls else "http"
        return f"{scheme}://{self.host}:{self.port}"


# --------------------------------------------------------------------
# Advertise (worker side)
# --------------------------------------------------------------------

def advertise_worker(
    node_id: str,
    port: int,
    layer_start: int,
    layer_end: int,
    n_experts: int,
    tls: bool,
    bind_host: str = "0.0.0.0",
) -> "ServiceAdvertiser":
    """Start advertising this worker on the local network. Returns a
    handle whose .stop() unregisters the service."""
    return ServiceAdvertiser(
        node_id=node_id,
        port=port,
        layer_start=layer_start,
        layer_end=layer_end,
        n_experts=n_experts,
        tls=tls,
        bind_host=bind_host,
    )


class ServiceAdvertiser:
    def __init__(
        self,
        node_id: str,
        port: int,
        layer_start: int,
        layer_end: int,
        n_experts: int,
        tls: bool,
        bind_host: str,
    ):
        try:
            from zeroconf import ServiceInfo, Zeroconf
        except ImportError:
            raise RuntimeError(
                "zeroconf not installed; pip install zeroconf"
            )

        self._zc = Zeroconf()
        # Resolve a routable host address. When binding 0.0.0.0 we still
        # need a concrete IP to advertise; pick the first non-loopback
        # routable IP, falling back to 127.0.0.1 for loopback-only.
        ip_str = _best_local_ip()
        addresses = [socket.inet_aton(ip_str)]

        # Service instance name must be globally-unique on this network.
        # node_id alone may collide if two operators reuse the same name;
        # mDNS auto-suffixes if needed, but spelling out a port-suffix
        # avoids the 30-second renegotiation lag.
        svc_name = f"{node_id}-{port}.{SERVICE_TYPE}"

        properties = {
            b"node_id":     node_id.encode("utf-8"),
            b"layer_start": str(layer_start).encode("utf-8"),
            b"layer_end":   str(layer_end).encode("utf-8"),
            b"n_experts":   str(n_experts).encode("utf-8"),
            b"tls":         b"1" if tls else b"0",
            b"proto_ver":   PROTO_VERSION.encode("utf-8"),
        }

        self._info = ServiceInfo(
            type_=SERVICE_TYPE,
            name=svc_name,
            addresses=addresses,
            port=port,
            properties=properties,
            server=f"{node_id}.local.",
        )
        self._zc.register_service(self._info)

    def stop(self):
        try:
            self._zc.unregister_service(self._info)
        except Exception:
            pass
        try:
            self._zc.close()
        except Exception:
            pass


def _best_local_ip() -> str:
    """Pick the local IP that would be used to reach an arbitrary
    public address. Falls back to 127.0.0.1 when no route exists.

    This is the same trick `ip route get 8.8.8.8` does -- we open a
    UDP socket to a public address (no packets actually sent because
    UDP is connectionless, but the kernel resolves the route and
    binds a local IP), then read getsockname().
    """
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        s.connect(("8.8.8.8", 80))
        return s.getsockname()[0]
    except OSError:
        return "127.0.0.1"
    finally:
        s.close()


# --------------------------------------------------------------------
# Browse (coordinator side)
# --------------------------------------------------------------------

class WorkerBrowser:
    """Background mDNS browser that maintains a live list of workers.

    Coordinator usage:
        br = WorkerBrowser(on_change=my_callback)
        br.start()
        # ... workers join/leave; on_change(workers: List[DiscoveredWorker]) fires
        br.stop()

    Thread-safe: workers list is updated from zeroconf's listener
    callbacks (their own thread); reads via .workers() copy the list
    under a lock.
    """

    def __init__(
        self,
        on_change: Optional[Callable[[List[DiscoveredWorker]], None]] = None,
    ):
        self._on_change = on_change
        self._lock = threading.Lock()
        # service_name -> DiscoveredWorker
        self._workers: Dict[str, DiscoveredWorker] = {}
        self._zc = None
        self._browser = None
        self._stopped = False

    def start(self):
        from zeroconf import Zeroconf, ServiceBrowser
        self._zc = Zeroconf()
        listener = _BrowseListener(self)
        self._browser = ServiceBrowser(self._zc, SERVICE_TYPE, listener)

    def stop(self):
        self._stopped = True
        try:
            if self._browser is not None:
                self._browser.cancel()
        except Exception:
            pass
        try:
            if self._zc is not None:
                self._zc.close()
        except Exception:
            pass

    def workers(self) -> List[DiscoveredWorker]:
        with self._lock:
            return list(self._workers.values())

    # Internal: called from the listener thread.
    def _set(self, name: str, w: DiscoveredWorker):
        with self._lock:
            self._workers[name] = w
        self._notify()

    def _drop(self, name: str):
        with self._lock:
            self._workers.pop(name, None)
        self._notify()

    def _notify(self):
        if self._on_change is None or self._stopped:
            return
        snap = self.workers()
        try:
            self._on_change(snap)
        except Exception:
            pass


class _BrowseListener:
    """Glue between zeroconf's ServiceBrowser callbacks and our
    WorkerBrowser. Zeroconf calls add/update/remove on its own thread."""

    def __init__(self, parent: WorkerBrowser):
        self._parent = parent

    def add_service(self, zc, type_, name):
        self._refresh(zc, type_, name)

    def update_service(self, zc, type_, name):
        self._refresh(zc, type_, name)

    def remove_service(self, zc, type_, name):
        self._parent._drop(name)

    def _refresh(self, zc, type_, name):
        info = zc.get_service_info(type_, name, timeout=2000)
        if info is None or not info.addresses:
            return
        host = socket.inet_ntoa(info.addresses[0])
        port = info.port or 0
        props = info.properties or {}

        def _txt(k: str, default: str = "") -> str:
            v = props.get(k.encode("utf-8"))
            if isinstance(v, bytes):
                try:
                    return v.decode("utf-8")
                except Exception:
                    return default
            return default

        try:
            w = DiscoveredWorker(
                node_id=_txt("node_id", name.split(".", 1)[0]),
                host=host,
                port=port,
                tls=(_txt("tls", "0") == "1"),
                layer_start=int(_txt("layer_start", "0") or 0),
                layer_end=int(_txt("layer_end", "0") or 0),
                n_experts=int(_txt("n_experts", "0") or 0),
            )
        except ValueError:
            return
        self._parent._set(name, w)


# --------------------------------------------------------------------
# One-shot snapshot (CLI / smoke tests)
# --------------------------------------------------------------------

def discover_once(timeout_s: float = 3.0) -> List[DiscoveredWorker]:
    """Browse for `timeout_s` seconds, return the snapshot. Useful for
    `mycelium-ai status` and quick smoke tests.

    Re-runnable: opens its own Zeroconf instance and closes it cleanly.
    """
    br = WorkerBrowser()
    br.start()
    try:
        time.sleep(timeout_s)
        return br.workers()
    finally:
        br.stop()
