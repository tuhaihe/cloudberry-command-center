#!/usr/bin/env bash
# Licensed to the Apache Software Foundation (ASF) under one or more
# contributor license agreements. See the NOTICE file distributed
# with this work for additional information regarding copyright
# ownership. The ASF licenses this file to You under the Apache
# License, Version 2.0 (the "License"); you may not use this file
# except in compliance with the License. You may obtain a copy of the
# License at
#
#    http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
# implied. See the License for the specific language governing
# permissions and limitations under the License.

# Install, start, upgrade and remove a package in a clean container that runs
# systemd. Needs Docker.
#
#   packaging/test-package.sh <image> <package> [<newer package>]
#
# Without a newer package the upgrade step reinstalls the same one. That is
# enough for a deb, but rpm on Rocky Linux 8 runs no upgrade scripts then.

set -euo pipefail

image=$1 package=$(realpath "$2") upgrade=$(realpath "${3:-$2}")
name=cc-package-test-$$
trap 'docker rm -f "$name" >/dev/null 2>&1; docker rmi -f "$name" >/dev/null 2>&1' EXIT

docker build --network host -q -t "$name" \
  --build-arg http_proxy --build-arg https_proxy - <<EOF
FROM $image
RUN if command -v dnf; then dnf install -y systemd procps-ng; \
    else apt-get update && apt-get install -y systemd systemd-sysv procps; fi
# Ubuntu images block service actions of package scripts; real hosts do not.
RUN rm -f /usr/sbin/policy-rc.d && useradd -m gpadmin
CMD ["/sbin/init"]
EOF
docker run -d --name "$name" --privileged --cgroupns private --tmpfs /run "$name" >/dev/null
docker cp -q "$package" "$name:/root/first.${package##*.}"
docker cp -q "$upgrade" "$name:/root/second.${upgrade##*.}"
docker exec "$name" sh -c 'systemctl is-system-running --wait || true' >/dev/null

docker exec -i "$name" bash -euo pipefail <<'EOF'
unit=cloudberry-command-center
config=/etc/$unit/$unit.yaml
if [ -e /root/first.rpm ]; then
  add() { rpm -U --replacepkgs "/root/$1.rpm"; }
  remove() { rpm -e apache-cloudberry-command-center-incubating; }
else
  add() { dpkg -i "/root/$1.deb" >/dev/null; }
  remove() { dpkg -r apache-cloudberry-command-center-incubating >/dev/null; }
fi
fail() { echo "FAIL: $*"; systemctl status "$unit" --no-pager || true; exit 1; }
healthy() {
  for _ in $(seq 20); do
    # The agent answers /ping on the IPv6 loopback address.
    if reply=$(exec 2>/dev/null 3<>/dev/tcp/::1/1435 && printf 'GET /ping HTTP/1.0\r\n\r\n' >&3 && cat <&3) \
      && [[ $reply == *"0; All Ok"* ]]; then return; fi
    sleep 1
  done
  journalctl -u "$unit" --no-pager | tail -30
  fail "agent does not answer /ping"
}

add first
for file in LICENSE NOTICE DISCLAIMER licenses/go/LICENSE coordinator.yaml segment.yaml; do
  [ -s "/usr/share/$unit/$file" ] || fail "$file is not installed"
done
systemctl is-enabled -q "$unit" && fail "enabled by a fresh install"
systemctl is-active -q "$unit" && fail "started by a fresh install"
systemctl start "$unit" 2>/dev/null && fail "started without a config"

install -m 0640 -g gpadmin "/usr/share/$unit/coordinator.yaml" "$config"
systemctl start "$unit" 2>/dev/null && fail "started with an unedited config"
systemctl stop "$unit"; systemctl reset-failed "$unit" 2>/dev/null || true

install -m 0640 -g gpadmin "/usr/share/$unit/segment.yaml" "$config"
echo '# edited by the user' >> "$config"
sum=$(sha256sum "$config")
systemctl enable --now "$unit" 2>/dev/null
healthy
pid=$(systemctl show -p MainPID --value "$unit")
[ "$(ps -o user= -p "$pid")" = gpadmin ] || fail "does not run as gpadmin"

add second
[ "$sum" = "$(sha256sum "$config")" ] || fail "the upgrade changed the config"
healthy
[ "$pid" != "$(systemctl show -p MainPID --value "$unit")" ] || fail "not restarted by the upgrade"
systemctl is-enabled -q "$unit" || fail "disabled by the upgrade"

systemctl stop "$unit"
add second
systemctl is-active -q "$unit" && fail "the upgrade started a stopped agent"
systemctl start "$unit"

remove
pgrep -u gpadmin -f "$unit" && fail "still running after removal"
[ ! -e "/usr/bin/$unit" ] || fail "binary left behind"
[ "$sum" = "$(sha256sum "$config")" ] || fail "the removal changed the config"
if command -v dpkg >/dev/null; then
  dpkg -P apache-cloudberry-command-center-incubating >/dev/null 2>&1
  [ ! -e "$config" ] || fail "config left behind by purge"
fi
EOF
echo "PASS: $image ${package##*/}"
