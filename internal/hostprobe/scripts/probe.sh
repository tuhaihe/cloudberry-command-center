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

# Print facts about this host. Changes nothing. Input: DIRS

export LC_ALL=C
echo "cc.time=$(date +%s.%N)"
fact() { printf 'cc.%s=%s\n' "$1" "$2"; }
have() { command -v "$1" >/dev/null 2>&1; }

(
  . /etc/os-release
  printf 'cc.os_id=%s\ncc.os_version=%s\n' "$ID" "$VERSION_ID"
)
fact arch "$(uname -m)"
fact machine "$(cat /etc/machine-id 2>/dev/null) $(cat /proc/sys/kernel/random/boot_id)"
fact hostname "$(cat /proc/sys/kernel/hostname)"
fact cpus "$(getconf _NPROCESSORS_ONLN)"
fact memory "$(awk '/^MemTotal:/ {print $2}' /proc/meminfo)"
have ss && fact ports "$(ss -Hltn | awk '{sub(/.*:/, "", $4); print $4}' | sort -nu | tr '\n' ' ')"
if [ "$(systemctl is-active firewalld 2>/dev/null)" = active ]; then
  fact firewall firewalld
elif have ufw && ufw status 2>/dev/null | grep -q '^Status: active'; then
  fact firewall ufw
fi
fact postgres "$(cat /proc/[0-9]*/comm 2>/dev/null | grep -cx postgres)"

for dir in $DIRS; do
  state=missing
  if [ -d "$dir" ]; then
    state=empty
    [ -n "$(find "$dir/" -mindepth 1 -maxdepth 1 ! -name lost+found -print -quit)" ] && state=used
  elif [ -e "$dir" ]; then
    state="file"
  fi
  fact dir "$dir|$state"
done
fact end 1
