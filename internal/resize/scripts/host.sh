# Print more facts about this host. Changes nothing and does not need root.
# Input: GPHOME, NAMES (hosts), COORDINATOR ("host port"), LOCALES, DIRS, DATA
export LC_ALL=C
fact() { printf 'cc.x_%s=%s\n' "$1" "$2"; }

fact version "$("$GPHOME/bin/postgres" --gp-version 2>/dev/null)"
if cd "$GPHOME" 2>/dev/null; then
  # The libraries and the control files of extensions.
  fact files "$(find -L lib share -type f \( -name '*.so' -o -name '*.control' \) 2>/dev/null | sed 's|.*/||' | sort -u | tr '\n' ' ')"
  cd / || exit 1
fi
for tool in rsync tar python3 ssh ip; do
  command -v "$tool" >/dev/null 2>&1 || PATH=$PATH:/usr/sbin:/sbin command -v "$tool" >/dev/null 2>&1 || fact no_tool "$tool"
done
for name in $NAMES; do
  getent ahosts "$name" >/dev/null 2>&1 || fact unknown_host "$name"
done
if [ -n "$COORDINATOR" ]; then
  # shellcheck disable=SC2086
  set -- $COORDINATOR
  timeout 5 bash -c 'exec 3<>"/dev/tcp/$0/$1"' "$1" "$2" 2>/dev/null && fact reaches yes
fi
known=" $(locale -a 2>/dev/null | tr 'A-Z\n' 'a-z ' | tr -d -) "
for name in $LOCALES; do
  [[ $known == *" $(printf '%s' "$name" | tr 'A-Z' 'a-z' | tr -d -) "* ]] || fact no_locale "$name"
done
for name in kernel.sem kernel.shmmax kernel.shmall vm.overcommit_memory vm.overcommit_ratio net.ipv4.ip_local_port_range; do
  fact setting "$name|$(tr -s '\t ' ' ' <"/proc/sys/${name//./\/}" 2>/dev/null)"
done
fact setting "open files|$(ulimit -n)"
fact setting "processes|$(ulimit -u)"
grep -qxs 'cloudberry-comm' /proc/[0-9]*/comm && fact agent yes

# The file systems of the directories, also of those that do not exist yet.
for dir in $DIRS "$HOME"; do
  parent=$dir
  while [ ! -d "$parent" ]; do parent=$(dirname "$parent"); done
  [ -w "$parent" ] || fact read_only "$dir"
  fact fs "$dir|$(df -PTk "$parent" | awk 'NR == 2 {print $7 "|" $5}')"
done
fact home "$HOME"
[ -n "$DATA" ] && fact data_kb "$(du -sk --exclude=log "$DATA" 2>/dev/null | cut -f1)"
