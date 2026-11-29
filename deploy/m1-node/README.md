# deploy/m1-node — the verifier node on its own host

Module 1 (verification) does most of its work on the VPS: syntax, DNS, the cache. The one thing it cannot do there is open an SMTP connection to the recipient's mail server on **port 25**, which almost every VPS provider blocks. That part, the **verifier node**, runs on a separate host that genuinely allows outbound port 25, and module 1's control plane reaches it over a **WireGuard tunnel**. Until a node is configured, module 1 verifies with the cheap layers only (`M1_SMTP_MODE=disabled`) and says so in every result. This page is the node's side of [`go-live-checklist.md`](../../Docs/go-live-checklist.md) items 10, 11 and 38; module 1's own, longer text is `Docs/install-and-deploy.md` (section 3.2) and `Docs/go-live-checklist.md` (G1.1 to G1.12) in the `coldmail-verify` repository, and where they differ from this page, theirs is the authority.

| File | What it is |
|---|---|
| `docker-compose.yml` | the node: module 1's `verifier-node` image built from the pinned source, its API port published on the tunnel address only |
| `.env.example` | the node's environment (no value): the tunnel address, the verifier identity, the access token, the resolver |
| `wg0.control.conf.template` | WireGuard for the VPS side |
| `wg0.node.conf.template` | WireGuard for the node side |
| `node-firewall.nft` | the node's inbound rules: only the tunnel reaches the API port; only the VPS reaches the tunnel's port |

## What the node is and is not

The node holds **no database credential, no pepper, no key of the platform**: it answers `GET /healthcheck`, `/v1/audit`, `/v1/config` and the probe routes for whoever presents its access token, and opens port 25 to the mail servers it is asked about. The control plane (on the VPS) decides everything else. A leaked node costs you that node's IP reputation, not the data.

## Before anything: vet the host (owner and operator)

The market for hosts with port 25 open, a settable PTR record and a clean dedicated IP is narrow: **do the five checks V1 to V5 of module 1's install guide on a refundable trial before you pay**. In short: outbound port 25 really connects to a real mail server (`nc -vz <a real external MX> 25` and a `220` banner, not the provider's claim); you can set the PTR of the IP to the verifier's name; the IP is on no blocklist; the IP is yours for the life of the box; and the address its mail leaves from (`curl -s ifconfig.me`) equals the PTR'd address, the verifier domain's A record and, later, the address the audit reports. DNS for the verifier domain: an A record at the node's **public egress** address, the PTR at the same address, and an SPF TXT that authorises it.

## Step by step

All commands on the node unless the step says the VPS. Use a short host name with no dot (`hostnamectl set-hostname verifier`) and a `resolv.conf` with name servers only, no `search` or `domain` line: the audit is red otherwise and the node does no SMTP.

**1. The tunnel keys.** On each host: `umask 077; wg genkey | tee private.key | wg pubkey > public.key`. Copy only the PUBLIC key across (to the other host). A private key never leaves its host and is never committed.

**2. The tunnel files.** Pick two unused private addresses for the two ends (the templates use `192.0.2.1` and `192.0.2.2`, documentation addresses: use your own). On the **VPS** install `wg0.control.conf.template` as `/etc/wireguard/wg0.conf` (mode 600) with the VPS's private key, the node's public key and the node's public host name; on the **node** install `wg0.node.conf.template` the same way with the node's private key and the VPS's public key. In both, `AllowedIPs` is the peer's single `/32` address: **never `0.0.0.0/0`** (that would route all of a host's traffic through the other). Then `systemctl enable --now wg-quick@wg0` on both. Open `udp/51820` on the node's public firewall **from the VPS's address only**.

**3. Check the tunnel** (both ends; every line must be true before you go on):

```
sudo wg show wg0                       # a "latest handshake" under two minutes ago, and the peer's allowed ips is one /32
ping -c 3 <the peer's tunnel address>  # the VPS pings the node's tunnel address, and the node the VPS's
sudo ss -ulnp | grep 51820             # on the node: wg listens; on the VPS it does not have to
```

If there is no handshake: the keys are crossed (each side holds the OTHER's public key), the node's UDP port is closed, or the VPS's `Endpoint` is wrong.

**4. Fetch the source and start the node.** On the node host, in a checkout of this repository at the same release as the VPS:

```
bash tools/fetch-modules.sh --lock tools/modules.lock deploy/m1-node/.build/modules
cp deploy/m1-node/.env.example deploy/m1-node/.env && chmod 600 deploy/m1-node/.env     # then fill it in
cd deploy/m1-node && docker compose up -d --build --wait
```

`ACCESS_TOKENS` is made with `openssl rand -hex 32`; the VPS gets the same string in `M1_NODE_TOKENS`.

**5. The firewalls, BEFORE the first real probe.**

- The **egress** rules of module 1 (port 25 only to public addresses): `nft -f coldmail-verify/verifier-node/egress/verifier_egress.nft` (from the checkout under `deploy/m1-node/.build/modules/`), persisted through the distro's `nftables.service`, and mirrored in the provider's egress firewall. Also restrict the provider's **instance metadata service** (the metadata address is reachable on ports other than 25).
- The **inbound** rules of this directory: put the VPS's public address into `node-firewall.nft`, then `nft -c -f` (syntax only) and `nft -f`.
- The audit needs outbound DNS and HTTPS (it asks a public service for the node's own public address): module 1's guide says "egress 25 and DNS only"; allow HTTPS to the lookup as well or the audit stays red (the warning is `ip`).

**6. Check the node's API port is private.**

```
# from the VPS, through the tunnel: answers 200
docker compose exec m1 curl -fsS http://<node tunnel address>:3000/healthcheck
# from anywhere else, to the node's PUBLIC address: must fail (connection refused or a timeout), never answer
nc -zv -w 3 <node public address> 3000
# on the node: the port is published on the tunnel address and nowhere else
sudo ss -ltnp | grep 3000              # must show <node tunnel address>:3000 and not 0.0.0.0:3000
```

**7. The egress proofs from the node** (module 1's rows G1.3 and the acceptance check of section 3.2):

```
nc -vz <a real external mail server> 25        # connects, and a swaks --quit-after CONNECT sees the 220 banner
nc -w 2 169.254.169.254 25                     # must fail at once ...
nc -w 2 10.0.0.1 25                            # ... and so must this one
sudo nft list chain inet verifier_egress output  # ... and the counters of the two refused ones went up
curl -s ifconfig.me                            # the same address as the PTR, the A record and (later) M1_NODE_PUBLIC_EGRESS_IP
```

**8. Tell module 1's control plane the node exists** (on the VPS; `deploy/.env`, then `docker compose up -d --no-build m1`):

| Line of `deploy/.env` | Value |
|---|---|
| `M1_SMTP_MODE` | `enabled` |
| `M1_NODE_ID` | a name for the node, for example `node1` |
| `M1_NODE_BASE_URL` | `http://<node tunnel address>:3000` |
| `M1_NODE_PUBLIC_EGRESS_IP` | the node's public egress address (**it must equal the audited address**, or the node never promotes) |
| `M1_NODE_TOKENS` | `<node id>=<the node's ACCESS_TOKENS>` |
| `M1_NODE_ENABLED` | `true` |
| `M1_WARMUP_DAILY_CAP` | leave the default (50 on the first day); raise it only after quiet days |

Module 1 audits the node at once and every `M1_WATCHER_CADENCE_SECONDS` (default 45) and **promotes it from `provisioning` to `active` by itself** when the audit is green: nobody runs SQL. Watch for the line `provisioning->active` in `docker compose logs m1`; the console's *Module 1 nodes* page shows the state, the last audit and the warm-up numbers. A red audit names its reason as a warning key (`ip`, `dns`, `ptr`, `resolver`, `probe_guard`: module 1's guide has the table).

**Reversible:** `M1_NODE_ENABLED=false` or `M1_SMTP_MODE=disabled` returns module 1 to the cheap layers with no redeploy and no lost history.

## What this directory does not do

It does not install WireGuard, Docker or `nft` on the node, does not order the host or its DNS records, and cannot test any of it: the tunnel, the firewall and the port-25 egress are proved on the real host by the commands above, and the checklist items 10, 11 and 38 are the owner's and operator's. Nothing in CI opens a tunnel or a port 25; CI checks the files of this directory only for the mistakes a reader can make with a pen (a `0.0.0.0/0` in a tunnel file, a key-shaped value, an API port published on every address).
