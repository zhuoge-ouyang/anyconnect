"""Isolated routing audit: localhost listeners only; no TUN or VPN changes."""
import copy
import json
import pathlib
import queue
import socket
import ssl
import struct
import subprocess
import tempfile
import threading
import time

ROOT = pathlib.Path(__file__).resolve().parents[1]
BASE = json.loads((ROOT / "bin/data/sing-box-tun.json").read_text())
EXE = ROOT / "bin/tools/sing-box.exe"
DEST = "203.0.113.9"
events = queue.Queue()


def receive(conn, count):
    data = b""
    while len(data) < count:
        part = conn.recv(count - len(data))
        if not part:
            raise EOFError("connection closed")
        data += part
    return data


def listen(kind=socket.SOCK_STREAM):
    sock = socket.socket(socket.AF_INET, kind)
    sock.bind(("127.0.0.1", 0))
    if kind == socket.SOCK_STREAM:
        sock.listen()
    return sock


def socks_sink(sock, tag):
    while True:
        conn, _ = sock.accept()
        with conn:
            conn.settimeout(5)
            try:
                head = receive(conn, 2)
                receive(conn, head[1])
                conn.sendall(b"\x05\x00")
                head = receive(conn, 4)
                if head[3] == 1:
                    host = socket.inet_ntoa(receive(conn, 4))
                elif head[3] == 3:
                    host = receive(conn, receive(conn, 1)[0]).decode()
                else:
                    host = socket.inet_ntop(socket.AF_INET6, receive(conn, 16))
                port = struct.unpack("!H", receive(conn, 2))[0]
                events.put((tag, host, port))
                # Deliberately reject: never contact the requested destination.
                conn.sendall(b"\x05\x02\x00\x01" + bytes(6))
            except (OSError, EOFError) as exc:
                events.put(("sink-error", str(exc), 0))


def dns_sink(sock):
    while True:
        packet, addr = sock.recvfrom(4096)
        offset = 12
        while packet[offset]:
            offset += packet[offset] + 1
        question = packet[12:offset + 5]
        reply = packet[:2] + struct.pack("!HHHHH", 0x8180, 1, 1, 0, 0)
        reply += question + b"\xc0\x0c" + struct.pack("!HHIH", 1, 1, 60, 4) + socket.inet_aton(DEST)
        sock.sendto(reply, addr)


def query(port, host):
    name = b"".join(bytes([len(x)]) + x.encode() for x in host.split(".")) + b"\x00"
    packet = struct.pack("!HHHHHH", 123, 0x100, 1, 0, 0, 0) + name + struct.pack("!HH", 1, 1)
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.settimeout(5)
        sock.sendto(packet, ("127.0.0.1", port))
        answer = sock.recv(4096)
        assert answer[-4:] == socket.inet_aton(DEST), answer.hex()


def request(port, host):
    with socket.create_connection(("127.0.0.1", port), timeout=5) as conn:
        conn.sendall(b"\x05\x01\x00")
        assert receive(conn, 2) == b"\x05\x00"
        conn.sendall(b"\x05\x01\x00\x01" + socket.inet_aton(DEST) + struct.pack("!H", 443))
        assert receive(conn, 10)[1] == 0
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        context.check_hostname = False
        context.verify_mode = ssl.CERT_NONE
        incoming, outgoing = ssl.MemoryBIO(), ssl.MemoryBIO()
        tls = context.wrap_bio(incoming, outgoing, server_hostname=host)
        try:
            tls.do_handshake()
        except ssl.SSLWantReadError:
            pass
        conn.sendall(outgoing.read())
        return events.get(timeout=7)[0]


dns = listen(socket.SOCK_DGRAM)
threading.Thread(target=dns_sink, args=(dns,), daemon=True).start()
outbounds = []
for tag in ("vpn-direct", "direct-local"):
    sink = listen()
    threading.Thread(target=socks_sink, args=(sink, tag), daemon=True).start()
    outbounds.append({"type": "socks", "tag": tag, "server": "127.0.0.1", "server_port": sink.getsockname()[1]})
outbounds.append({"type": "direct", "tag": "audit-dns"})

cases = [
    ("listed host with visible TLS name", "www.audit.example", "www.audit.example", False, "direct-local", "vpn-direct"),
    ("child of listed host", "www.audit.example", "child.www.audit.example", False, "direct-local", "vpn-direct"),
    ("apex after adding www only", "www.audit.example", "audit.example", False, "direct-local", "direct-local"),
    ("sibling API after adding www only", "www.audit.example", "api.audit.example", False, "direct-local", "direct-local"),
    ("listed DNS then TLS without server name", "audit.example", None, False, "direct-local", "direct-local"),
    ("reverse mapping alone with nameless TLS", "audit.example", None, True, "direct-local", "direct-local"),
    ("reverse mapping with different visible TLS name", "audit.example", "unlisted.example", True, "direct-local", "direct-local"),
    ("same nameless connection with VPN default", "audit.example", None, False, "vpn-direct", "vpn-direct"),
    ("Pinterest www-only: homepage", "www.pinterest.com", "www.pinterest.com", False, "direct-local", "vpn-direct"),
    ("Pinterest www-only: static host", "www.pinterest.com", "s.pinimg.com", False, "direct-local", "direct-local"),
    ("Pinterest www-only: image host", "www.pinterest.com", "i.pinimg.com", False, "direct-local", "direct-local"),
    ("Pinterest root domains: homepage", ["pinterest.com", "pinimg.com"], "www.pinterest.com", False, "direct-local", "vpn-direct"),
    ("Pinterest root domains: static host", ["pinterest.com", "pinimg.com"], "s.pinimg.com", False, "direct-local", "vpn-direct"),
    ("Pinterest root domains: image host", ["pinterest.com", "pinimg.com"], "i.pinimg.com", False, "direct-local", "vpn-direct"),
]
results = []
with tempfile.TemporaryDirectory(prefix="whitelist-audit-") as work:
    for title, listed, sni, reverse, final, expected in cases:
        listed = listed if isinstance(listed, list) else [listed]
        cfg = copy.deepcopy(BASE)
        proxy = listen()
        proxy_port = proxy.getsockname()[1]
        proxy.close()
        dns_in = listen(socket.SOCK_DGRAM)
        dns_port = dns_in.getsockname()[1]
        dns_in.close()
        cfg["log"] = {"level": "debug"}
        cfg["inbounds"] = [
            {"type": "mixed", "listen": "127.0.0.1", "listen_port": proxy_port, "sniff": True, "sniff_override_destination": True},
            {"type": "direct", "listen": "127.0.0.1", "listen_port": dns_port, "network": "udp", "sniff": True},
        ]
        cfg["outbounds"] = outbounds
        for rule in cfg["route"]["rules"]:
            if "domain_suffix" in rule:
                rule["domain_suffix"] = listed
        cfg["route"]["final"] = final
        cfg["dns"]["servers"] = [
            {"tag": tag, "address": "udp://127.0.0.1:" + str(dns.getsockname()[1]), "detour": "audit-dns"}
            for tag in ("dns-local", "dns-vpn")
        ]
        for rule in cfg["dns"]["rules"]:
            rule["domain_suffix"] = listed
        if reverse:
            cfg["dns"]["reverse_mapping"] = True
        path = pathlib.Path(work) / "config.json"
        path.write_text(json.dumps(cfg))
        with (pathlib.Path(work) / "run.log").open("w+") as log:
            process = subprocess.Popen([str(EXE), "run", "-c", str(path)], stdout=log, stderr=log, creationflags=0x08000000)
            try:
                time.sleep(0.4)
                assert process.poll() is None, "isolated sing-box failed to start"
                query(dns_port, listed[0])
                actual = request(proxy_port, sni)
                assert actual == expected, (title, actual, expected)
                results.append({"case": title, "actual_outbound": actual, "expected": expected, "pass": True})
                print(title + ": " + actual, flush=True)
            except Exception:
                log.flush()
                log.seek(0)
                print(log.read())
                raise
            finally:
                process.terminate()
                process.wait(timeout=5)
(ROOT / "artifacts/whitelist-audit-20260930.json").write_text(json.dumps(results, indent=2))
