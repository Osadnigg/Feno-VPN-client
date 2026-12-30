#!/usr/bin/env python3
# FenOsa · 2026-12-24 · GPL-3.0
"""Uses Feno on a phone or an emulator the way a user does and looks where the traffic really goes.

    checks.py --apk Feno-android-x86_64.apk --probes FOLDER [--sing-box FILE] [--xray FILE] [--shots FOLDER] [scenario ...]

The phone is the one that adb sees. This computer plays the provider and the VPN server: every connection that comes out
of the server is written down, so a request that is answered but not written down went past the VPN.
"""
import argparse, atexit, base64, glob, hashlib, http.server, json, os, re, select, socket, socketserver, struct, subprocess, sys, tempfile, threading, time, traceback, urllib.parse, uuid

APP = "io.github.fenixosa67.feno"
PROBE = "io.github.fenixosa67.probe"
UUID = "b831381d-6324-4d53-ad4f-8cda48b30811"


class Failed(Exception):
    pass


# ---------------------------------------------------------------- the VPN server

class Exit(socketserver.ThreadingTCPServer):
    """A SOCKS server that remembers what went through it."""
    allow_reuse_address = True
    daemon_threads = True

    def __init__(self, port):
        self.seen, self.lock = [], threading.Lock()
        super().__init__(("0.0.0.0", port), ExitHandler)
        threading.Thread(target=self.serve_forever, daemon=True).start()

    def note(self, text):
        with self.lock:
            self.seen.append(text)

    def saw(self, text):
        with self.lock:
            return any(text in line for line in self.seen)


class ExitHandler(socketserver.BaseRequestHandler):
    def take(self, count):
        data = b""
        while len(data) < count:
            part = self.request.recv(count - len(data))
            if not part:
                raise ConnectionError
            data += part
        return data

    def handle(self):
        try:
            self.serve()
        except (OSError, ConnectionError, struct.error):
            pass

    def serve(self):
        self.request.settimeout(60)
        _, count = self.take(2)
        self.take(count)
        self.request.sendall(b"\5\0")
        _, command, _, kind = self.take(4)
        if kind == 1:
            host = socket.inet_ntoa(self.take(4))
        elif kind == 3:
            host = self.take(self.take(1)[0]).decode()
        else:
            host = socket.inet_ntop(socket.AF_INET6, self.take(16))
        port, = struct.unpack(">H", self.take(2))
        if command == 3:
            return self.udp()
        if command != 1:
            return self.request.sendall(b"\5\7\0\1\0\0\0\0\0\0")
        try:
            other = socket.create_connection((host, port), 10)
        except OSError:
            self.server.note(f"{host}:{port} (no answer)")
            return self.request.sendall(b"\5\4\0\1\0\0\0\0\0\0")
        self.request.sendall(b"\5\0\0\1\0\0\0\0\0\0")
        first = True
        with other:
            while True:
                ready, _, _ = select.select([self.request, other], [], [], 60)
                if not ready:
                    return
                for side in ready:
                    data = side.recv(65536)
                    if not data:
                        return
                    if side is self.request and first:
                        first = False
                        self.server.note(f"{host}:{port} " + data[:300].decode("latin-1").split("\r\n")[0])
                    (other if side is self.request else self.request).sendall(data)

    def udp(self):
        ways = {}
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as door:
            door.bind(("0.0.0.0", 0))
            # An emulator knows this computer by another address than its own, and 0.0.0.0 stands for the one that it has asked.
            self.request.sendall(b"\5\0\0\1\0\0\0\0" + struct.pack(">H", door.getsockname()[1]))
            while True:
                ready, _, _ = select.select([self.request, door, *ways], [], [], 60)
                if not ready or self.request in ready:
                    return
                for side in ready:
                    data, sender = side.recvfrom(65536)
                    if side is door:
                        client = sender
                        if data[3] == 1:
                            host, rest = socket.inet_ntoa(data[4:8]), data[8:]
                        elif data[3] == 3:
                            host, rest = data[5:5 + data[4]].decode(), data[5 + data[4]:]
                        else:
                            continue
                        port, = struct.unpack(">H", rest[:2])
                        self.server.note(f"udp {host}:{port}")
                        if port == 7: # the old service that sends everything back
                            door.sendto(data, client)
                            continue
                        way = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
                        way.connect((host, port))
                        way.send(rest[2:])
                        ways[way] = (client, data[:len(data) - len(rest) + 2])
                    else:
                        client, head = ways[side]
                        door.sendto(head + data, client)


class Provider(http.server.ThreadingHTTPServer):
    """Hands out the subscription."""
    daemon_threads = True

    def __init__(self, port):
        self.links, self.routing, self.asked, self.title = [], None, [], "Проверка"
        self.configs = None # whole configurations of Xray, which only Happ gets
        self.is_picky = False # answers other apps than Feno with an error
        self.release, self.package, self.taken = None, None, [] # what stands for the latest release of GitHub: a version, a file, and who took what
        self.hold = 0 # so many seconds the package takes
        super().__init__(("127.0.0.1", port), ProviderHandler)
        threading.Thread(target=self.serve_forever, daemon=True).start()


class ProviderHandler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/sub":
            return self.release()
        self.server.asked.append(dict(self.headers))
        if self.server.is_picky and not self.headers.get("User-Agent", "").startswith("FenOsa/"):
            return self.send_error(502)
        self.send_response(200)
        self.send_header("profile-title", "base64:" + base64.b64encode(self.server.title.encode()).decode())
        self.send_header("subscription-userinfo", "upload=1073741824; download=5368709120; total=107374182400; expire=1893456000")
        if self.server.routing:
            self.send_header("routing", "happ://routing/add/" + base64.b64encode(json.dumps(self.server.routing).encode()).decode())
        self.end_headers()
        whole = self.server.configs and self.headers.get("User-Agent", "").startswith("Happ/")
        self.wfile.write((json.dumps(self.server.configs) if whole else "\n".join(self.server.links)).encode())

    def release(self):
        """Answers as GitHub does about the latest release. The app is built with this address: see fenoReleases in build.gradle.kts."""
        names = ["Feno-android.apk"] + [f"Feno-android-{kind}.apk" for kind in ("arm64-v8a", "armeabi-v7a", "x86_64", "x86")]
        folder, name = self.path.rsplit("/", 1)
        if self.path == "/latest/download/SHA256SUMS" and self.server.release:
            self.send_response(302)
            self.send_header("Location", f"http://127.0.0.1:{self.server.server_port}/download/v{self.server.release}/SHA256SUMS")
            self.send_header("Content-Length", "0")
            return self.end_headers()
        if folder != f"/download/v{self.server.release}":
            return self.send_error(404)
        if name == "SHA256SUMS":
            with open(self.server.package, "rb") as file:
                digest = hashlib.sha256(file.read()).hexdigest()
            answer = "".join(f"{digest}  {n}\n" for n in names).encode()
        elif name in names:
            with open(self.server.package, "rb") as file:
                answer = file.read()
        else:
            return self.send_error(404)
        self.server.taken.append(name)
        self.send_response(200)
        self.send_header("Content-Length", str(len(answer)))
        self.end_headers()
        if name in names and self.server.hold:
            piece = len(answer) // 40 + 1
            for begin in range(0, len(answer), piece):
                self.wfile.write(answer[begin:begin + piece])
                time.sleep(self.server.hold / 40)
        else:
            self.wfile.write(answer)

    def log_message(self, *_):
        pass


def real_servers(host, folder, sing_box, xray, exit_port):
    """The protocols that providers use, each with a real server on this computer. All of them leave through the SOCKS server."""
    links = []
    run = lambda *command: subprocess.run(command, check=True, capture_output=True, text=True).stdout

    def serve(program, name):
        server = subprocess.Popen([program, "run", "-c", f"{folder}/{name}.json"], stdout=open(f"{folder}/{name}.log", "w"), stderr=subprocess.STDOUT)
        atexit.register(server.kill) # one that stays would answer the next run with its old keys
        time.sleep(1)
        if server.poll() is not None:
            raise SystemExit(f"{name} does not run: " + open(f"{folder}/{name}.log").read()[-600:])

    if not sing_box:
        return links
    certificate, key = f"{folder}/cert.pem", f"{folder}/key.pem"
    run("openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes", "-days", "30", "-subj", "/CN=feno.test",
        "-addext", "subjectAltName=DNS:feno.test", "-keyout", key, "-out", certificate)
    pair = dict(line.split(": ") for line in run(sing_box, "generate", "reality-keypair").strip().splitlines())
    tls = {"enabled": True, "server_name": "feno.test", "certificate_path": certificate, "key_path": key}
    site = "www.microsoft.com"
    reality = {"enabled": True, "server_name": site, "reality": {
        "enabled": True, "handshake": {"server": site, "server_port": 443}, "private_key": pair["PrivateKey"], "short_id": ["ab12"]}}
    inbounds = [
        {"type": "vless", "listen_port": 9001, "users": [{"uuid": UUID, "flow": "xtls-rprx-vision"}], "tls": reality},
        {"type": "trojan", "listen_port": 9002, "users": [{"password": "pw"}], "tls": tls, "transport": {"type": "ws", "path": "/ws"}},
        {"type": "hysteria2", "listen_port": 9003, "users": [{"password": "pw"}], "tls": {**tls, "alpn": ["h3"]}},
        {"type": "tuic", "listen_port": 9004, "users": [{"uuid": UUID, "password": "pw"}], "congestion_control": "bbr", "tls": {**tls, "alpn": ["h3"]}},
        {"type": "shadowsocks", "listen_port": 9005, "method": "chacha20-ietf-poly1305", "password": "pw"},
        {"type": "vmess", "listen_port": 9006, "users": [{"uuid": UUID}], "transport": {"type": "grpc", "service_name": "g"}, "tls": tls},
    ]
    config = {"log": {"level": "info"}, "inbounds": [{**item, "tag": str(item["listen_port"]), "listen": "0.0.0.0"} for item in inbounds],
              "outbounds": [{"type": "socks", "tag": "out", "server": "127.0.0.1", "server_port": exit_port}]}
    json.dump(config, open(f"{folder}/sing-box.json", "w"))
    serve(sing_box, "sing-box")
    vmess = {"v": "2", "ps": "🇳🇱 Нидерланды VMess", "add": host, "port": "9006", "id": UUID, "aid": 0, "net": "grpc", "path": "g", "tls": "tls", "sni": "feno.test", "allowInsecure": 1}
    links += [
        f"vless://{UUID}@{host}:9001?type=tcp&security=reality&pbk={pair['PublicKey']}&fp=chrome&sni={site}&sid=ab12&flow=xtls-rprx-vision#🇩🇪 Германия Reality",
        f"trojan://pw@{host}:9002?type=ws&security=tls&path=%2Fws&sni=feno.test&allowInsecure=1#🇫🇮 Финляндия Trojan",
        f"hysteria2://pw@{host}:9003?sni=feno.test&insecure=1#🇸🇪 Швеция Hysteria",
        f"tuic://{UUID}:pw@{host}:9004?congestion_control=bbr&alpn=h3&sni=feno.test&allow_insecure=1#🇵🇱 Польша TUIC",
        "ss://" + base64.urlsafe_b64encode(b"chacha20-ietf-poly1305:pw").decode().rstrip("=") + f"@{host}:9005#🇫🇷 Франция Shadowsocks",
        "vmess://" + base64.b64encode(json.dumps(vmess).encode()).decode(),
    ]
    if xray:
        pair = dict(re.findall(r"^(\w+)[^:]*:\s*(\S+)", run(xray, "x25519"), re.M))
        private, public = pair.get("PrivateKey") or pair.get("Private"), pair.get("Password") or pair.get("PublicKey") or pair.get("Public")
        config = {"log": {"loglevel": "info"}, "inbounds": [{
            "listen": "0.0.0.0", "port": 9007, "protocol": "vless", "settings": {"clients": [{"id": UUID}], "decryption": "none"},
            "streamSettings": {"network": "xhttp", "xhttpSettings": {"path": "/x"}, "security": "reality", "realitySettings": {
                "dest": site + ":443", "serverNames": [site], "privateKey": private, "shortIds": ["ab12"]}}}],
            "outbounds": [{"protocol": "socks", "settings": {"address": "127.0.0.1", "port": exit_port}}]}
        # Many providers let only a recent Xray in. sing-box calls itself 1.8.2 and gets no answer.
        config["inbounds"].append({
            "listen": "0.0.0.0", "port": 9008, "protocol": "vless", "settings": {"clients": [{"id": UUID, "flow": "xtls-rprx-vision"}], "decryption": "none"},
            "streamSettings": {"network": "raw", "security": "reality", "realitySettings": {
                "dest": site + ":443", "serverNames": [site], "privateKey": private, "shortIds": ["ab12"], "minClientVer": "26.0.0"}}})
        config["inbounds"].append({
            "listen": "0.0.0.0", "port": 9009, "protocol": "vless", "settings": {"clients": [{"id": UUID}], "decryption": "none"},
            "streamSettings": {"network": "grpc", "grpcSettings": {"serviceName": "way"}, "security": "reality", "realitySettings": {
                "dest": site + ":443", "serverNames": [site], "privateKey": private, "shortIds": ["ab12"], "minClientVer": "26.0.0"}}})
        json.dump(config, open(f"{folder}/xray.json", "w"))
        serve(xray, "xray")
        at = next(i for i, link in enumerate(links) if link.endswith("Германия Reality"))
        links[at] = f"vless://{UUID}@{host}:9008?type=tcp&security=reality&pbk={public}&fp=chrome&sni={site}&sid=ab12&flow=xtls-rprx-vision#🇩🇪 Германия Reality"
        links.append(f"vless://{UUID}@{host}:9007?type=xhttp&security=reality&pbk={public}&fp=chrome&sni={site}&sid=ab12&path=%2Fx&mode=auto#🇺🇸 США XHTTP")
        links.append(f"vless://{UUID}@{host}:9009?type=grpc&security=reality&pbk={public}&fp=chrome&sni={site}&sid=ab12&serviceName=way#🇦🇹 Австрия gRPC")
    return links


# ---------------------------------------------------------------- the phone

class Phone:
    def __init__(self, shots, slow=1):
        self.shots, self.count, self.slow = shots, 0, slow
        self.api = int(self.shell("getprop ro.build.version.sdk"))

    def adb(self, *command, check=True, timeout=600):
        done = subprocess.run(["adb", *command], capture_output=True, timeout=timeout)
        text = done.stdout.decode("utf-8", "replace").replace("\r\n", "\n")
        if check and done.returncode:
            raise Failed(f"adb {' '.join(command)}: {text}{done.stderr.decode('utf-8', 'replace')}")
        return text

    def shell(self, command, check=True):
        return self.adb("shell", command, check=check).strip()

    def look(self):
        """Everything on the screen, from top to bottom of the tree."""
        for _ in range(4 * self.slow):
            text = self.shell(f"am instrument -w -r {PROBE}.eye/{PROBE}.Eye", check=False)
            found = re.search(r"screen=([A-Za-z0-9+/=]+)", text)
            if found:
                nodes = json.loads(base64.b64decode(found[1]))
                if any(re.search(r"\bFeno (has stopped|keeps stopping|isn.t responding)", n["text"]) for n in nodes):
                    self.shot("crash")
                    left, top, right, bottom = [n for n in nodes if n["kind"] == "Button"][-1]["place"]
                    self.shell(f"input tap {(left + right) // 2} {(top + bottom) // 2}")
                    raise Failed("Feno has crashed\n" + self.crash())
                return nodes
            time.sleep(1)
        raise Failed("the screen cannot be read: " + text[-600:])

    def crash(self):
        """What the log says about the last crash."""
        log = self.adb("logcat", "-d", check=False)
        places = [m.start() for m in re.finditer(r"^.*(?:FATAL EXCEPTION|Fatal signal|ANR in " + re.escape(APP) + ")", log, re.M)]
        return log[places[-1]:][:4000] if places else "nothing in the log"

    @staticmethod
    def fits(node, label):
        if callable(label):
            return label(node)
        values = (node["text"], node["about"])
        return any(label.search(v) for v in values) if isinstance(label, re.Pattern) else label in values

    def find(self, label, nodes=None):
        return next((n for n in (nodes if nodes is not None else self.look()) if self.fits(n, label)), None)

    def wait(self, label, seconds=15, gone=False):
        end = time.time() + seconds * self.slow
        while True:
            nodes = self.look()
            node = self.find(label, nodes)
            if bool(node) != gone:
                return node
            if time.time() > end:
                self.shot("missing")
                words = [n["text"] or n["about"] for n in nodes if n["text"] or n["about"]]
                raise Failed(f"{'still there' if gone else 'not found'}: {label}\n    on the screen: {words}")
            time.sleep(0.4)

    def tap(self, label, seconds=15, wait=0.5):
        node = self.wait(label, seconds) if not isinstance(label, dict) else label
        left, top, right, bottom = node["place"]
        self.shell(f"input tap {(left + right) // 2} {(top + bottom) // 2}")
        time.sleep(wait)
        return node

    def restart(self):
        self.adb("reboot")
        time.sleep(15)
        self.adb("wait-for-device")
        for _ in range(100 * self.slow):
            if self.shell("getprop sys.boot_completed", check=False) == "1":
                break
            time.sleep(3)
        time.sleep(12)
        self.adb("reverse", "tcp:8000", "tcp:8000")
        self.shell("input keyevent 82")

    def keyboard(self, on):
        """Android reports a keyboard that nobody sees as shown, so the checks do without one: text comes by adb anyway."""
        if not on:
            self.keyboards = self.shell("ime list -s").split()
        for name in self.keyboards:
            self.shell(f"ime {'enable' if on else 'disable'} {name}")
        if on and self.keyboards:
            self.shell(f"ime set {self.keyboards[0]}")

    def type(self, text):
        self.shell("input text '" + text.replace("%", "\\%").replace(" ", "%s").replace("&", "\\&") + "'")
        time.sleep(0.4)

    def back(self):
        self.shell("input keyevent 4")
        time.sleep(0.6)

    def close(self, title):
        """Goes back until the panel is gone; the first time may only hide the keyboard."""
        for _ in range(3):
            if not self.find(title):
                return
            self.back()
        self.wait(title, 3, gone=True)

    def swipe_down(self):
        width, height = self.size()
        self.shell(f"input swipe {width // 2} {height * 4 // 10} {width // 2} {height * 8 // 10} 300")
        time.sleep(0.7)

    def swipe_up(self):
        width, height = self.size()
        self.shell(f"input swipe {width // 2} {height * 7 // 10} {width // 2} {height * 3 // 10} 400")
        time.sleep(0.7)

    def size(self):
        return tuple(map(int, re.findall(r"(\d+)x(\d+)", self.shell("wm size"))[-1]))

    def shot(self, name):
        self.count += 1
        path = f"{self.shots}/{self.count:02d}-{name}.png"
        self.screen(path, "-p")

    def screen(self, path, kind=""):
        """Not every emulator has a memory card, and on Android 5.0 the command itself crashes now and then."""
        there = "/data/local/tmp/feno.screen"
        for _ in range(4):
            self.shell(f"rm -f {there}; screencap {kind} {there}", check=False)
            self.adb("pull", there, path, check=False)
            if os.path.exists(path) and os.path.getsize(path) > 1000:
                return
            time.sleep(1)
        print("    no picture of the screen", flush=True)

    def colour(self, place, across, down):
        """What is on the screen at a part of the width and the height of a place: red, green, blue."""
        left, top, right, bottom = place
        x, y = int(left + (right - left) * across), int(top + (bottom - top) * down)
        with tempfile.TemporaryDirectory() as folder:
            self.screen(f"{folder}/raw")
            data = open(f"{folder}/raw", "rb").read()
        width, height = struct.unpack("<II", data[:8])
        at = len(data) - width * height * 4 + (y * width + x) * 4 # what is in front of the pixels has grown with Android
        return tuple(data[at:at + 3])

    def open(self):
        try:
            self.adb("shell", f"am start -W -n {APP}/.MainActivity", timeout=40)
        except subprocess.TimeoutExpired: # Android 8 can wait for ever, although Feno is there
            pass
        time.sleep(1)


class Checks:
    def __init__(self, phone, exit_server, provider, options):
        self.phone, self.exit, self.provider, self.options = phone, exit_server, provider, options

    def ask(self, who, site="example.com", tries=2):
        """Lets a test app open a site. Returns "vpn", "direct" or "none"."""
        for attempt in range(tries):
            mark = uuid.uuid4().hex[:12]
            self.phone.shell(f"am start -S -n {PROBE}.{who}/{PROBE}.Ask --es url 'http://{site}/?feno={mark}' --es id {mark}")
            end = time.time() + 20 * self.phone.slow
            answer = None
            while time.time() < end and not answer:
                time.sleep(0.4)
                found = re.search(mark + r" (.+)", self.phone.shell("logcat -d -s FenoProbe:I"))
                answer = found and found[1].strip()
            if self.exit.saw(mark):
                way = "vpn"
            elif answer and not answer.startswith("no"):
                way = "direct"
            else:
                way = "none"
            if way != "none" or attempt == tries - 1:
                print(f"    {who} → {site}: {way} ({answer})", flush=True)
                self.answer = answer
                return way

    def secure(self, who):
        """With HTTPS an app sends several pieces one after another. An old phone may not know the certificate; the connection is there then too."""
        mark = uuid.uuid4().hex[:12]
        self.phone.shell(f"am start -S -n {PROBE}.{who}/{PROBE}.Ask --es url 'https://example.com/?feno={mark}' --es id {mark}")
        for _ in range(int(40 * self.phone.slow)):
            time.sleep(0.5)
            found = re.search(mark + r" (.+)", self.phone.shell("logcat -d -s FenoProbe:I"))
            if found:
                print(f"    {who} → https://example.com: {found[1].strip()}", flush=True)
                if found[1].startswith("no") and "ertificate" not in found[1] and "Trust anchor" not in found[1]:
                    raise Failed(f"HTTPS does not work: {found[1].strip()}")
                return
        raise Failed("no answer with HTTPS")

    def datagrams(self, who):
        """UDP goes through the VPN there and back."""
        mark = uuid.uuid4().hex[:12]
        self.phone.shell(f"am start -S -n {PROBE}.{who}/{PROBE}.Ask --es udp {mark}")
        for _ in range(int(30 * self.phone.slow)):
            time.sleep(0.5)
            found = re.search(mark + r" udp (\d+)", self.phone.shell("logcat -d -s FenoProbe:I"))
            if found:
                print(f"    {who} → UDP: {found[1]} of 20 have come back", flush=True)
                if int(found[1]) < 10 or not self.exit.saw("udp 1.1.1.1:7"):
                    break
                return
        raise Failed("UDP does not go through the VPN")

    def goes(self, who, site, way):
        got = self.ask(who, site)
        if got != way or way == "vpn" and self.answer.startswith("no"):
            raise Failed(f"{who} → {site} must go {way}, but: {got} ({self.answer})")

    def page(self, name):
        if self.phone.find("Подключение") is None:
            self.phone.open()
        nodes = [n for n in self.phone.look() if n["about"] == name]
        self.phone.tap(nodes[-1])

    def reach(self, label, swipe=None):
        """Scrolls until the row is above the tabs at the bottom: a tap on what they cover would open one of them."""
        for step in range(14):
            nodes = self.phone.look()
            row = self.phone.find(label, nodes)
            if row and self.clear(row, nodes):
                return row
            if step == 6: # it may be above: a page keeps its place
                self.to_the_top()
            else:
                (swipe if swipe and step < 6 else self.phone.swipe_up)()

    def clear(self, node, nodes):
        """Nothing covers it: neither the tabs below, nor the edge above."""
        tabs = [n["place"][1] for n in nodes if n["about"] == "Подключение"]
        left, top, right, bottom = node["place"]
        return bottom - top > 20 and bottom < (tabs[-1] if tabs else self.phone.size()[1] * 0.8)

    def applied(self):
        """The connection takes over new lists by itself, a moment later."""
        time.sleep(1.5 * self.phone.slow)
        self.phone.open()
        self.page("Подключение")
        self.connected(30)

    def connected(self, seconds=30):
        """What stands above the list tells about the connection. The page keeps its place, so it may have to be brought back."""
        if not self.phone.find(re.compile("^Подключено")):
            self.to_the_top()
        self.phone.wait(re.compile("^Подключено"), seconds)

    # ---- scenarios, in this order

    def start(self):
        """A new user adds a subscription."""
        p = self.phone
        p.open()
        p.wait("Добавьте подписку")
        p.shot("empty")
        p.tap("Добавить подписку" if p.find("Добавить подписку") else "Список подписок")
        p.tap("Ссылка или ключ от провайдера")
        p.type("not-a-link")
        p.tap("Добавить")
        p.wait(re.compile("не похоже на ссылку"))
        p.shot("wrong-link")
        p.close("Новая подписка")
        p.tap("Добавить подписку" if p.find("Добавить подписку") else "Список подписок")
        p.tap("Ссылка или ключ от провайдера")
        p.type("http://127.0.0.1:8000/sub")
        p.tap("Добавить")
        p.wait("Проверка", 30)
        if not any(h.get("x-hwid") for h in self.provider.asked) and any(h.get("User-Agent", "").startswith("FenOsa/") for h in self.provider.asked):
            print("    no device id over plain http, as intended")
        self.seek("Простой сервер")
        p.shot("servers")
        if [n["text"] for n in p.look() if re.search("[\U0001F1E6-\U0001F1FF]", n["text"])]:
            raise Failed("a flag stands in the name of a server, beside the picture of it")
        self.to_the_top()

    # What stands below the name of each server that real_servers() makes.
    WORDS = {"Простой сервер": "SOCKS", "Германия Reality": "VLESS · TCP · REALITY", "Финляндия Trojan": "Trojan · WS · TLS", "Швеция Hysteria": "Hysteria2 · TLS",
             "Польша TUIC": "TUIC · TLS", "Франция Shadowsocks": "Shadowsocks", "Нидерланды VMess": "VMess · gRPC · TLS", "США XHTTP": "VLESS · XHTTP · REALITY",
             "Австрия gRPC": "VLESS · gRPC · REALITY"}

    def refresh_ping(self):
        """A refresh checks no servers by default and the whole updated list when enabled."""
        p, original = self.phone, self.provider.links

        def toggle():
            self.page("Настройки")
            p.tap(self.reach("Проверять пинг после обновления"))
            self.page("Подключение")

        def update(names):
            self.provider.links = [f"socks5://{self.options.host}:1080#{name}" for name in names]
            self.to_the_top()
            p.tap("Обновить подписку")
            p.wait(names[-1], 30)

        names = ["Первый сервер", "Второй сервер"]
        try:
            update(names)
            if p.find("Остановить проверку") or any(self.seek(name)["about"] != name for name in names):
                raise Failed("a subscription refresh triggered a check by default")
            toggle()
            try:
                names.append("Третий сервер")
                update(names)
                for name in names:
                    self.answers(name, "a refresh must check every server, including unchanged ones")
                p.wait("Проверить задержку")
            finally:
                toggle()
        finally:
            self.provider.links = original
            self.to_the_top()
            p.tap("Обновить подписку")
            p.wait("Простой сервер", 30)

    def refresh_saved(self):
        """Without a connection a provider that the phone cannot reach is asked through a saved server."""
        p, original, seen = self.phone, self.provider.links, len(self.exit.seen)
        first = f"socks5://{self.options.host}:1080#Через запас"
        dead = f"socks5://{self.options.host}:1#Мёртвый"
        try:
            p.adb("reverse", "--remove", "tcp:8000")
            self.provider.links = [first]
            self.to_the_top()
            p.tap("Обновить подписку")
            p.wait("Через запас", 60)
            if not any("127.0.0.1:8000 GET /sub" in line for line in self.exit.seen[seen:]):
                raise Failed("the subscription did not come through the saved server")
            if "tun0" in p.shell("ip addr || cat /proc/net/dev", check=False) or not p.find("Отключено"):
                raise Failed("the update has switched the VPN on")
            self.provider.links = [dead]
            p.tap("Обновить подписку")
            p.wait("Мёртвый", 60)
            self.provider.links = original
            p.tap("Обновить подписку")
            time.sleep(40)
            if not p.find("Мёртвый"):
                raise Failed("a failed update has taken the servers away")
        finally:
            self.provider.links = original
            p.adb("reverse", "tcp:8000", "tcp:8000")
            self.to_the_top()
            p.tap("Обновить подписку", 60)
            p.wait("Простой сервер", 60)

    def latency(self):
        """Every kind of server answers, and below its name stands how it works."""
        p = self.phone
        p.tap("Проверить задержку")
        p.wait("Остановить проверку", 10, gone=True) if p.find("Остановить проверку") else None
        time.sleep(3)
        p.wait("Проверить задержку", 60)
        seen, words = {}, set()
        lines = self.WORDS if len(self.provider.links) > 1 else {"Простой сервер": "SOCKS"}
        for _ in range(4):
            nodes = p.look()
            words |= {n["text"] for n in nodes}
            for node in nodes:
                found = re.match(r"(.+?), (?:.+, )?(\d+ мс|нет ответа)$", node["about"])
                if found:
                    seen[found[1]] = found[2]
            missing = {name: line for name, line in lines.items() if line not in words}
            if len(seen) >= len(self.provider.links) and not missing: # the line of a row at the edge can still be hidden
                break
            p.swipe_up()
        p.shot("latency")
        print("    " + json.dumps(seen, ensure_ascii=False))
        silent = [name for name, answer in seen.items() if not answer.endswith("мс")]
        if silent or len(seen) < len(self.provider.links):
            raise Failed(f"no answer from {silent}; {len(seen)} of {len(self.provider.links)} servers on the list")
        if missing:
            raise Failed(f"not below the names: {missing}")

    def measured(self):
        """Lets Feno ask all servers, and returns how many of the first ones on the list have answered, and what has gone through the VPN for it."""
        p = self.phone
        p.open()
        self.page("Подключение")
        self.to_the_top()
        before = len(self.exit.seen)
        p.tap("Проверить задержку", wait=3)
        p.wait("Проверить задержку", 90)
        rows = {}
        for _ in range(4):
            for node in p.look():
                found = re.match(r"(.+?), (?:.+, )?(\d+ мс|нет ответа)$", node["about"])
                if found:
                    rows[found[1]] = found[2].endswith("мс")
            p.swipe_up()
        self.to_the_top()
        own = [line for line in self.exit.seen[before:] if re.search(re.escape(self.options.host) + r":(1080|90\d\d)", line)]
        return sum(rows.values()), len(rows), own

    def honest(self):
        """The latency is that of the server itself: the check goes past Feno's VPN. Behind the VPN of another app Feno says so, and works after it."""
        p = self.phone
        self.page("Подключение")
        self.pick("Простой сервер")
        self.to_the_top()
        if p.find("Подключиться"):
            p.tap("Подключиться", wait=1.5)
            self.consent()
        self.connected(40)
        self.goes("one", "example.com", "vpn")
        good, count, own = self.measured()
        print(f"    with the VPN of Feno: {good} of {count} have answered, through the VPN went {own}")
        if good != count or not count or own:
            raise Failed("the check does not go past the VPN")
        p.shell(f"appops set {PROBE}.two ACTIVATE_VPN allow", check=False)
        mark = uuid.uuid4().hex[:12]
        p.shell(f"am start -S -n {PROBE}.two/{PROBE}.Ask --es vpn {mark}")
        time.sleep(4)
        if f"{mark} vpn starts" not in p.shell("logcat -d -s FenoProbe:I"):
            return print("    this Android does not let the other app open its VPN by itself")
        p.open()
        p.wait("Отключено", 20)
        self.to_the_top()
        p.tap("Проверить задержку", wait=1)
        p.shot("behind-another-vpn")
        p.wait("Проверить задержку", 90)
        said = [line for line in self.journal() if "VPN другого приложения" in line]
        print("    behind the VPN of another app: " + (said[-1] if said else "nothing is said"))
        if p.api >= 23 and not said:
            raise Failed("Feno does not tell of the other VPN")
        self.page("Подключение")
        self.to_the_top()
        p.tap("Подключиться", wait=1.5)
        self.consent()
        self.connected(40)
        good, count, own = self.measured()
        print(f"    after the VPN of another app: {good} of {count} have answered, through the VPN went {own}")
        if good != count or not count or own:
            raise Failed("the check does not work after another VPN")

    def group(self):
        """The toolbar leads directly to the server list, even after restarting."""
        p = self.phone
        p.shell(f"am force-stop {APP}")
        p.open()
        p.wait("Сортировка серверов")
        self.seek("Простой сервер")
        p.wait("Выберите сервер", gone=True)
        p.wait(re.compile("(показать|скрыть) список$"), gone=True)
        p.shot("server-list")
        self.to_the_top()

    def button(self, label, wanted):
        """The round button tells by its colour whether there is a connection."""
        time.sleep(1)
        red, green, blue = found = self.phone.colour(self.phone.wait(label)["place"], 17 / 156, 0.5) # centre of the coloured ring
        name = "red" if red > max(green, blue) + 60 else "blue" if blue > red + 40 and blue > green + 20 else "neither"
        print(f"    the button «{label}» is {name} {found}", flush=True)
        if name != wanted:
            raise Failed(f"the button must be {wanted}")

    def connect(self):
        """All traffic goes through the VPN."""
        p = self.phone
        p.shell(f"am force-stop {APP}")
        p.open()
        self.page("Через VPN")
        p.wait(re.compile("^Весь трафик идёт через VPN"))
        p.tap("Выбранные")
        p.wait(re.compile("^Пока ничего не выбрано"))  # still routes both probes via VPN
        self.page("Подключение")
        self.pick("Простой сервер")
        self.to_the_top() # where the button is
        self.button("Подключиться", "red")
        p.tap("Подключиться", wait=1.5)
        self.consent()
        p.wait(re.compile("^Подключено"), 40)
        time.sleep(1.5)
        p.shot("connected")
        self.button("Отключиться", "blue")
        self.goes("one", "example.com", "vpn")
        self.goes("two", "example.org", "vpn")
        self.secure("one")
        self.datagrams("one")

    def consent(self):
        p = self.phone
        for _ in range(4):
            nodes = p.look()
            question = next((n for n in nodes if n["app"] == "com.android.vpndialogs"), None)
            if question:
                p.shot("consent")
                p.tap(next(n for n in nodes if n["kind"] == "Button" and n["text"].upper() in ("OK", "ОК")), wait=1.5)
            notes = p.find(re.compile("^(Allow|Разрешить)$", re.I), nodes)
            if notes:
                p.shot("notes")
                p.tap(notes, wait=1)
            if p.find(re.compile("^Подключено"), nodes):
                break
            time.sleep(1)

    def pick(self, name):
        return self.phone.tap(self.seek(name))

    def to_the_top(self):
        for _ in range(3):
            self.phone.swipe_down()

    def seek(self, name):
        """The list is sorted by latency, so on a small screen any server may be below the edge."""
        # The name alone stands above the list too, but without a description.
        node = self.reach(lambda n: re.match(re.escape(name) + "(,|$)", n["about"]))
        if not node:
            self.phone.shot("missing")
            raise Failed(f"the server {name} is not on the list")
        return node

    def protocols(self):
        """The connection works with each kind of server."""
        p = self.phone
        wrong = []
        for link in self.provider.links[1:]:
            name = "VMess" if link.startswith("vmess") else link.rsplit(" ", 1)[-1]
            full = {"Reality": "Германия Reality", "Trojan": "Финляндия Trojan", "Hysteria": "Швеция Hysteria", "TUIC": "Польша TUIC",
                    "Shadowsocks": "Франция Shadowsocks", "VMess": "Нидерланды VMess", "XHTTP": "США XHTTP",
                    "gRPC": "Австрия gRPC"}[name]
            p.shell(f"am force-stop {PROBE}.one")
            p.open()
            self.pick(full)
            time.sleep(2.5)
            way = self.ask("one", "example.com", tries=3)
            if way != "vpn" or self.answer.startswith("no"):
                wrong.append(f"{full}: {way} ({self.answer})")
                p.open()
                p.shot("protocol-" + name)
        p.open()
        self.page("Подключение")
        for _ in range(4):
            width, height = p.size()
            p.shell(f"input swipe {width // 2} {height * 4 // 10} {width // 2} {height * 8 // 10} 200")
        self.pick("Простой сервер")
        self.connected()
        if wrong:
            raise Failed("; ".join(wrong))

    def auto(self):
        """Servers that a provider describes better to other apps. One chooses the best of many by itself: its link has one silent address, the whole
        choice comes for Happ alone. The other has a link that does not answer, and Feno finds out by itself that the words for Happ do."""
        p, host, name, silent, links = self.phone, self.options.host, "Лучший сервер", "Тихий сервер", self.provider.links
        way = lambda n, port: {"tag": f"proxy-{n}", "protocol": "socks", "settings": {"servers": [{"address": host, "port": port}]}}
        dead = f"vless://{UUID}@{host}:9?type=tcp&security=reality&pbk=Z84J2IelR9ch3k8VtlVhhs5ycBUlXA7wHBWcBrjqnAw&sni=feno.test"
        mute = "Немой сервер" # in both words
        self.provider.links = [f"{dead}#🇪🇺 {name}", f"{dead}#🇸🇪 {silent}", f"{dead}#🇫🇮 {mute}"] + links
        self.provider.configs = [{
            "remarks": f"🇪🇺 {name}", "outbounds": [way(1, 9), way(2, 1080), {"tag": "direct", "protocol": "freedom"}],
            "routing": {"balancers": [{"tag": "best", "selector": ["proxy-"], "fallbackTag": "proxy-1", "strategy": {"type": "leastPing"}}],
                        "rules": [{"type": "field", "network": "tcp,udp", "balancerTag": "best"}]},
            "burstObservatory": {"subjectSelector": ["proxy-"], "pingConfig": {
                "destination": "https://www.gstatic.com/generate_204", "interval": "1m", "timeout": "5s", "sampling": 1}}},
            {"remarks": f"🇸🇪 {silent}", "outbounds": [way(1, 1080), {"tag": "direct", "protocol": "freedom"}]},
            {"remarks": f"🇫🇮 {mute}", "outbounds": [way(1, 9), {"tag": "direct", "protocol": "freedom"}]}]
        self.provider.asked.clear()
        try:
            p.open()
            self.page("Подключение")
            self.to_the_top()
            p.tap("Обновить подписку", wait=3)
            self.seek(name)
            print("    asked as", [h.get("User-Agent") for h in self.provider.asked])
            self.to_the_top()
            p.tap("Проверить задержку", wait=3)
            p.wait("Проверить задержку", 60)
            row = self.seek(name)
            p.shot("auto")
            if not re.search(r", \d+ мс", row["about"]):
                raise Failed(f"no latency of the server that chooses by itself: {row['about']}")
            self.answers(silent, "the words for Happ are tried without anybody asking")
            self.answers(mute, "a server that is silent in both words", says="нет ответа")
            reasons = [line for line in self.journal() if f"{mute}» не отвечает: " in line]
            print("    the log says why:", reasons[-1:], flush=True)
            if not reasons:
                raise Failed("the log does not say why the server is silent")
            self.page("Подключение")
            # The provider does not tell them the next time: what works has to stay.
            self.provider.is_picky = True
            self.to_the_top()
            p.tap("Обновить подписку", wait=5)
            self.to_the_top()
            p.tap("Проверить задержку", wait=3)
            p.wait("Проверить задержку", 60)
            self.answers(name, "the server that chooses by itself is still there")
            self.answers(silent, "the words for Happ are still there")
            self.provider.is_picky = False
            self.pick(name)
            time.sleep(3)
            self.goes("one", "example.com", "vpn")
            p.open()
            self.connected()
        finally:
            self.provider.links, self.provider.configs, self.provider.is_picky = links, None, False
            p.open()
            self.to_the_top()
            p.tap("Обновить подписку", wait=3)
            self.pick("Простой сервер")
            self.connected()

    def crowd(self):
        """A list as long as those of real providers: every server that works answers, also one with a name for its address, and beside servers that
        ask all the others to choose the best of them."""
        p, host, links = self.phone, self.options.host, self.provider.links
        vision, grpc = (next((link for link in links if link.endswith(end)), None) for end in ("Германия Reality", "Австрия gRPC"))
        if not vision or not grpc:
            return print("    this needs --xray")

        def way(link, tag="proxy"):
            url = urllib.parse.urlsplit(link)
            has = dict(urllib.parse.parse_qsl(url.query))
            user = {"id": url.username, "encryption": "none", **({"flow": has["flow"]} if "flow" in has else {})}
            return {"tag": tag, "protocol": "vless", "settings": {"vnext": [{"address": url.hostname, "port": url.port, "users": [user]}]}, "streamSettings": {
                "network": has["type"], "security": "reality", "realitySettings": {"serverName": has["sni"], "publicKey": has["pbk"], "shortId": has["sid"],
                                                                                  "fingerprint": has["fp"]},
                **({"grpcSettings": {"serviceName": has["serviceName"]}} if "serviceName" in has else {})}}

        def called(link, name, address=host):
            return link.split("#")[0].replace(f"@{host}:", f"@{address}:") + "#" + name

        direct = {"tag": "direct", "protocol": "freedom"}
        plain = [called(vision, f"Обычный {i}") for i in range(1, 31)] + [called(grpc, f"Белый {i}") for i in range(1, 5)]
        for address in self.options.named:
            plain += [called(vision, f"Имя {address}", address), called(grpc, f"Имя {address} gRPC", address)]
        chooser = lambda name, ways: {
            "remarks": name, "outbounds": ways + [direct],
            "routing": {"balancers": [{"tag": "best", "selector": ["proxy-"], "fallbackTag": "proxy-0", "strategy": {"type": "leastPing"}}],
                        "rules": [{"type": "field", "network": "tcp,udp", "balancerTag": "best"}]},
            "burstObservatory": {"subjectSelector": ["proxy-"], "pingConfig": {
                "destination": "https://www.gstatic.com/generate_204", "interval": "1m", "timeout": "5s", "sampling": 1}}}
        dead = called(vision, "").split("#")[0].replace(":9008?", ":9?")
        autos = {f"Авто {n + 1}": [way(plain[i], f"proxy-{i - n}") for i in range(n, n + 17 + n)] for n in range(8)}
        self.provider.links = [f"{dead}#{name}" for name in autos] + plain
        self.provider.configs = [chooser(name, ways) for name, ways in autos.items()] + [
            {"remarks": urllib.parse.urlsplit(link).fragment, "outbounds": [way(link), direct]} for link in plain]
        try:
            p.open()
            self.page("Подключение")
            self.to_the_top()
            p.tap("Обновить подписку", wait=5)
            wrong = set()
            for turn in range(1, 4):
                self.to_the_top()
                started = time.time()
                p.tap("Проверить задержку", wait=0.5 if turn == 2 else 2)
                if turn == 2: # the first turn has left latencies, so that the servers have an order to change
                    self.in_order_meanwhile()
                p.wait("Проверить задержку", 90)
                took = time.time() - started
                time.sleep(2)
                ms = self.saved("state.json")["ms"]
                got = {name: next((v for key, v in ms.items() if key.endswith("|" + name)), None) for name in [
                    urllib.parse.urlsplit(link).fragment for link in self.provider.links]}
                silent = [name for name, value in got.items() if not value]
                print(f"    turn {turn}, {took:.0f} s: {len(got) - len(silent)} of {len(got)} have answered, silent: {silent}; the slowest {max((v or 0) for v in got.values())} ms", flush=True)
                wrong |= set(silent)
            p.shot("crowd")
            if wrong:
                raise Failed(f"no answer from {sorted(wrong)}")
        finally:
            self.provider.links, self.provider.configs = links, None
            p.open()
            self.to_the_top()
            p.tap("Обновить подписку", wait=3)
            self.seek("Простой сервер")

    def in_order_meanwhile(self):
        """The list sorts itself while the answers come in: the latencies rise from the top, and the servers that are still asked come below."""
        p, good, wrong = self.phone, 0, []
        while True:
            nodes = p.look()
            if not p.find("Остановить проверку", nodes):
                break
            found = [re.search(r", (…|\d+ мс|нет ответа)$", node["about"]) for node in nodes]
            shown = [match[1] for match in found if match]
            values = [int(word.split()[0]) if word.endswith("мс") else 10 ** 6 if word == "…" else 10 ** 7 for word in shown]
            if values != sorted(values):
                wrong.append(shown)
            elif any(value < 10 ** 6 for value in values):
                good += 1
        print(f"    during the check the list was seen in order {good} times, out of order {len(wrong)} times {wrong[:2]}", flush=True)
        # One look can fall into the moment in which the rows change.
        if len(wrong) > 1:
            raise Failed(f"the list is out of order while the servers are asked: {wrong}")

    def saved(self, name):
        """What Feno has saved. Emulators let the shell read it."""
        path = f"/data/data/{APP}/files/{name}"
        for command in (f"su 0 cat {path}", f"su root cat {path}", f"cat {path}"):
            text = self.phone.shell(command, check=False)
            if text.startswith("{"):
                return json.loads(text)
        raise Failed(f"{name} cannot be read: {text[:200]}")

    def answers(self, name, what, seconds=60, says=r", \d+ мс"):
        """Waits until the list has a latency of this server."""
        until = time.time() + seconds
        while not re.search(says, (row := self.seek(name))["about"]):
            if time.time() > until:
                self.phone.shot("silent")
                raise Failed(f"{what}: {row['about']}")
            time.sleep(2)

    def icon(self):
        """The icon among the apps of the phone is light or dark as the system is."""
        p = self.phone
        if p.api < 29:
            return print("    this Android has no dark theme of its own")
        wrong = []
        for night, wanted in (("yes", "dark"), ("no", "light"), ("yes", "dark")):
            p.shell(f"cmd uimode night {night}")
            for again in range(8):
                time.sleep(3)
                if again == 4: # the phone may have put Feno to sleep: then it tells the launcher as soon as it is awake
                    p.open()
                    time.sleep(3)
                p.shell("input keyevent 3")
                time.sleep(2)
                width, height = p.size()
                for _ in range(5): # a launcher that is busy with the new theme does not hear the first one
                    p.shell(f"input swipe {width // 2} {height * 8 // 10} {width // 2} {height // 10} 250")
                    time.sleep(2)
                    if p.find("Feno"):
                        break
                node = p.wait("Feno", 20)
                p.shot(f"icon-{wanted}")
                # The letter is in the middle of the picture, so its edge is asked at several places.
                found = [p.colour(node["place"], across, down) for across, down in ((.34, .22), (.66, .5), (.5, .14))]
                got = "dark" if all(max(c) < 70 for c in found) else "light" if all(min(c) > 200 for c in found) else "neither"
                print(f"    the system is {wanted}, the icon is {got} {found}{', after Feno was opened' if again > 3 else ''}", flush=True)
                if got == wanted:
                    break
            else:
                wrong.append(f"{wanted}: {got}")
        p.shell("cmd uimode night no")
        p.open()
        if wrong:
            raise Failed("the icon does not follow the system: " + "; ".join(wrong))

    def switches(self):
        """Many changes of the server in a row: after each one there is an answer."""
        p = self.phone
        p.open()
        self.page("Подключение")
        silent, names = [], ["Германия Reality", "Простой сервер"] if len(self.provider.links) > 1 else ["Простой сервер"]
        for i in range(self.options.changes):
            name = names[i % len(names)]
            if i % 2 == 0:
                self.to_the_top()
            p.tap(self.seek(name), wait=0.2)
            end = time.time() + 14 * p.slow
            while time.time() < end:
                if p.find(re.compile("^" + re.escape(name) + ", Подключён")):
                    break
            else:
                p.shot(f"silent-{i}")
                silent.append(f"{i} {name}")
                print(f"    {i} {name}: " + " / ".join(self.states().values()), flush=True)
                print("    " + " / ".join(self.journal()[-6:]), flush=True)
                p.open()
                self.page("Подключение")
        print(f"    {self.options.changes} changes, {len(silent)} without an answer")
        if silent:
            raise Failed(f"no answer after the changes {silent}")

    def states(self, nodes=None):
        """The servers of the list that are on the screen, from top to bottom: the upper edge of each and what is said about it."""
        return {n["place"][1]: n["about"] for n in nodes or self.phone.look() if n["about"].split(", ")[0] in self.WORDS}

    def steady(self):
        """After a tap on a server the list does not move by itself: the next tap would hit another server."""
        p = self.phone
        p.open()
        self.page("Подключение")
        moved = []
        for name in ["Германия Reality", "Простой сервер"] * 2 if len(self.provider.links) > 1 else ["Простой сервер"]:
            self.to_the_top()
            p.tap(self.seek(name), wait=0)
            edges, end = [], time.time() + 7 * p.slow
            while time.time() < end:
                nodes = p.look()
                line = next((n["text"] for n in nodes if n["text"].startswith(("Подключаемся", "Проверяем", "Подключено"))), "")
                edges.append((min(self.states(nodes), default=0), line))
            print(f"    {name}: " + ", ".join(f"{edge} {line}" for edge, line in dict.fromkeys(edges)), flush=True)
            if len({edge for edge, _ in edges}) > 1:
                moved.append(name)
        if moved:
            raise Failed(f"the list has moved after a tap on {moved}")

    def journal(self):
        """What the engine has written, as the user sees it."""
        p = self.phone
        self.page("Настройки")
        self.reach("Журнал")
        p.tap("Журнал", wait=1.5)
        text = max((n["text"] for n in p.look()), key=len)
        p.back()
        return text.splitlines()

    def add_app(self, page, search, label):
        p = self.phone
        p.open()
        self.page(page)
        p.tap("Приложения")
        p.tap("Выбрать приложения")
        p.tap("Найти приложение")
        p.type(search)
        p.tap(re.compile("^" + re.escape(label) + "$"), 40)
        p.shot("picker")
        p.tap(re.compile("^Добавить: 1"))
        p.wait(re.compile("^включено "))

    def add_site(self, page, site, typed=""):
        p = self.phone
        p.open()
        self.page(page)
        p.tap("Сайты")
        p.tap("Добавить сайты")
        p.tap("Адреса сайтов")
        p.type(typed or site)
        p.tap("Добавить")
        p.wait(site)

    def remove(self, page, kind, count=1):
        p = self.phone
        p.open()
        self.page(page)
        p.tap(kind)
        for _ in range(count):
            p.tap("Убрать из списка")

    def without_vpn(self):
        """An app on the list «Без VPN» goes directly, the other one does not; at once, without connecting anew."""
        self.add_app("Без VPN", "probe.one", f"Probe {PROBE}.one")
        self.phone.shot("direct-apps")
        self.applied()
        self.goes("one", "example.com", "direct")
        self.goes("two", "example.com", "vpn")

    def on_both_lists(self):
        """«Без VPN» wins over «Через VPN»."""
        self.add_app("Через VPN", "probe.one", f"Probe {PROBE}.one")
        self.phone.wait(re.compile("^Идёт без VPN"))
        self.phone.shot("both-lists")
        self.phone.wait(re.compile("^Только выбранные приложения"))
        self.applied()
        self.goes("one", "example.com", "direct")
        self.goes("two", "example.com", "direct")

    def only_selected(self):
        """«Только выбранные»: what is on no list goes directly."""
        p = self.phone
        self.remove("Без VPN", "Приложения")
        self.page("Через VPN")
        p.wait(re.compile("^Только выбранные приложения"))
        time.sleep(0.5)
        p.shot("only-selected")
        self.applied()
        p.shot("only-selected-connected")
        self.goes("one", "example.com", "vpn")
        self.goes("two", "example.com", "direct")
        self.add_site("Через VPN", "example.org", "https://www.example.org/page?a=1,example.org")
        p.wait(re.compile("^Только выбранные приложения"))
        self.applied()
        self.goes("two", "example.org", "vpn")
        self.goes("two", "example.com", "direct")

    def sites(self):
        """A site on the list «Без VPN» goes directly for every app, also when it is on both lists."""
        p = self.phone
        self.add_site("Без VPN", "example.org")
        p.shot("direct-sites")
        self.applied()
        self.goes("one", "example.org", "direct")
        self.goes("one", "example.com", "vpn")
        self.page("Через VPN")
        p.tap("Сайты")
        p.tap("Выключить все")
        p.wait("включено 0 из 1")
        p.wait(re.compile("^Только выбранные приложения"))
        p.tap("Приложения")
        p.wait("включено 1 из 1")
        self.remove("Через VPN", "Сайты")
        p.tap("Приложения")
        p.tap("Выключить все")
        p.wait("включено 0 из 1")
        p.wait(re.compile("^Пока ничего не выбрано"))
        self.applied()
        self.goes("two", "example.org", "direct")
        self.goes("two", "example.com", "vpn")
        self.remove("Через VPN", "Приложения")
        self.page("Без VPN")
        p.tap("Сайты")
        p.tap("Выключить все")
        p.wait("включено 0 из 1")
        self.applied()
        self.goes("two", "example.org", "vpn")
        self.remove("Без VPN", "Сайты")
        self.applied()

    def with_provider(self):
        """The rules of the provider work together with the own lists."""
        p = self.phone
        self.provider.routing = {"DirectSites": ["domain:example.net", "domain:example.org"]}
        p.open()
        self.page("Подключение")
        self.to_the_top()
        p.tap("Обновить подписку", wait=2)
        self.applied()
        self.goes("one", "example.net", "direct")
        self.goes("one", "example.com", "vpn")
        self.page("Через VPN")
        p.tap("Все")
        self.add_site("Через VPN", "example.net")
        p.wait(re.compile("^Весь трафик идёт через VPN"))
        p.shot("provider")
        p.tap("Правила провайдера")
        p.wait("example.org")
        p.shot("provider-rules")
        p.tap("Закрыть")
        self.applied()
        self.goes("one", "example.net", "vpn")
        self.goes("one", "example.org", "direct")
        self.remove("Через VPN", "Сайты")
        self.provider.routing = None
        self.page("Подключение")
        self.to_the_top()
        p.tap("Обновить подписку", wait=2)
        self.applied()

    def performance(self):
        """The settings of the engine are kept and used, and the connection goes on with them."""
        p = self.phone

        def panel():
            self.page("Настройки")
            self.reach("Производительность")
            p.tap("Производительность", wait=1.5)
            p.wait("Сохранить")

        def mtu():
            found = re.search(r"\btun\d+:.*?\bmtu[ :](\d+)", p.shell("ip link", check=False))
            return found and int(found[1])

        p.open()
        panel()
        p.shot("performance")
        for button in ("Таймаут простоя: меньше", "TCP соединений: больше", "UDP соединений: больше", "Анализ трафика", "MTU туннеля: меньше"):
            self.reach(button)
            p.tap(button if button != "Анализ трафика" else lambda n: n["about"] == "Анализ трафика")
        p.shot("performance-changed")
        p.tap("Сохранить")
        self.applied()
        print(f"    the MTU of the tunnel is {mtu()}", flush=True)
        if mtu() not in (None, 1420):
            raise Failed("the tunnel does not have the MTU of the settings")
        self.goes("one", "example.com", "vpn")
        self.secure("one")
        p.shell(f"am force-stop {PROBE}.one")
        p.open()
        panel()
        seen = set()
        for _ in range(4):
            seen |= {n["text"] for n in p.look()}
            p.swipe_up()
        if not {"270 с", "64", "1420"} <= seen:
            raise Failed(f"the settings are not kept: {seen}")
        p.tap("По умолчанию")
        if p.find("1420"):
            raise Failed("the usual values do not come back")
        p.tap("Сохранить")
        self.applied()
        if mtu() not in (None, 1500):
            raise Failed(f"the usual MTU does not come back: {mtu()}")
        self.goes("two", "example.com", "vpn")

    def network(self):
        """The connection survives a change of the network and comes back after a time without any."""
        p = self.phone
        if p.api < 26:
            return print("    this emulator has one network only")
        p.shell("svc wifi disable")
        time.sleep(6)
        self.goes("one", "example.com", "vpn")
        p.shell("svc data disable")
        time.sleep(5)
        p.shell("svc wifi enable; svc data enable")
        time.sleep(12)
        self.goes("one", "example.com", "vpn")

    def keyboard(self):
        """With the keyboard on the screen the fields and the buttons above it stay in reach."""
        p = self.phone
        p.keyboard(True)
        p.shell("settings put secure show_ime_with_hard_keyboard 1")
        p.open()
        self.page("Подключение")
        p.tap("Список подписок")
        p.tap("Добавить подписку")
        p.tap("Ссылка или ключ от провайдера", wait=2.5)
        p.shot("keyboard")
        p.shell("settings put secure show_ime_with_hard_keyboard 0")
        p.keyboard(False)
        p.open()
        p.close("Новая подписка")

    def killed(self):
        """After Android has ended the process, the VPN comes back by itself."""
        p = self.phone
        p.shell("input keyevent 3")
        if "root" not in p.adb("root", check=False) + p.shell("id"):
            return print("    no rights to end the process")
        time.sleep(3)
        p.adb("wait-for-device")
        p.adb("reverse", "tcp:8000", "tcp:8000")
        # "pidof" of Android 6.0 names every process, so ask "ps", which old phones show without "-A" and new ones only with it.
        lines = (p.shell("ps", check=False) + "\n" + p.shell("ps -A", check=False)).splitlines()
        before = {line.split()[1] for line in lines if line.split()[-1:] == [APP]}
        if len(before) != 1:
            raise Failed(f"the process of the app is not to be found: {before}")
        p.shell("logcat -c", check=False)
        p.shell(f"kill -9 {before.pop()}")
        killed, back = time.time(), None
        while back is None and time.time() < killed + 75 * p.slow: # Android itself chooses the pause, a longer one when it is short of memory
            time.sleep(2)
            try:
                self.goes("one", "example.com", "vpn")
                back = time.time() - killed
            except Failed as problem:
                last = problem
        for line in p.shell("logcat -d", check=False).splitlines():
            if "Scheduling restart" in line and APP in line:
                print("    " + line[line.index("Scheduling"):].strip())
        if back is None:
            raise Failed(f"the VPN has not come back: {last}")
        print(f"    the VPN was back {back:.0f} s after the end of the process")

    def screens(self):
        """The other screens open, in both themes and on the side."""
        p = self.phone
        p.open()
        self.page("Настройки")
        p.shot("settings")
        for label, name, until in (("Куда идёт трафик", "journal", None), ("Журнал", "log", None), ("Резервная копия", "backup", None), ("Сервер DNS", "dns", None)):
            self.reach(label, None if name != "dns" else lambda: p.shell("input swipe 300 500 300 1400 200"))
            p.tap(label, wait=2.5)
            p.shot(name)
            p.back()
        for _ in range(3):
            p.swipe_up()
        p.shot("settings-end")
        for _ in range(6):
            node = p.find("Тёмная")
            if node:
                break
            p.shell("input swipe 300 700 300 1200 300")
        p.tap("Тёмная", wait=1.5)
        p.shot("settings-dark")
        for page, name in (("Подключение", "home-dark"), ("Без VPN", "lists-dark")):
            self.page(page)
            p.shot(name)
        self.page("Подключение")
        p.shell("settings put system accelerometer_rotation 0; settings put system user_rotation 1")
        time.sleep(2.5)
        p.shot("home-side")
        p.shell("settings put system user_rotation 0")
        time.sleep(2)

    def disconnect(self):
        """After that everything goes directly."""
        p = self.phone
        p.open()
        self.page("Подключение")
        self.to_the_top()
        p.tap("Отключиться")
        p.wait("Отключено", 20)
        self.button("Подключиться", "red")
        self.goes("one", "example.com", "direct")
        p.open()
        p.shot("disconnected")

    def clock(self, hours):
        """Sets the clock of the phone forward."""
        p = self.phone
        p.adb("root", check=False)
        for _ in range(20): # the bridge starts anew, and forgets the way to the provider
            time.sleep(2)
            p.adb("wait-for-device")
            if "uid=0" in p.shell("id", check=False):
                break
        p.adb("reverse", "tcp:8000", "tcp:8000")
        p.shell("settings put global auto_time 0", check=False)
        wanted = int(p.shell("date +%s")) + int(hours * 3600)
        at = time.gmtime(wanted)
        for command in (time.strftime("date -u %m%d%H%M%Y.%S", at), time.strftime("date -u -s %Y%m%d.%H%M%S", at), f"date -u @{wanted}"):
            p.shell(command, check=False)
            if abs(int(p.shell("date +%s")) - wanted) < 90:
                return
        raise Failed("the clock of this phone cannot be set")

    def version(self):
        return re.search(r"versionName=(\S+)", self.phone.shell(f"dumpsys package {APP}"))[1]

    def pictures(self):
        """Pictures for the page on GitHub in both themes. Not a check, so only by name, and alone. The servers answer as late as the workflow makes them."""
        p = self.phone
        places = {"Германия Reality": "Германия · Франкфурт", "Нидерланды VMess": "Нидерланды · Амстердам", "Финляндия Trojan": "Финляндия · Хельсинки", "Швеция Hysteria":
                  "Швеция · Стокгольм", "Польша TUIC": "Польша · Варшава", "Франция Shadowsocks": "Франция · Париж", "США XHTTP": "США · Нью-Йорк"}
        links = []
        for link in self.provider.links[1:]:
            vmess = link.startswith("vmess://")
            if vmess:
                link = base64.b64decode(link[8:]).decode()
                link = json.dumps(json.loads(link), ensure_ascii=False)
            for name, place in places.items():
                link = link.replace(name, place)
            links.append("vmess://" + base64.b64encode(link.encode()).decode() if vmess else link)
        self.provider.title, self.provider.links = "Северный ветер", links
        p.open()
        p.tap("Добавить подписку" if p.find("Добавить подписку") else "Список подписок")
        p.tap("Ссылка или ключ от провайдера")
        p.type("http://127.0.0.1:8000/sub")
        time.sleep(3)
        p.tap("Добавить")
        p.wait("Северный ветер", 30)
        p.shell("settings put global sysui_demo_allowed 1")
        for command in ("enter", "clock -e hhmm 1200", "notifications -e visible false", "battery -e level 100 -e plugged false", "network -e wifi show -e level 4 -e fully true"):
            p.shell("am broadcast -a com.android.systemui.demo -e command " + command)
        p.tap("Проверить задержку", wait=8)
        p.wait("Проверить задержку", 60)
        self.pick("Германия · Франкфурт")
        self.to_the_top()
        print("    " + json.dumps([n["about"] for n in p.look() if re.search(r"\d мс", n["about"])], ensure_ascii=False), flush=True)
        for connected in (False, True):
            if connected:
                p.tap("Подключиться", wait=1.5)
                self.consent()
                self.connected(40)
                time.sleep(4)
            for theme, night in (("dark", "yes"), ("light", "no")):
                p.shell(f"cmd uimode night {night}")
                time.sleep(5)
                p.open()
                self.to_the_top()
                time.sleep(6)
                p.shot(f"picture-{'on' if connected else 'off'}-{theme}")
                # The bar beside the list goes away when nobody scrolls. It stayed for as long as something had the list laid out every second.
                width, height = p.size()
                edge, beside = (p.colour((width - 12, 0, width, height), .7, .4), p.colour((width - 42, 0, width - 30, height), .7, .4))
                if edge != beside:
                    raise Failed(f"there is a bar beside the list, {theme}: {edge}, not {beside}")

    def update(self):
        """An older Feno offers the new version by itself, installs it, and everything stays as it was."""
        p, news = self.phone, re.compile("^Доступна Feno")
        if not self.options.old:
            return print("    no older package to begin with: see --old")
        p.adb("install", "-r", self.options.apk, timeout=1200) # a scenario before this one may have left the older one
        after = self.version()
        p.adb("uninstall", APP)
        if p.api < 23: # Android 5 remembers the app that is gone, and lets the new one open no VPN before a restart
            p.restart()
        p.adb("install", self.options.old, timeout=1200)
        before = self.version()
        self.provider.release, self.provider.package = before, self.options.apk
        if p.api >= 26:
            p.shell(f"appops set {APP} REQUEST_INSTALL_PACKAGES allow")
        else:
            p.shell("settings put secure install_non_market_apps 1")
        self.start()
        self.pick("Простой сервер")
        self.to_the_top()
        p.tap("Подключиться", wait=1.5)
        self.consent()
        p.wait(re.compile("^Подключено"), 40)
        self.add_app("Без VPN", "probe.one", f"Probe {PROBE}.one")
        self.applied()
        if p.find(news):
            raise Failed("there is nothing new yet")

        self.provider.release = after
        p.open()
        self.clock(6.1)
        p.wait(news, 100)
        p.shot("update-after-six-hours")
        p.tap("Позже")
        p.wait(news, gone=True)
        p.shell("input keyevent 3")
        time.sleep(2)
        p.open()
        time.sleep(4)
        if p.find(news):
            raise Failed("«Позже» does not last")

        p.shell("input keyevent 3")
        self.clock(6.1)
        end = time.time() + 100 * p.slow
        listed = lambda: re.search(r"pkg=" + re.escape(APP) + r"\b[^\n]*\bid=2\b", p.shell("dumpsys notification", check=False))
        while not listed() and time.time() < end:
            time.sleep(3)
        if not listed():
            raise Failed("no notification with Feno out of sight")
        p.shell("cmd statusbar expand-notifications" if p.api >= 24 else "service call statusbar 1", check=False)
        time.sleep(2)
        p.shot("update-notification")
        p.shell("input keyevent 4")
        time.sleep(1)

        p.open()
        p.wait(news, 30)
        p.shot("update-at-the-entrance")
        p.tap("Обновить", wait=1)
        for _ in range(4 if p.api < 31 else 0): # old phones show what the app may do first; since Android 12 there is no question
            node = p.wait(lambda n: n["kind"] == "Button" and re.match("(Update|Install|Next|Обновить|Установить|Далее)$", n["text"], re.I) and n["app"] != APP, 120)
            p.shot("update-question")
            p.tap(node, wait=3)
            if not re.match("Next|Далее", node["text"], re.I):
                break
        end = time.time() + 120 * p.slow
        while self.version() == before and time.time() < end:
            time.sleep(2)
        if self.version() != after:
            raise Failed(f"still version {self.version()}")
        print(f"    {before} → {after}, package {[n for n in self.provider.taken if n.endswith('.apk')]} for {p.shell('getprop ro.product.cpu.abi')}")
        time.sleep(12)
        self.goes("one", "example.com", "direct") # the list is still there, and the VPN has come back by itself
        self.goes("two", "example.com", "vpn")
        p.open()
        p.wait(re.compile("^Простой сервер"))
        p.wait(re.compile("^Подключено"))
        p.shot("updated")
        if p.find(news):
            raise Failed("it offers the version that it has")

    def first_update(self):
        """Somebody updates who has never let Feno install anything: Feno asks for that first, and goes on after Android has closed it.

        Up to Android 11 the system asks once more. The user loses sight of the question, says no to it, changes their mind, and the file is not
        loaded again."""
        p, news = self.phone, re.compile("^Доступна Feno")
        if not self.options.old:
            return print("    no older package to begin with: see --old")
        if p.api < 26:
            return print("    before Android 8 one switch lets all apps install")
        after = self.version()
        p.adb("uninstall", APP)
        p.adb("install", self.options.old, timeout=1200)
        before = self.version()
        self.provider.release, self.provider.package, self.provider.taken, self.provider.hold = after, self.options.apk, [], 12
        alive = lambda: p.shell(f"pidof {APP}", check=False)
        ours = lambda n: n["app"] == APP and n["text"]
        go = lambda n: n["kind"] == "Button" and re.match("(Update|Install|Обновить|Установить)$", n["text"], re.I) and n["app"] != APP
        p.open()
        p.wait(news, 100)
        p.shot("first-update-offer")
        p.tap("Обновить", wait=1)
        p.wait("Разрешите Feno обновляться", 20)
        p.shot("first-update-permission")
        if any(name.endswith(".apk") for name in self.provider.taken):
            raise Failed("it has loaded the update before it may install it")
        p.tap("Открыть настройки", wait=2)
        p.tap(lambda n: n["app"] != APP and re.match("(Allow from this source|Разрешить установку из этого источника)$", n["text"], re.I), 20, wait=3)
        closed = not alive()
        p.back()
        time.sleep(4)
        if not p.find(ours) and not p.find(go):
            print("    Feno is not in sight after the settings, so the user opens it")
            p.open()
        p.wait(lambda n: n["app"] == APP and re.match("(Обновление Feno продолжается|Загрузка Feno|Устанавливаем Feno)", n["text"]), 60) # it goes on by itself
        p.shot("first-update-goes-on")
        if p.api < 31:
            p.wait(go, 120)
            p.shot("first-update-question")
            p.shell("input keyevent 3")
            time.sleep(2)
            p.open()
            node = p.wait(lambda n: go(n) or n["text"] == "Продолжить", 20)
            print("    after a way out and in " + ("Feno reminds of the question" if node["text"] == "Продолжить" else "the question is still there"))
            p.shot("first-update-reminder")
            if node["text"] == "Продолжить":
                p.tap(node, wait=2)
                p.wait(go, 20)
            p.tap(lambda n: n["kind"] == "Button" and re.match("(Cancel|Отмена)$", n["text"], re.I) and n["app"] != APP, wait=3)
            if not p.find(ours):
                p.open()
            time.sleep(3)
            if p.find(news) or p.find(go):
                raise Failed("the user has said no, and it asks again at once")
            self.page("Настройки")
            self.reach("Проверить обновления")
            p.tap("Проверить обновления")
            p.wait(news, 60)
            p.tap("Обновить", wait=1)
            p.tap(go, 120, wait=3)
        else:
            p.wait(re.compile("^Устанавливаем Feno"), 120)
            p.shot("first-update-installs")
        end = time.time() + 120 * p.slow
        while self.version() == before and time.time() < end:
            time.sleep(2)
        if self.version() != after:
            raise Failed(f"still version {self.version()}")
        packages = [name for name in self.provider.taken if name.endswith(".apk")]
        print(f"    {before} → {after}, Android {'has' if closed else 'has not'} closed Feno for the permission, loaded: {packages}")
        if len(packages) != 1:
            raise Failed("the same file was loaded again")
        time.sleep(5)
        p.open()
        p.shot("first-update-done")
        lines = [line for line in self.journal() if "Feno закрывалась" in line]
        print("    " + "\n    ".join(lines[-3:]))
        if p.api >= 30 and not lines:
            raise Failed("the log does not say why Feno has ended")

    def replaced(self):
        """The published version makes room for this one: the key is the same, and everything stays as it was."""
        p = self.phone
        if not self.options.published:
            return print("    no published package to begin with: see --published")
        after = self.version()
        p.adb("uninstall", APP)
        if p.api < 23:
            p.restart()
        p.adb("install", self.options.published, timeout=1200)
        before = self.version()
        self.start()
        self.pick("Простой сервер")
        self.to_the_top()
        p.tap("Подключиться", wait=1.5)
        self.consent()
        self.connected(40)
        self.add_app("Без VPN", "probe.one", f"Probe {PROBE}.one")
        self.applied()
        p.adb("install", "-r", self.options.apk, timeout=1200)
        if self.version() != after:
            raise Failed(f"still version {self.version()}")
        print(f"    {before} → {after}")
        time.sleep(12)
        self.goes("one", "example.com", "direct") # the list is still there, and the VPN has come back by itself
        self.goes("two", "example.com", "vpn")
        p.open()
        self.connected()
        p.shot("replaced")


def main():
    options = argparse.ArgumentParser()
    options.add_argument("--apk", required=True)
    options.add_argument("--probes", required=True)
    options.add_argument("--old", help="the same package with an older version, built with -PfenoReleases=http://127.0.0.1:8000, for the check of the update")
    options.add_argument("--published", help="the same package of the last release, for the check that this one can take its place")
    options.add_argument("--sing-box")
    options.add_argument("--xray")
    options.add_argument("--host", default="10.0.2.2", help="the address of this computer for the phone; this one is right for an emulator")
    options.add_argument("--named", nargs="*", default=[], help="names that lead to this computer from the phone")
    options.add_argument("--shots", default="shots")
    options.add_argument("--changes", type=int, default=24, help="how many times the check «switches» changes the server")
    options.add_argument("--slow", type=int, default=1, help="how many times longer to wait, for an emulator of another processor")
    options.add_argument("scenarios", nargs="*")
    options = options.parse_args()
    os.makedirs(options.shots, exist_ok=True)
    exit_server, provider = Exit(1080), Provider(8000)
    provider.links = [f"socks5://{options.host}:1080#Простой сервер"] + real_servers(options.host, options.shots, options.sing_box, options.xray, 1080)
    phone = Phone(options.shots, options.slow)
    phone.shell("logcat -c", check=False)
    phone.keyboard(False)
    for package in glob.glob(options.probes + "/**/*.apk", recursive=True) + [options.apk]:
        print(phone.adb("install", "-r", package, timeout=1200).strip().splitlines()[-1], os.path.basename(package), flush=True)
    phone.adb("reverse", "tcp:8000", "tcp:8000")
    checks = Checks(phone, exit_server, provider, options)
    every = ["start", "refresh_ping", "refresh_saved", "latency", "group", "connect", "honest", "protocols", "auto", "crowd", "steady", "switches", "without_vpn", "on_both_lists", "only_selected", "sites", "with_provider",
             "performance", "network", "killed", "keyboard", "screens", "disconnect", "icon", "update", "first_update", "replaced"]
    failed = []
    for name in options.scenarios or every:
        started = time.time()
        print(f"… {name}: {getattr(Checks, name).__doc__}", flush=True)
        try:
            getattr(checks, name)()
            print(f"ok    {name} {time.time() - started:.0f} s", flush=True)
        except Exception as error:
            failed.append(name)
            phone.shot("FAILED-" + name)
            print(f"FAIL  {name} {time.time() - started:.0f} s: {error}", flush=True)
            if not isinstance(error, Failed):
                traceback.print_exc()
            phone.shell("input keyevent 4", check=False)
            if name == "start":
                break
    log = phone.adb("logcat", "-d", check=False)
    open(f"{options.shots}/logcat.txt", "w", encoding="utf-8").write(log)
    open(f"{options.shots}/seen.txt", "w", encoding="utf-8").write("\n".join(exit_server.seen))
    crashes = re.findall(r"^.*(?:FATAL EXCEPTION|Fatal signal|ANR in " + re.escape(APP) + r"|SIGSYS).*$", log, re.M)
    if any(APP in log[log.find(line):log.find(line) + 1500] for line in crashes):
        failed.append("crash")
        for line in crashes[:4]:
            print(log[log.find(line):][:2500])
    print("failed: " + ", ".join(failed) if failed else "all ok")
    return bool(failed)


if __name__ == "__main__":
    sys.exit(main())
