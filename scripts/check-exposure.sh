#!/usr/bin/env bash
# Phase 1 exit criterion: no session container port is reachable from the LAN.
#
#   scripts/check-exposure.sh        (with at least two sessions running)
#
# Checks, for every running webtopUI session container:
#   1. it publishes no port on the host;
#   2. its Selkies ports (3000/3001) are not reachable on the host's LAN address;
#   3. a peer on another Docker network (standing in for a LAN host that has a
#      route to the Docker subnets) cannot reach it;
#   4. another session cannot reach it (one private network per session).
# A positive control (each session reaching its own port) shows the probe works.
# Needs Docker access and `ss`; exits non-zero on any failure.
set -euo pipefail
DOCKER=${DOCKER:-docker}
PROBE_IMAGE=${PROBE_IMAGE:-busybox:1.37}
PORTS=(3000 3001)
fail=0
pass() { printf '  \033[32mPASS\033[0m %s\n' "$*"; }
bad() { printf '  \033[31mFAIL\033[0m %s\n' "$*"; fail=1; }

mapfile -t sessions < <($DOCKER ps -q --filter label=webtopui.managed=true --filter label=webtopui.kind=session)
if [ "${#sessions[@]}" -lt 2 ]; then
  echo "launch at least two sessions first (found ${#sessions[@]})" >&2
  exit 2
fi
declare -A ip name
for c in "${sessions[@]}"; do
  name[$c]=$($DOCKER inspect -f '{{.Name}}' "$c" | tr -d /)
  ip[$c]=$($DOCKER inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' "$c" | awk '{print $1}')
done
lan_ip=$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for (i = 1; i <= NF; i++) if ($i == "src") print $(i + 1)}')
echo "${#sessions[@]} sessions; host LAN address ${lan_ip:-unknown}"

echo "1. published ports"
for c in "${sessions[@]}"; do
  published=$($DOCKER port "$c" || true)
  all=$($DOCKER inspect -f '{{.HostConfig.PublishAllPorts}}' "$c")
  if [ -z "$published" ] && [ "$all" = false ]; then
    pass "${name[$c]} publishes nothing"
  else
    bad "${name[$c]} publishes: $published (PublishAllPorts=$all)"
  fi
done
for p in "${PORTS[@]}"; do
  if ss -ltnH "sport = :$p" | grep -q .; then
    bad "something listens on host port $p: $(ss -ltnpH "sport = :$p")"
  else
    pass "nothing listens on host port $p"
  fi
done

echo "2. host LAN address"
if [ -n "$lan_ip" ]; then
  for p in "${PORTS[@]}"; do
    if timeout 3 bash -c "</dev/tcp/$lan_ip/$p" 2>/dev/null; then
      bad "$lan_ip:$p accepts connections"
    else
      pass "$lan_ip:$p refuses connections"
    fi
  done
fi

echo "3. peer on another Docker network ($PROBE_IMAGE on the default bridge)"
$DOCKER image inspect "$PROBE_IMAGE" >/dev/null 2>&1 || $DOCKER pull -q "$PROBE_IMAGE" >/dev/null
targets=""
for c in "${sessions[@]}"; do for p in "${PORTS[@]}"; do targets+="${ip[$c]}:$p "; done; done
# Positive control: the same probe reaches the manager's published port.
manager_port=${MANAGER_PORT:-$($DOCKER ps --filter label=com.docker.compose.service=webtopui --format '{{.Ports}}' |
  grep -oE ':[0-9]+->' | head -n1 | sed 's/[^0-9]//g')}
control=""
[ -n "$lan_ip" ] && [ -n "$manager_port" ] && control="$lan_ip:$manager_port"
# shellcheck disable=SC2016
results=$($DOCKER run --rm --network bridge "$PROBE_IMAGE" sh -c '
  for t in '"$control $targets"'; do
    if nc -z -w 2 "${t%:*}" "${t#*:}" 2>/dev/null; then echo "open $t"; else echo "closed $t"; fi
  done')
while read -r state target; do
  if [ "$target" = "$control" ]; then
    if [ "$state" = open ]; then pass "control: manager port $target reachable"; else bad "control: manager port $target unreachable (probe broken?)"; fi
  elif [ "$state" = closed ]; then
    pass "$target unreachable"
  else
    bad "$target reachable from another network"
  fi
done <<< "$results"

echo "4. session to session"
for a in "${sessions[@]}"; do
  if $DOCKER exec "$a" timeout 3 bash -c '</dev/tcp/127.0.0.1/3000' 2>/dev/null; then
    pass "control: ${name[$a]} reaches its own port 3000"
  else
    bad "control: ${name[$a]} cannot reach its own port 3000 (probe broken?)"
  fi
  for b in "${sessions[@]}"; do
    [ "$a" = "$b" ] && continue
    if $DOCKER exec "$a" timeout 3 bash -c "</dev/tcp/${ip[$b]}/3000" 2>/dev/null; then
      bad "${name[$a]} reaches ${name[$b]} (${ip[$b]}:3000)"
    else
      pass "${name[$a]} cannot reach ${name[$b]}"
    fi
  done
done

if [ "$fail" -ne 0 ]; then
  echo "exposure check FAILED"
  exit 1
fi
echo "exposure check passed: no session port is reachable except through the webtopUI gateway"
