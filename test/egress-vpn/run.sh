#!/usr/bin/env bash
# Egress VPN test harness: proves that traffic sent through a gluetun egress
# gateway leaves through the VPN, and nowhere else.
#
#   "internet" (p3test-vpn-wan) <- WireGuard server (UDP published on the host)
#                                    | NAT
#   "far side" (p3test-vpn-far, internal) -> echo server: answers the client IP
#
# The echo server is only reachable through the tunnel and answers with the
# address it sees, which must be the WireGuard server's far-side address.
#
# Usage: test/egress-vpn/run.sh [test|up|down|env]
#   test (default)  up, shell checks with a plain gluetun container, the Go
#                   supervisor test (internal/egress/gateways, tag
#                   integration), then down. Exit 0 = PASS.
#   up              start the WireGuard and echo servers, print the gateway
#                   configuration (also written to $STATE_DIR) and leave them
#                   running, e.g. for an end-to-end run through webtopUI.
#   down            remove everything the harness created.
#   env             print the gateway configuration of a running harness.
#
# Needs: bash, sudo docker, the wireguard kernel module (or gluetun's
# userspace fallback), /dev/net/tun. Settings (environment):
#   ENDPOINT_IP     address gluetun reaches the WireGuard server at
#                   (default: the host's address on its default route)
#   WG_PORT         host UDP port of the WireGuard server (51899)
#   FAR_SUBNET      far-side network (198.18.77.0/24, benchmark range)
#   GLUETUN_IMAGE   (qmcgaw/gluetun:v3.41.3)   WG_IMAGE  ECHO_IMAGE
#   STATE_DIR       where gateway.env / gateway.json go
#   SKIP_GO=1       skip the Go supervisor test in test mode
set -euo pipefail

MODE=${1:-test}
P=p3test-vpn
WAN=$P-wan FAR=$P-far CLI=$P-client
WG=$P-wg ECHO=$P-echo GLUETUN=$P-gluetun
WG_IMAGE=${WG_IMAGE:-lscr.io/linuxserver/wireguard:1.0.20260223-r0-ls132}
GLUETUN_IMAGE=${GLUETUN_IMAGE:-qmcgaw/gluetun:v3.41.3}
ECHO_IMAGE=${ECHO_IMAGE:-busybox:latest}
WG_PORT=${WG_PORT:-51899}
WG_SUBNET=${WG_SUBNET:-10.13.77.0}
FAR_SUBNET=${FAR_SUBNET:-198.18.77.0/24}
STATE_DIR=${STATE_DIR:-${TMPDIR:-/tmp}/$P}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
D="sudo docker"

say() { printf '\033[1m==> %s\033[0m\n' "$*" >&2; }
fail() { printf '\033[31mFAIL: %s\033[0m\n' "$*" >&2; exit 1; }
ok() { printf '\033[32mok\033[0m   %s\n' "$*" >&2; }

ip_on() { $D inspect -f "{{(index .NetworkSettings.Networks \"$2\").IPAddress}}" "$1"; }

endpoint_ip() {
	if [[ -n ${ENDPOINT_IP:-} ]]; then echo "$ENDPOINT_IP"; return; fi
	ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -1
}

down() {
	say "removing harness containers and networks"
	$D rm -f "$GLUETUN" "$WG" "$ECHO" >/dev/null 2>&1 || true
	# Gateways the Go test created through the supervisor (instance $P).
	local ids
	ids=$($D ps -aq --filter "label=webtopui.instance=$P" 2>/dev/null || true)
	[[ -n $ids ]] && $D rm -f $ids >/dev/null 2>&1 || true
	ids=$($D network ls -q --filter "label=webtopui.instance=$P" 2>/dev/null || true)
	[[ -n $ids ]] && $D network rm $ids >/dev/null 2>&1 || true
	for n in "$CLI" "$WAN" "$FAR"; do $D network rm "$n" >/dev/null 2>&1 || true; done
	rm -rf "$STATE_DIR" 2>/dev/null || true
}

net_create() { # name [args...]
	$D network inspect "$1" >/dev/null 2>&1 || $D network create "${@:2}" "$1" >/dev/null
}

up() {
	local ep
	ep=$(endpoint_ip)
	[[ -n $ep ]] || fail "cannot find the host address; set ENDPOINT_IP"
	[[ -c /dev/net/tun ]] || fail "/dev/net/tun is missing on this host"
	sudo modprobe wireguard 2>/dev/null || say "no wireguard kernel module; gluetun will use its userspace implementation"
	for img in "$WG_IMAGE" "$GLUETUN_IMAGE" "$ECHO_IMAGE"; do
		$D image inspect "$img" >/dev/null 2>&1 || { say "pulling $img"; $D pull -q "$img" >/dev/null; }
	done
	say "networks: $WAN (internet side), $FAR (far side, internal, $FAR_SUBNET)"
	net_create "$WAN" --label "$P=1"
	net_create "$FAR" --label "$P=1" --internal --subnet "$FAR_SUBNET"

	if ! $D inspect "$ECHO" >/dev/null 2>&1; then
		say "echo server on $FAR"
		# busybox httpd + CGI: GET /cgi-bin/ip answers the client address.
		$D run -d --name "$ECHO" --network "$FAR" --label "$P=1" "$ECHO_IMAGE" sh -c '
mkdir -p /www/cgi-bin
cat > /www/cgi-bin/ip <<"EOF"
#!/bin/sh
a=${REMOTE_ADDR#[}; a=${a%]}; a=${a#::ffff:}
printf "Content-Type: text/plain\r\n\r\n%s\n" "$a"
EOF
chmod +x /www/cgi-bin/ip
echo ok > /www/index.html
exec httpd -f -p 80 -h /www' >/dev/null
	fi

	if ! $D inspect "$WG" >/dev/null 2>&1; then
		say "WireGuard server on $WAN (udp $ep:$WG_PORT) and $FAR"
		$D run -d --name "$WG" --network "$WAN" --label "$P=1" --cap-add NET_ADMIN \
			--sysctl net.ipv4.conf.all.src_valid_mark=1 --sysctl net.ipv4.ip_forward=1 \
			-e PUID=1000 -e PGID=1000 -e TZ=Etc/UTC -e SERVERURL="$ep" -e SERVERPORT="$WG_PORT" -e PEERS=1 \
			-e INTERNAL_SUBNET="$WG_SUBNET" -e ALLOWEDIPS=0.0.0.0/0 -e LOG_CONFS=false \
			-p "$ep:$WG_PORT:51820/udp" "$WG_IMAGE" >/dev/null
		$D network connect "$FAR" "$WG"
	fi
	local i
	for i in $(seq 60); do
		$D exec "$WG" test -s /config/peer1/peer1.conf 2>/dev/null && $D exec "$WG" wg show wg0 >/dev/null 2>&1 && break
		sleep 1
	done
	$D exec "$WG" test -s /config/peer1/peer1.conf || fail "WireGuard server did not create its peer"
	write_env "$ep"
}

write_env() {
	local ep=$1 conf get echo_ip wg_far
	conf=$($D exec "$WG" cat /config/peer1/peer1.conf)
	get() { printf '%s\n' "$conf" | sed -n "s/^$1 *= *//p" | head -1; }
	echo_ip=$(ip_on "$ECHO" "$FAR")
	wg_far=$(ip_on "$WG" "$FAR")
	mkdir -p "$STATE_DIR"
	# Gateway env (secrets included: this is a throwaway test VPN).
	cat > "$STATE_DIR/gateway.env" <<EOF
VPN_SERVICE_PROVIDER=custom
VPN_TYPE=wireguard
WIREGUARD_ENDPOINT_IP=$ep
WIREGUARD_ENDPOINT_PORT=$WG_PORT
WIREGUARD_PUBLIC_KEY=$(get PublicKey)
WIREGUARD_ADDRESSES=$(get Address | cut -d, -f1)/32
WIREGUARD_PRIVATE_KEY=$(get PrivateKey)
WIREGUARD_PRESHARED_KEY=$(get PresharedKey)
EOF
	# Request body for POST /api/v1/admin/egress-gateways.
	cat > "$STATE_DIR/gateway.json" <<EOF
{
  "name": "p3test VPN",
  "description": "Test WireGuard server of test/egress-vpn",
  "kind": "gluetun",
  "enabled": true,
  "image": "$GLUETUN_IMAGE",
  "env": {
    "VPN_SERVICE_PROVIDER": "custom",
    "VPN_TYPE": "wireguard",
    "WIREGUARD_ENDPOINT_IP": "$ep",
    "WIREGUARD_ENDPOINT_PORT": "$WG_PORT",
    "WIREGUARD_PUBLIC_KEY": "$(get PublicKey)",
    "WIREGUARD_ADDRESSES": "$(get Address | cut -d, -f1)/32"
  },
  "secret_env": {
    "WIREGUARD_PRIVATE_KEY": "$(get PrivateKey)",
    "WIREGUARD_PRESHARED_KEY": "$(get PresharedKey)"
  }
}
EOF
	cat > "$STATE_DIR/expect.env" <<EOF
EGRESS_VPN_ECHO_URL=http://$echo_ip/cgi-bin/ip
EGRESS_VPN_EXPECT_IP=$wg_far
EGRESS_VPN_FAR_SUBNET=$FAR_SUBNET
EOF
	chmod 600 "$STATE_DIR"/*.env "$STATE_DIR/gateway.json"
}

print_env() {
	[[ -f $STATE_DIR/gateway.env ]] || fail "harness is not up (no $STATE_DIR/gateway.env)"
	cat >&2 <<EOF

Gateway configuration (kind gluetun). env:
$(grep -v -E 'PRIVATE_KEY|PRESHARED_KEY' "$STATE_DIR/gateway.env" | sed 's/^/  /')
secret_env:
$(grep -E 'PRIVATE_KEY|PRESHARED_KEY' "$STATE_DIR/gateway.env" | sed 's/^/  /')

API request body: $STATE_DIR/gateway.json
  curl -H 'Authorization: Bearer <api key with network.manage>' -H 'Content-Type: application/json' \\
    -d @$STATE_DIR/gateway.json <webtopUI>/api/v1/admin/egress-gateways

Proof of egress (a session browsing through the gateway):
$(sed 's/^/  /' "$STATE_DIR/expect.env")
  GET \$EGRESS_VPN_ECHO_URL must answer \$EGRESS_VPN_EXPECT_IP (the VPN server's far-side
  address). The far-side network is reachable only through the tunnel; if
  the egress proxy blocks special ranges, allow $FAR_SUBNET.
EOF
}

# client runs curl/nslookup in a throwaway container on gluetun's network.
client() { $D run --rm --network "$CLI" --label "$P=1" --entrypoint sh "$WG_IMAGE" -c "$1"; }

shell_checks() {
	# shellcheck disable=SC1091
	source "$STATE_DIR/expect.env"
	local env_args=() line gl status out code
	while IFS= read -r line; do env_args+=(-e "$line"); done < "$STATE_DIR/gateway.env"

	say "gluetun ($GLUETUN_IMAGE) on its own network $CLI, like the supervisor runs it"
	net_create "$CLI" --label "$P=1"
	$D rm -f "$GLUETUN" >/dev/null 2>&1 || true
	$D run -d --name "$GLUETUN" --network "$CLI" --label "$P=1" --cap-add NET_ADMIN --device /dev/net/tun \
		"${env_args[@]}" -e HTTPPROXY=on -e HTTPPROXY_USER=t -e HTTPPROXY_PASSWORD=t -e HTTPPROXY_STEALTH=on \
		-e VERSION_INFORMATION=off "$GLUETUN_IMAGE" >/dev/null
	for _ in $(seq 90); do
		status=$($D inspect -f '{{.State.Health.Status}}' "$GLUETUN" 2>/dev/null || echo gone)
		[[ $status == healthy ]] && break
		[[ $status == gone ]] && break
		sleep 1
	done
	[[ $status == healthy ]] || { $D logs --tail 30 "$GLUETUN" >&2; fail "gluetun is $status"; }
	ok "gluetun connected (docker health: healthy)"
	gl=$(ip_on "$GLUETUN" "$CLI")

	out=$(client "curl -s -m 4 $EGRESS_VPN_ECHO_URL || echo unreachable")
	[[ $out == unreachable ]] || fail "echo server reachable without the tunnel: $out"
	ok "echo server is unreachable without the tunnel"

	out=$(client "curl -s -m 10 -p -x http://t:t@$gl:8888 $EGRESS_VPN_ECHO_URL")
	[[ $out == "$EGRESS_VPN_EXPECT_IP" ]] || fail "CONNECT tunnel to port 80: got '$out', want $EGRESS_VPN_EXPECT_IP"
	ok "CONNECT through gluetun to the far side: echo saw $out (the VPN server's far-side address)"

	out=$(client "curl -s -m 10 -x http://t:t@$gl:8888 $EGRESS_VPN_ECHO_URL")
	[[ $out == "$EGRESS_VPN_EXPECT_IP" ]] || fail "plain HTTP through the proxy: got '$out'"
	ok "plain HTTP proxying: echo saw $out"

	code=$(client "curl -s -m 10 -o /dev/null -w %{http_code} -x http://$gl:8888 $EGRESS_VPN_ECHO_URL")
	[[ $code == 407 ]] || fail "proxy without credentials answered $code, want 407"
	ok "proxy requires its credentials (407 without)"

	if client "nslookup -timeout=5 example.com $gl" >/dev/null 2>&1; then
		ok "gluetun's DNS server answers from its network (DNS over TLS through the tunnel)"
	else
		say "warning: gluetun's DNS did not resolve example.com (no internet behind the test VPN?)"
	fi
	if out=$(client "curl -s -m 10 -p -x http://t:t@$gl:8888 https://api.ipify.org"); then
		ok "internet through the VPN: public address $out"
	fi

	say "kill switch: the VPN server stops answering, nothing may get out"
	# (docker pause would not do: kernel WireGuard and NAT keep forwarding.)
	$D exec "$WG" iptables -I INPUT -p udp --dport 51820 -j DROP
	out=$(client "curl -s -m 8 -p -x http://t:t@$gl:8888 http://1.1.1.1/ -o /dev/null -w %{http_code} || true")
	$D exec "$WG" iptables -D INPUT -p udp --dport 51820 -j DROP
	[[ $out == 000 || $out == 5* || -z $out ]] || fail "traffic left without the tunnel (HTTP $out)"
	ok "with the tunnel down, requests fail (HTTP ${out:-000}) instead of leaving directly"
	out=$(client "curl -s -m 10 -p -x http://t:t@$gl:8888 $EGRESS_VPN_ECHO_URL")
	[[ $out == "$EGRESS_VPN_EXPECT_IP" ]] || fail "tunnel did not come back: got '$out'"
	ok "tunnel back: echo saw $out"
	$D rm -f "$GLUETUN" >/dev/null
	$D network rm "$CLI" >/dev/null
}

go_checks() {
	[[ ${SKIP_GO:-} == 1 ]] && { say "SKIP_GO=1: skipping the Go supervisor test"; return; }
	local GO
	GO=$(command -v go || echo "$HOME/.local/go/bin/go")
	[[ -x $GO ]] || { say "go not found: skipping the Go supervisor test"; return; }
	say "Go supervisor test (gateways.Supervisor creates its own gluetun container)"
	# Built as the user, run with sudo (Docker socket) so the Go cache stays the user's.
	(cd "$ROOT" && "$GO" test -c -tags integration -o "$STATE_DIR/gateways.test" ./internal/egress/gateways/)
	sudo env EGRESS_VPN_ENV="$STATE_DIR/gateway.env" EGRESS_VPN_EXPECT="$STATE_DIR/expect.env" \
		EGRESS_VPN_INSTANCE="$P" EGRESS_VPN_GLUETUN_IMAGE="$GLUETUN_IMAGE" \
		"$STATE_DIR/gateways.test" -test.run 'TestGluetunGateway' -test.v -test.count=1 -test.timeout=15m
}

case $MODE in
up) up; print_env ;;
env) print_env ;;
down) down ;;
test)
	trap down EXIT
	down
	up
	print_env
	shell_checks
	go_checks
	say "PASS: traffic through the gluetun gateway exits through the VPN"
	;;
*) echo "usage: $0 [test|up|down|env]" >&2; exit 2 ;;
esac
