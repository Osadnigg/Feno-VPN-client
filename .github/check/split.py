"""Compares a program that is not chosen for the VPN: without the VPN, with the core from before, and with the new one."""
import json, os, re, statistics, subprocess, sys, time

work = os.path.abspath("work")
os.makedirs(work, exist_ok=True)
win, mac = os.name == "nt", sys.platform == "darwin"
exe = ".exe" if win else ""
sudo = [] if win else ["sudo"]
wrong = []


def tool(kind):
    return os.path.join(work, kind + exe)


CONFIG = {
    "log": {"level": "debug", "timestamp": True},
    "dns": {"servers": [{"type": "udp", "tag": "direct-dns", "server": "1.1.1.1"},
                        {"type": "tcp", "tag": "remote-dns", "server": "8.8.8.8", "detour": "proxy"}],
            "rules": [{"process_path_regex": ["chosen(\\.exe)?$"], "server": "remote-dns"}], "final": "direct-dns", "strategy": "ipv4_only"},
    "inbounds": [{"type": "tun", "tag": "tun-in", "interface_name": "" if mac else "fenosa-tun", "address": ["172.19.0.1/24"], "mtu": 1500, "auto_route": True,
                  "strict_route": True, "route_exclude_address": ["127.0.0.0/8", "255.255.255.255/32"]}],
    "outbounds": [{"type": "socks", "tag": "proxy", "server": "127.0.0.1", "server_port": 2090}, {"type": "direct", "tag": "direct"}],
    "route": {"rules": [{"action": "sniff"}, {"protocol": "dns", "action": "hijack-dns"}, {"process_path_regex": ["chosen(\\.exe)?$"], "outbound": "proxy"}],
              "final": "direct", "find_process": True, "auto_detect_interface": True, "default_domain_resolver": "direct-dns"},
}
if mac:
    CONFIG["inbounds"].insert(0, {"type": "direct", "tag": "dns-system", "listen": "127.0.0.53", "listen_port": 53, "reuse_addr": True})
    CONFIG["route"]["rules"].insert(0, {"inbound": "dns-system", "action": "hijack-dns"})


class Core:
    def __init__(self, kind):
        self.kind, self.config = kind, os.path.join(work, f"{kind}-{time.time():.0f}.json")
        with open(self.config, "w") as file:
            json.dump(CONFIG, file)
        self.log = open(self.config + ".log", "w+")
        self.process = subprocess.Popen(sudo + [tool(kind), "serve", self.config], stdout=self.log, stderr=subprocess.STDOUT)
        for _ in range(100):
            time.sleep(0.2)
            if "UP" in self.text():
                break
        else:
            print(self.text()[-3000:])
            sys.exit("the core did not start")
        time.sleep(3)

    def text(self):
        with open(self.config + ".log", errors="replace") as file:
            return file.read()

    def close(self):
        open(self.config + ".stop", "w").close()
        self.process.wait(30)
        time.sleep(2)


def ask(program, *args, timeout=90):
    try:
        return subprocess.run([tool(program), *args], capture_output=True, text=True, timeout=timeout).stdout.strip()
    except subprocess.TimeoutExpired:
        return "!!! no end"


def expect(good, what):
    print("ok  " if good else "FAIL", what, flush=True)
    if not good:
        wrong.append(what)


server = subprocess.Popen([tool("after"), "socks"], stdout=open(os.path.join(work, "socks.log"), "w"))
results = {"off": [], "before": [], "after": []}
for turn in range(int(sys.argv[1])):
    for kind in results:
        core = None if kind == "off" else Core(kind)
        try:
            said = ask("other", "measure")
            print(kind, said, flush=True)
            results[kind].append(json.loads(said.splitlines()[-1]))
            if core and turn == 0:
                print(kind, "again:", ask("other", "again"), flush=True)
                time.sleep(1)
                print(kind, "chosen:", ask("chosen", "get", "https://example.com/"), flush=True)
                if kind == "after":
                    kept = re.findall(r"port of the program, (\d+)", core.text())
                    expect("45101" in kept, f"the core has left with the port of the program ({len(kept)} times in all)")
                    if win:
                        table = subprocess.run(["netstat", "-ano", "-p", "UDP"], capture_output=True, text=True).stdout
                        print("\n".join(line for line in table.splitlines() if ":4510" in line))
                    through = open(os.path.join(work, "socks.log")).read()
                    expect("example.com" in through or ":443" in through, "the chosen program goes through the server")
                    expect("cloudflare" not in through, "the other one does not")
        finally:
            if core:
                core.close()
server.kill()
for row in ("ms", "tcp1", "tcp4", "udp4"):
    values = {kind: statistics.median(one[row] for one in list_) for kind, list_ in results.items()}
    print(f"{row:5}", "  ".join(f"{kind} {value:8.1f}" for kind, value in values.items()), "  after/off", round(values["after"] / max(values["off"], 0.001), 2))
for kind, list_ in results.items():
    print(kind, [one["ports"] for one in list_])
sys.exit(bool(wrong))
