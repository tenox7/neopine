#!/bin/sh
# make cclienttest: Pine's c-client (Debian's uw-mailutils) reads the
# folders NeoPine writes, and NeoPine reads the folders c-client writes.
# c-client takes folder names relative to the user's home, so all runs as
# user u in /home/u/w.
set -e
apt-get update -qq >/dev/null
DEBIAN_FRONTEND=noninteractive apt-get install -y -qq uw-mailutils >/dev/null 2>&1
useradd -m u
su u -s /bin/sh -c 'sh /t/cclient-user.sh'
