#!/usr/bin/env python3
"""Ограниченная проверка HTTPS и HTTP/3 через выделенный LAN R5S на macOS."""
import argparse
import ipaddress
import json
import logging
from pathlib import Path
import re
import select
import socket
import ssl
import subprocess
import sys
import time

# No user cookies, browser state, API keys, key logging, proxy env or redirects.
HOSTS = ("chatgpt.com", "api.openai.com", "auth.openai.com", "www.cloudflare.com")
FAKE = ipaddress.ip_network("198.18.0.0/16")
IP_BOUND_IF = 25  # Darwin


def require(ok, why):
    if not ok:
        raise ValueError(why)


def checked(cmd):
    p = subprocess.run(cmd, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=16)
    require(p.returncode == 0, "Не удалось выполнить локальную проверку пути")
    return p.stdout


def fake_address(interface, source, router, host):
    route = checked(["/sbin/route", "-n", "get", router])
    require("GATEWAY" not in route and re.search(r"(?m)^\s*interface:\s*" + interface + r"\s*$", route),
            "Нет прямого маршрута по выбранному интерфейсу")
    require(source in checked(["/sbin/ifconfig", interface]).split(), "У клиента другой адрес")
    text = checked(["/usr/bin/dig", "-b", source, "@" + router, host, "A", "+short", "+tries=1", "+time=5"])
    answers = text.splitlines()
    require(len(answers) == 1 and ipaddress.IPv4Address(answers[0]) in FAKE, "Нет единственного FakeIP")
    return answers[0]


def https(interface, source, host, address):
    cmd = ["/usr/bin/curl", "-q", "-4", "--noproxy", "*", "--interface", interface,
           "--max-time", "12", "--resolve", f"{host}:443:{address}", "-sS", "-D", "-",
           "-o", "/dev/null", "-w", "\n%{local_ip} %{response_code} %{http_version}",
           f"https://{host}/"]
    p = subprocess.run(cmd, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=16)
    if p.returncode:
        # Keep only the code. Headers, stderr and the address can be private.
        return {"error": "curl", "exit_code": p.returncode}
    headers = p.stdout
    local, status, version = headers.splitlines()[-1].split()
    require(local == source, "Неверный источник HTTPS")
    return {"status": int(status), "version": version,
            "advertises_h3": bool(re.search(r'(?im)^alt-svc:.*\bh3\s*=', headers))}


def diagnosis(probe):
    """Describe only the last confirmed transport event. Never infer a firewall policy."""
    if "status" in probe:
        return {"stage": "http_response"}
    if "error" in probe:
        return {"stage": "probe_error"}
    if not probe["received"]:
        return {"stage": "no_udp_response"}
    if probe["handshake"]:
        return {"stage": "no_http_response"}
    code = probe.get("close_code")
    # RFC 9001 section 4.8. A generic alert does not identify the root cause.
    if code is not None and 0x100 <= code <= 0x1ff:
        return {"stage": "tls_alert", "alert": code - 0x100}
    return {"stage": "incomplete_handshake"}


def http3(interface, source, host, address):
    try:
        from aioquic.h3.connection import H3Connection
        from aioquic.h3.events import HeadersReceived
        from aioquic.quic.configuration import QuicConfiguration
        from aioquic.quic.connection import QuicConnection
        from aioquic.quic.events import ConnectionTerminated, HandshakeCompleted
    except ImportError:
        sys.exit("Нужен Python с aioquic. Проверено с Python 3.12 и aioquic 1.10.0.")

    require(host in HOSTS and ipaddress.IPv4Address(address) in FAKE, "Недопустимый адрес проверки")
    result = {"received": 0, "sent": 0, "handshake": False}
    conf = QuicConfiguration(is_client=True, alpn_protocols=["h3"], server_name=host,
                             verify_mode=ssl.CERT_REQUIRED, idle_timeout=8)
    connection = QuicConnection(configuration=conf)
    target = (address, 443)
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as udp:
        udp.setsockopt(socket.IPPROTO_IP, IP_BOUND_IF, socket.if_nametoindex(interface))
        udp.bind((source, 0))
        udp.connect(target)
        start = time.monotonic()
        connection.connect(target, now=start)
        http = None

        def flush():
            for packet, peer in connection.datagrams_to_send(now=time.monotonic()):
                require(peer == target, "Неожиданный адрес назначения")
                udp.send(packet)
                result["sent"] += 1

        try:
            while time.monotonic() - start < 12:
                flush()
                timer = connection.get_timer()
                wait = max(0, min(1.0, timer - time.monotonic())) if timer is not None else 0.2
                if select.select([udp], [], [], wait)[0]:
                    packet = udp.recv(65535)
                    result["received"] += 1
                    connection.receive_datagram(packet, target, now=time.monotonic())
                elif timer is not None and timer <= time.monotonic():
                    connection.handle_timer(now=time.monotonic())
                while (event := connection.next_event()) is not None:
                    if isinstance(event, ConnectionTerminated):
                        result["close_code"] = int(event.error_code)
                        return result
                    if isinstance(event, HandshakeCompleted):
                        require(event.alpn_protocol == "h3", "Не согласован HTTP/3")
                        result["handshake"] = True
                        http = H3Connection(connection)
                        http.send_headers(connection.get_next_available_stream_id(),
                                          [(b":method", b"GET"), (b":scheme", b"https"),
                                           (b":authority", host.encode()), (b":path", b"/")],
                                          end_stream=True)
                    if http is not None:
                        for h3_event in http.handle_event(event):
                            if isinstance(h3_event, HeadersReceived):
                                code = int(dict(h3_event.headers).get(b":status", b"0"))
                                if code >= 200:
                                    result["status"] = code
                                    return result
            result["timeout"] = True
            return result
        finally:
            connection.close()
            flush()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", required=True, type=Path)
    parser.add_argument("--interface", required=True)
    args = parser.parse_args()
    require(sys.platform == "darwin" and re.fullmatch(r"en[0-9]+", args.interface), "Нужна macOS и enN")
    binding = json.loads((args.profile / "binding.json").read_bytes())
    router = str(ipaddress.IPv4Address(binding["lan_ip"]))
    client = ipaddress.IPv4Interface(binding["sources"][0])
    require(router == "192.168.1.1" and binding["interfaces"] == ["br-lan"] and
            len(binding["sources"]) == 1 and client.network.prefixlen == 32 and
            client.ip in ipaddress.IPv4Network(binding["lan_prefix"]), "Нужен профиль одного клиента R5S")
    source = str(client.ip)
    logging.disable(logging.CRITICAL)
    report = {}
    for host in HOSTS:
        address = fake_address(args.interface, source, router, host)
        entry = report[host] = {}
        for key, probe in (("https", https), ("http3", http3)):
            try:
                entry[key] = probe(args.interface, source, host, address)
            except (OSError, ValueError, subprocess.SubprocessError) as err:
                entry[key] = {"error": type(err).__name__}
        entry["diagnosis"] = diagnosis(entry["http3"])
    print(json.dumps(report, indent=2))
    # Transport and application success are distinct. Keep a nonzero result
    # for every incomplete HTTP/3 exchange, even without an Alt-Svc advert.
    return 0 if all("status" in entry["https"] and "status" in entry["http3"]
                    for entry in report.values()) else 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (ValueError, KeyError, TypeError, IndexError, OSError, subprocess.SubprocessError):
        sys.exit("Проверьте закрытый профиль, прямой LAN и ответы DNS стенда")
