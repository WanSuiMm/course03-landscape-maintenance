#!/usr/bin/env bash
set -euo pipefail
umask 077
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
[[ "$root" =~ ^/(.*/)?c03_ch_[A-Za-z0-9_]+$ ]]
cd "$root"
mkdir runtime
cd runtime
package=clickhouse-common-static-26.7.17.7-amd64.tgz
base=https://packages.clickhouse.com/tgz/stable
curl --proto '=https' -fLSs --connect-timeout 15 --max-time 300 "$base/$package" -o "$package"
echo "9282ff7b3f6f5f5f4e819714aab2a88048fdb5bbe68538479df4432dc263d2ea786edef9a622da30da3ed53960adaab2e5bbc7b09d071cd6f14922dcc97e4b93  $package" | sha512sum -c
tar -xzf "$package" --strip-components=3 -C . "clickhouse-common-static-26.7.17.7/usr/bin/clickhouse"
./clickhouse server --version
