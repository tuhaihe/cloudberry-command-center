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

# Create the Apache source release of Command Center from an existing tag:
# the tarball, its SHA-512 checksum and, with --gpg-user, a detached signature.
#
#   packaging/command-center-release.sh --tag 0.1.0-incubating-rc1 --gpg-user you@apache.org
#
# The script only reads the repository and writes to the output directory. It
# never tags, pushes or uploads: those steps stay with the release manager.

set -euo pipefail

usage() {
  cat <<EOF
Usage: $0 --tag <tag> [--gpg-user <key>] [--output <dir>]

  -t, --tag <tag>        Existing tag, X.Y.Z-incubating or X.Y.Z-incubating-rcN;
                         it must be checked out
  -g, --gpg-user <key>   Sign the tarball with this GPG key
  -o, --output <dir>     Output directory (default: ../artifacts)
  -h, --help             Show this help
EOF
}

fail() { echo "ERROR: $*" >&2; exit 1; }

sha512() { if command -v sha512sum >/dev/null; then sha512sum "$@"; else shasum -a 512 "$@"; fi; }

tag='' gpg_user='' output=../artifacts
while [[ $# -gt 0 ]]; do
  case $1 in
    -t|--tag|-g|--gpg-user|-o|--output)
      [[ -n ${2:-} ]] || fail "$1 needs a value"
      case $1 in
        -t|--tag) tag=$2 ;;
        -g|--gpg-user) gpg_user=$2 ;;
        *) output=$2 ;;
      esac
      shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; fail "unknown option $1" ;;
  esac
done

cd "$(git rev-parse --show-toplevel)"

# An RC and the final release share the file names, so that the voted files can
# be promoted without a rebuild.
[[ $tag =~ ^([0-9]+\.[0-9]+\.[0-9]+)-incubating(-rc[0-9]+)?$ ]] \
  || fail "tag '$tag' does not look like X.Y.Z-incubating or X.Y.Z-incubating-rcN"
number=${BASH_REMATCH[1]}
version=$number-incubating

commit=$(git rev-parse -q --verify "refs/tags/$tag^{commit}") || fail "tag $tag does not exist"
[[ $commit == "$(git rev-parse HEAD)" ]] || fail "HEAD is not at tag $tag; check it out first"
[[ -z $(git status --porcelain) ]] || fail "the working tree is not clean"

check_version() { # <file> <found> <expected>
  [[ $2 == "$3" ]] || fail "$1 has version '$2', expected '$3'"
}
check_version pom.xml "$(sed -n 's:^  <version>\(.*\)</version>:\1:p' pom.xml)" "$version"
check_version debian/changelog "$(sed -n '1s/.*(\(.*\)).*/\1/p' debian/changelog)" "$number"
check_version web/package.json "$(sed -n 's/^  "version": "\(.*\)",$/\1/p' web/package.json)" "$number"

for file in LICENSE NOTICE DISCLAIMER; do
  [[ -s $file ]] || fail "$file is missing"
done
grep -q "Copyright 2024-$(date -u +%Y) The Apache Software Foundation" NOTICE \
  || fail "NOTICE does not contain the current year"

if [[ -n $gpg_user ]]; then
  gpg --list-secret-keys "$gpg_user" >/dev/null 2>&1 || fail "no GPG secret key for $gpg_user"
fi

name=apache-cloudberry-command-center-$version
tarball=$name-src.tar.gz
mkdir -p "$output"
cd "$output"
for file in "$tarball" "$tarball.sha512" "$tarball.asc"; do
  [[ ! -e $file ]] || fail "$PWD/$file already exists"
done

# gzip -n leaves out the time stamp: the same tag always gives the same bytes.
git -C "$OLDPWD" archive --format=tar --prefix="$name/" "$commit" | gzip -9n > "$tarball"
sha512 "$tarball" > "$tarball.sha512"
sha512 -c "$tarball.sha512"
if [[ -n $gpg_user ]]; then
  gpg --armor --detach-sign --local-user "$gpg_user" "$tarball"
  gpg --verify "$tarball.asc" "$tarball"
else
  echo "NOTE: not signed. An Apache release needs a signature, see --gpg-user."
fi

echo "Created $PWD/$tarball from $tag ($commit)"
